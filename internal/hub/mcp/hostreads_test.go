package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeReleases is a hub.ReleaseSource that answers a fixed list.
type fakeReleases struct{ versions []string }

func (f fakeReleases) Versions(context.Context) ([]string, error) { return f.versions, nil }

func (f fakeReleases) AgentBinary(context.Context, string, string) ([]byte, string, error) {
	return nil, "", nil
}

// TestHostReadTools drives list_releases, mount_metrics and get_proxy: each
// answers what its route answers, a host of another organization is not
// found, and each has the refusal its route has.
func TestHostReadTools(t *testing.T) {
	f := newFixture(t, func(cfg *hub.Config) {
		cfg.Releases = fakeReleases{versions: []string{"v0.3.1", "v0.2.0"}}
		cfg.Version = "v0.2.0"
	})
	host := f.seed(t)
	otherHost, _ := f.seedOther(t)
	cs := f.actorServer(t)

	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "list_releases marks the running one", tool: "list_releases",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Release
				decode(t, res, &got)
				if len(got) != 2 || got[0].Current || !got[1].Current || got[1].Version != "v0.2.0" {
					t.Errorf("releases = %+v, want v0.3.1 and the running v0.2.0 marked current", got)
				}
				f.sameAsRoute(t, res, "/api/releases")
			},
		},
		{
			name: "mount_metrics answers the mount's samples", tool: "mount_metrics",
			args: map[string]any{"host": host.Name, "path": "/data"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.MountSample
				decode(t, res, &got)
				if len(got) == 0 || got[0].Used != 150 {
					t.Errorf("samples = %+v, want the /data mount's 150 used", got)
				}
				if text := contentText(t, res); !strings.Contains(text, "tier ") {
					t.Errorf("content = %q, want the tier named", text)
				}
				f.sameAsRoute(t, res, "/api/hosts/web1/mounts/metrics?path=/data")
			},
		},
		{
			name: "mount_metrics of a mount nobody reported is an empty list", tool: "mount_metrics",
			args: map[string]any{"host": host.Name, "path": "/nowhere"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 0 {
					t.Errorf("samples = %d, want none", n)
				}
				if res.StructuredContent == nil {
					t.Error("structured content is null, want []")
				}
			},
		},
		{
			name: "mount_metrics of another organization's host", tool: "mount_metrics",
			args:    map[string]any{"host": otherHost.ID, "path": "/"},
			wantErr: "not found: host",
		},
		{
			name: "mount_metrics refuses a window it cannot read", tool: "mount_metrics",
			args:    map[string]any{"host": host.Name, "path": "/", "since": "yesterday"},
			wantErr: "since",
		},
		{
			name: "get_proxy answers the host's proxy state", tool: "get_proxy",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				f.sameAsRoute(t, res, "/api/hosts/web1/proxy")
			},
		},
		{
			name: "get_proxy of another organization's host", tool: "get_proxy",
			args:    map[string]any{"host": otherHost.ID},
			wantErr: "not found: host",
		},
	})

	t.Run("list_releases without a release source is a tool error", func(t *testing.T) {
		bare := newFixture(t)
		cs := connect(t, mcpserver.NewServer(bare.svc, bare.principal("reader", model.ScopeRead), "v-test", nil))
		res := callTool(t, cs, "list_releases", nil)
		if !res.IsError {
			t.Fatal("IsError = false, want the route's 503 as a tool error")
		}
		if text := contentText(t, res); text != hub.ErrReleasesUnavailable.Error() {
			t.Errorf("error = %q, want %q", text, hub.ErrReleasesUnavailable)
		}
	})
}

// seedEvents writes n events one microsecond apart, oldest first, and
// returns them. They are the only events in a fresh fixture.
func (f *fixture) seedEvents(t *testing.T, n int, start time.Time) []model.Event {
	t.Helper()
	out := make([]model.Event, 0, n)
	for i := range n {
		e, err := f.org.AddEvent(context.Background(), model.Event{
			At: start.Add(time.Duration(i) * time.Microsecond), Kind: "test_event",
			Subject: "s", Message: "event " + string(rune('a'+i%26)), Actor: "seeder",
		})
		if err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
		out = append(out, e)
	}
	return out
}

// exported is export_events' structured answer.
type exported struct {
	Format     string `json:"format"`
	Count      int    `json:"count"`
	Truncated  bool   `json:"truncated"`
	NextCursor string `json:"next_cursor"`
	Body       string `json:"body"`
}

// exportPage calls export_events and decodes its answer.
func exportPage(t *testing.T, cs *mcp.ClientSession, args map[string]any) exported {
	t.Helper()
	res := callTool(t, cs, "export_events", args)
	if res.IsError {
		t.Fatalf("export_events: IsError, content = %v", res.Content)
	}
	var got exported
	decode(t, res, &got)
	return got
}

// TestExportEventsTool is the bounded page of the audit export: the page
// size and its truncation, a cursor that reads on from where a page ended,
// and the two refusals.
func TestExportEventsTool(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)

	t.Run("an export larger than a page says so", func(t *testing.T) {
		f := newFixture(t)
		seeded := f.seedEvents(t, 1500, start)
		cs := f.actorServer(t)

		first := exportPage(t, cs, nil)
		if first.Count != 1000 || !first.Truncated || first.NextCursor == "" {
			t.Fatalf("first page = count %d truncated %v cursor %q, want 1000, true and a cursor",
				first.Count, first.Truncated, first.NextCursor)
		}
		if lines := strings.Count(first.Body, "\n"); lines != 1000 {
			t.Errorf("body holds %d lines, want 1000", lines)
		}
		second := exportPage(t, cs, map[string]any{"cursor": first.NextCursor})
		if second.Count != 500 || second.Truncated || second.NextCursor != "" {
			t.Fatalf("second page = count %d truncated %v cursor %q, want 500, false and none",
				second.Count, second.Truncated, second.NextCursor)
		}
		if !strings.Contains(second.Body, `"id":`+itoa(seeded[1000].ID)+",") {
			t.Errorf("the second page does not start at the 1001st event")
		}
	})

	t.Run("events sharing one instant are read through a page of one", func(t *testing.T) {
		f := newFixture(t)
		for range 3 {
			if _, err := f.org.AddEvent(context.Background(), model.Event{At: start, Kind: "test_event", Actor: "x"}); err != nil {
				t.Fatalf("AddEvent: %v", err)
			}
		}
		cs := f.actorServer(t)

		var ids []string
		args := map[string]any{"limit": 1}
		for page := 1; page <= 3; page++ {
			got := exportPage(t, cs, args)
			if got.Count != 1 {
				t.Fatalf("page %d count = %d, want 1", page, got.Count)
			}
			ids = append(ids, strings.TrimSpace(got.Body))
			wantMore := page < 3
			if got.Truncated != wantMore || (got.NextCursor != "") != wantMore {
				t.Fatalf("page %d truncated %v cursor %q, want truncated %v", page, got.Truncated, got.NextCursor, wantMore)
			}
			args = map[string]any{"limit": 1, "cursor": got.NextCursor}
		}
		if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
			t.Errorf("an event was answered twice: %v", ids)
		}
	})

	t.Run("a cursor wins over an earlier since", func(t *testing.T) {
		f := newFixture(t)
		seeded := f.seedEvents(t, 3, start)
		cs := f.actorServer(t)

		first := exportPage(t, cs, map[string]any{"limit": 1})
		got := exportPage(t, cs, map[string]any{"cursor": first.NextCursor, "since": "24h"})
		if got.Count != 2 || strings.Contains(got.Body, `"id":`+itoa(seeded[0].ID)+",") {
			t.Errorf("page = %d events and %q, want the two after the cursor's event", got.Count, got.Body)
		}
	})

	t.Run("since is inclusive and bounds the first page", func(t *testing.T) {
		f := newFixture(t)
		seeded := f.seedEvents(t, 3, start)
		cs := f.actorServer(t)

		got := exportPage(t, cs, map[string]any{"since": seeded[1].At.Format(time.RFC3339Nano)})
		if got.Count != 2 {
			t.Errorf("count = %d, want the event at since and the one after it", got.Count)
		}
	})

	t.Run("the refusals", func(t *testing.T) {
		f := newFixture(t)
		f.seedEvents(t, 1, start)
		cs := f.actorServer(t)
		cases := []toolCase{
			{name: "limit above the cap", tool: "export_events", args: map[string]any{"limit": 5001},
				wantErr: "limit must be between 1 and 5000"},
			{name: "negative limit", tool: "export_events", args: map[string]any{"limit": -1},
				wantErr: "limit must be between 1 and 5000"},
			{name: "format xml", tool: "export_events", args: map[string]any{"format": "xml"},
				wantErr: "format must be jsonl or csv"},
			{name: "a cursor that is not base64", tool: "export_events", args: map[string]any{"cursor": "!!"},
				wantErr: "cursor is not valid"},
			{name: "a cursor that is base64 and nothing else", tool: "export_events", args: map[string]any{"cursor": "aGVsbG8"},
				wantErr: "cursor is not valid"},
			{name: "since that is not a time", tool: "export_events", args: map[string]any{"since": "lately"},
				wantErr: "since"},
		}
		f.runToolCases(t, cs, "actor", cases)
	})

	t.Run("an empty csv export is the header row", func(t *testing.T) {
		f := newFixture(t)
		cs := f.actorServer(t)
		got := exportPage(t, cs, map[string]any{"format": "csv"})
		if got.Count != 0 || got.Truncated || got.Body != "id,at,host_id,kind,subject,message,severity,actor\n" {
			t.Errorf("answer = %+v, want the header row alone", got)
		}
	})

	t.Run("body is what the route writes", func(t *testing.T) {
		f := newFixture(t)
		f.seedEvents(t, 4, start)
		cs := f.actorServer(t)
		for _, format := range []string{"jsonl", "csv"} {
			got := exportPage(t, cs, map[string]any{"format": format})
			if got.Format != format || got.Count != 4 {
				t.Fatalf("%s answer = %+v", format, got)
			}
			if route := string(f.routeBody(t, "/api/events/export?format="+format)); got.Body != route {
				t.Errorf("%s body = %q, want the route's %q", format, got.Body, route)
			}
		}
	})

	t.Run("another organization's events are never in a page", func(t *testing.T) {
		f := newFixture(t)
		f.seedEvents(t, 2, start)
		neighbour := f.otherOrgPrincipal(t)
		if _, err := f.st.Org(neighbour.OrgID).AddEvent(context.Background(),
			model.Event{Kind: "test_event", Subject: "neighbours-only", Actor: "them"}); err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
		got := exportPage(t, f.actorServer(t), nil)
		if got.Count != 2 || strings.Contains(got.Body, "neighbours-only") {
			t.Errorf("answer = %+v, want this organization's two events only", got)
		}
	})
}
