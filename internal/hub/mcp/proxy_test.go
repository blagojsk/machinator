package mcpserver_test

import (
	"context"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// None of the proxy tools wait on an agent: SetDomain, RemoveDomain and
// EnableProxy/DisableProxy all send the configure_proxy command on a
// detached goroutine of Service's own, so a tool call answers with the row or
// state Service already has whether or not a host is polling. That is also
// why runCommand's own unreachable check -- a host that is not online refuses
// before it ever waits -- means these tests need no fakeAgent and no poller:
// there is nothing here for one to leave behind that a later assertion could
// race with.

// TestListDomainsTool checks that list_domains returns every domain set_domain
// gave an application, the same call an operator's own set_domain calls made.
func TestListDomainsTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	for _, domain := range []string{"app.example.com", "admin.example.com"} {
		if _, err := f.org.SetDomain(context.Background(), model.Domain{
			ApplicationID: app.ID, HostID: app.Hosts[0], Domain: domain, Port: 8080,
		}); err != nil {
			t.Fatalf("SetDomain(%q): %v", domain, err)
		}
	}

	res := callTool(t, cs, "list_domains", deployArgs(app))
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got []model.Domain
	decode(t, res, &got)
	if len(got) != 2 {
		t.Fatalf("list_domains = %+v, want 2 domains", got)
	}
	seen := make(map[string]bool, len(got))
	for _, d := range got {
		seen[d.Domain] = true
	}
	for _, want := range []string{"app.example.com", "admin.example.com"} {
		if !seen[want] {
			t.Errorf("list_domains = %+v, missing %q", got, want)
		}
	}
}

// TestProxyToolsForbidden checks that set_domain, remove_domain and
// enable_proxy each refuse a read-only token with errForbidden's exact text,
// before any of them would resolve an application, a host or a domain --
// requireAct runs first in every one of them, so the arguments below never
// have to name anything that exists.
func TestProxyToolsForbidden(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, reader)

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{
			name: "set_domain",
			tool: "set_domain",
			args: map[string]any{
				"project": app.ProjectID, "environment": app.EnvironmentID, "application": app.ID,
				"domain": "app.example.com", "host": "web-1", "port": 8080,
			},
		},
		{
			name: "remove_domain",
			tool: "remove_domain",
			args: map[string]any{
				"project": app.ProjectID, "environment": app.EnvironmentID, "application": app.ID,
				"domain": "app.example.com",
			},
		},
		{
			name: "enable_proxy",
			tool: "enable_proxy",
			args: map[string]any{"host": "web-1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); text != "forbidden: token lacks act scope" {
				t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
			}
		})
	}
}
