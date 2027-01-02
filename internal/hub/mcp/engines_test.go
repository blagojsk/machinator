package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

const engineSecret = "s3cr3t-engine-pw"

const engineURL = "postgres://monitor:" + engineSecret + "@db.internal/app"

func TestEngineTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	host := f.seed(t)
	other, _ := f.seedOther(t)
	actor := f.actorServer(t)
	reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	ctx := context.Background()

	set := func(host model.Host, in store.EngineTargetInput) {
		t.Helper()
		in.HostID = host.ID
		if _, _, err := f.org.SetEngineTarget(ctx, in); err != nil {
			t.Fatalf("SetEngineTarget: %v", err)
		}
	}
	set(host, store.EngineTargetInput{Kind: model.EngineKindPostgreSQL, Name: "external", URL: engineURL})
	set(host, store.EngineTargetInput{Kind: model.EngineKindNginx, Name: "web"})

	t.Run("list_engines for a host equals its route and carries no URL", func(t *testing.T) {
		res := callTool(t, reader, "list_engines", map[string]any{"host": host.Name})
		f.sameAsRoute(t, res, "/api/hosts/"+host.Name+"/engines")
		absentFrom(t, res, engineSecret)
		if got := listLen(t, res); got != 2 {
			t.Errorf("list_engines = %d targets, want 2", got)
		}
	})

	t.Run("list_engines with no host answers every host's targets", func(t *testing.T) {
		set(f.onlineHost(t, "web3"), store.EngineTargetInput{Kind: model.EngineKindNginx, Name: "web"})
		res := callTool(t, reader, "list_engines", map[string]any{})
		if got := listLen(t, res); got != 3 {
			t.Errorf("list_engines = %d targets, want 3 across two hosts", got)
		}
	})

	t.Run("engine_metrics equals its route and states the tier", func(t *testing.T) {
		target, err := f.org.EngineTargetByName(ctx, host.ID, "web")
		if err != nil {
			t.Fatalf("EngineTargetByName: %v", err)
		}
		now := time.Now().UTC()
		if _, err := f.org.AddEngineSamples(ctx, host.ID, []model.EngineSample{
			{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-2 * time.Minute), Present: true,
				Nginx: &model.NginxSample{ActiveConnections: 3}},
			{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-time.Minute), Present: false},
		}); err != nil {
			t.Fatalf("AddEngineSamples: %v", err)
		}
		res := callTool(t, reader, "engine_metrics", map[string]any{"host": host.Name, "engine": "web", "step_seconds": 3600})
		if res.IsError {
			t.Fatalf("IsError: %v", res.Content)
		}
		f.sameAsRoute(t, res, "/api/hosts/"+host.Name+"/engines/web/metrics?since=1h&step=3600")
		if text := contentText(t, res); !strings.Contains(text, "tier raw") {
			t.Errorf("text = %q, want the tier", text)
		}
	})

	t.Run("reads of another organization's host or an unknown target are not found", func(t *testing.T) {
		for name, args := range map[string]map[string]any{
			"engine_metrics on another organization's host": {"host": other.Name, "engine": "web"},
			"engine_metrics on an unknown target":           {"host": host.Name, "engine": "nothing"},
			"list_engines on another organization's host":   {"host": other.Name},
		} {
			tool := strings.SplitN(name, " ", 2)[0]
			res := callTool(t, reader, tool, args)
			if !res.IsError || !strings.Contains(contentText(t, res), "not found") {
				t.Errorf("%s: IsError = %v, content = %q", name, res.IsError, contentText(t, res))
			}
		}
	})

	f.runToolCases(t, actor, "actor", []toolCase{
		{name: "remove another organization's target", tool: "remove_engine",
			args: map[string]any{"host": other.Name, "engine": "web"}, wantErr: "not found"},
		{name: "remove an unknown target", tool: "remove_engine",
			args: map[string]any{"host": host.Name, "engine": "nothing"}, wantErr: "not found"},
		{name: "remove one", tool: "remove_engine", events: 1,
			args: map[string]any{"host": host.Name, "engine": "external"}},
		{name: "remove it again", tool: "remove_engine",
			args: map[string]any{"host": host.Name, "engine": "external"}, wantErr: "not found"},
	})

	t.Run("a read-only token is forbidden before the host is looked up", func(t *testing.T) {
		for _, c := range []struct {
			tool string
			args map[string]any
		}{
			{"set_engine", map[string]any{"host": "does-not-exist", "kind": "nginx", "name": "web"}},
			{"remove_engine", map[string]any{"host": "does-not-exist", "engine": "web"}},
		} {
			res := callTool(t, reader, c.tool, c.args)
			if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
				t.Errorf("%s: IsError = %v, content = %q", c.tool, res.IsError, contentText(t, res))
			}
		}
	})

	t.Run("no event carries the URL", func(t *testing.T) {
		events, err := f.svc.Events(ctx, f.principal("auditor", model.ScopeRead), store.EventFilter{Limit: 1000})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		for _, e := range events {
			if strings.Contains(e.Message+e.Subject, engineSecret) {
				t.Errorf("event %+v carries the URL", e)
			}
		}
	})
}
