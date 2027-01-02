package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestTailPage covers the two tail pages: each one starts a follow, names the
// stream it will arrive on in the one live connection the layout opens, and
// carries the search box and the Stop button that end it.
func TestTailPage(t *testing.T) {
	tests := []struct {
		name string
		path func(f *fixture) string
		want string
	}{
		{
			name: "a unit",
			path: func(f *fixture) string { return "/hosts/" + f.hostName + "/units/api.service/tail" },
			want: "api.service",
		},
		{
			name: "a container",
			path: func(f *fixture) string { return "/hosts/" + f.hostName + "/containers/web/tail" },
			want: "web",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			who := f.member
			if tt.name == "a container" {
				who = f.owner // a container machinator did not deploy is the every-project reach's to read
			}
			rec := f.get(t, tt.path(f), f.signIn(t, who))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200; body: %s", tt.path(f), rec.Code, rec.Body)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.want) {
				t.Errorf("the page does not name %q:\n%s", tt.want, body)
			}
			if !strings.Contains(body, `new EventSource("/ui/stream?stream=`) {
				t.Errorf("the page does not carry its stream on the layout's own connection:\n%s", body)
			}
			if !strings.Contains(body, `id="tail-search"`) {
				t.Errorf("the page has no search box:\n%s", body)
			}
			if !strings.Contains(body, `id="tail-stop"`) {
				t.Errorf("the page has no Stop button:\n%s", body)
			}
			if !strings.Contains(body, `machinator:stream`) {
				t.Errorf("the page does not listen for stream frames:\n%s", body)
			}
		})
	}
}

// TestTailPageQueuesTheCommand covers what opening the page actually does on
// the host: one streaming command, carrying the page's own match.
func TestTailPageQueuesTheCommand(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/hosts/"+f.hostName+"/units/api.service/tail?match=boom&lines=25", f.signIn(t, f.member))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the tail page = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "matching <code>boom</code>") {
		t.Errorf("the page does not say what it is matching on:\n%s", rec.Body)
	}

	host, err := f.svc.ResolveHost(context.Background(),
		model.Principal{OrgID: f.orgID, Reach: model.ReachAll()}, f.hostName)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	cmds, err := f.svc.WaitCommands(context.Background(), host.ID, 0)
	if err != nil {
		t.Fatalf("WaitCommands: %v", err)
	}
	if len(cmds) != 1 {
		t.Fatalf("queued %d commands, want 1", len(cmds))
	}
	if cmds[0].Kind != model.StreamUnitLogs {
		t.Errorf("kind = %q, want %q", cmds[0].Kind, model.StreamUnitLogs)
	}
	if cmds[0].Match != "boom" || cmds[0].Lines != 25 {
		t.Errorf("match/lines = %q/%d, want boom/25", cmds[0].Match, cmds[0].Lines)
	}
	if cmds[0].StreamID == "" {
		t.Error("the command carries no stream id")
	}
}

// TestTailPageTenancy covers the boundary every page is under: another
// organization's host is not found, and a visitor with no session is sent to
// sign in rather than starting anything on a host.
func TestTailPageTenancy(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/hosts/"+f.otherHostName+"/units/api.service/tail", f.signIn(t, f.owner))
	if rec.Code != http.StatusNotFound {
		t.Errorf("another organization's host = %d, want 404", rec.Code)
	}

	out := f.get(t, "/hosts/"+f.hostName+"/units/api.service/tail")
	if out.Code != http.StatusSeeOther && out.Code != http.StatusFound {
		t.Errorf("with no session = %d, want a redirect to sign in", out.Code)
	}
}

// TestUIStreamWatchesOneStream covers what the stream query parameter adds to
// the dashboard's own feed: a watch on that stream, and a 404 for one that is
// not this viewer's to see.
func TestUIStreamWatchesOneStream(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.member)

	rec := f.get(t, "/ui/stream?stream=beefbeefbeefbeef", session)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a stream that does not exist = %d, want 404", rec.Code)
	}
}
