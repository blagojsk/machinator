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
		args := deployArgs(app)
		args["domain"] = domain
		args["host"] = "web-1"
		args["port"] = 8080
		if res := callTool(t, cs, "set_domain", args); res.IsError {
			t.Fatalf("set_domain(%q): IsError, content = %v", domain, res.Content)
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

// TestSetDomainTool checks that set_domain creates a domain proxied to the
// application's own name and port, and that tls defaults to true when the
// caller leaves it out but is honoured when set explicitly.
func TestSetDomainTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name    string
		domain  string
		extra   map[string]any
		wantTLS bool
	}{
		{name: "tls omitted defaults to true", domain: "app.example.com", wantTLS: true},
		{name: "tls set explicitly false", domain: "insecure.example.com", extra: map[string]any{"tls": false}, wantTLS: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := deployArgs(app)
			args["domain"] = tt.domain
			args["host"] = "web-1"
			args["port"] = 8080
			for k, v := range tt.extra {
				args[k] = v
			}

			res := callTool(t, cs, "set_domain", args)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got model.Domain
			decode(t, res, &got)
			if got.ID == "" {
				t.Errorf("id is empty")
			}
			if got.Domain != tt.domain {
				t.Errorf("domain = %q, want %q", got.Domain, tt.domain)
			}
			if got.Service != app.Name {
				t.Errorf("service = %q, want the application's own name %q", got.Service, app.Name)
			}
			if got.TLS != tt.wantTLS {
				t.Errorf("tls = %v, want %v", got.TLS, tt.wantTLS)
			}
		})
	}
}

// TestRemoveDomainTool checks that remove_domain returns the domain as it
// read just before removal, and that it no longer appears in list_domains
// afterwards.
func TestRemoveDomainTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	setArgs := deployArgs(app)
	setArgs["domain"] = "app.example.com"
	setArgs["host"] = "web-1"
	setArgs["port"] = 8080
	setRes := callTool(t, cs, "set_domain", setArgs)
	if setRes.IsError {
		t.Fatalf("set_domain: IsError, content = %v", setRes.Content)
	}
	var created model.Domain
	decode(t, setRes, &created)

	removeArgs := deployArgs(app)
	removeArgs["domain"] = created.ID
	res := callTool(t, cs, "remove_domain", removeArgs)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var removed model.Domain
	decode(t, res, &removed)
	if removed.ID != created.ID || removed.Domain != created.Domain {
		t.Errorf("removed = %+v, want the domain just created %+v", removed, created)
	}

	after := callTool(t, cs, "list_domains", deployArgs(app))
	if after.IsError {
		t.Fatalf("IsError, content = %v", after.Content)
	}
	var got []model.Domain
	decode(t, after, &got)
	if len(got) != 0 {
		t.Errorf("list_domains after remove_domain = %+v, want none", got)
	}
}

// TestEnableProxyTool checks that enable_proxy defaults enabled to true and
// carries email through to the state it returns, and that a later call with
// enabled=false turns it back off.
func TestEnableProxyTool(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	on := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1", "email": "ops@example.com"})
	if on.IsError {
		t.Fatalf("IsError, content = %v", on.Content)
	}
	var onState model.ProxyState
	decode(t, on, &onState)
	if !onState.Enabled {
		t.Errorf("enabled = false, want true when omitted")
	}
	if onState.Email != "ops@example.com" {
		t.Errorf("email = %q, want %q", onState.Email, "ops@example.com")
	}
	if onState.HostID != host.ID {
		t.Errorf("host_id = %q, want %q", onState.HostID, host.ID)
	}

	off := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1", "enabled": false})
	if off.IsError {
		t.Fatalf("IsError, content = %v", off.Content)
	}
	var offState model.ProxyState
	decode(t, off, &offState)
	if offState.Enabled {
		t.Errorf("enabled = true, want false")
	}
}

// TestEnableProxyToolWildcard checks enable_proxy's wildcard field: omitting
// it leaves a host's wildcard domain as it is, setting it changes it, and an
// empty string clears it -- all three read back through get_host rather than
// through the state enable_proxy itself returns, which carries nothing about
// a host's wildcard domain.
func TestEnableProxyToolWildcard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	if _, _, err := f.org.AddHost(ctx, "web-1"); err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	wildcardOf := func(t *testing.T) string {
		t.Helper()
		res := callTool(t, cs, "get_host", map[string]any{"host": "web-1"})
		if res.IsError {
			t.Fatalf("get_host: IsError, content = %v", res.Content)
		}
		var got struct {
			Host model.Host `json:"host"`
		}
		decode(t, res, &got)
		return got.Host.WildcardDomain
	}

	t.Run("omitted leaves it unset", func(t *testing.T) {
		res := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1"})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		if got := wildcardOf(t); got != "" {
			t.Errorf("wildcard domain = %q, want empty", got)
		}
	})

	t.Run("set", func(t *testing.T) {
		res := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1", "wildcard": "apps.web-1.example.com"})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		if got := wildcardOf(t); got != "apps.web-1.example.com" {
			t.Errorf("wildcard domain = %q, want %q", got, "apps.web-1.example.com")
		}
	})

	t.Run("omitted again leaves it as it was", func(t *testing.T) {
		res := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1"})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		if got := wildcardOf(t); got != "apps.web-1.example.com" {
			t.Errorf("wildcard domain = %q, want it unchanged at %q", got, "apps.web-1.example.com")
		}
	})

	t.Run("empty string clears it", func(t *testing.T) {
		res := callTool(t, cs, "enable_proxy", map[string]any{"host": "web-1", "wildcard": ""})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		if got := wildcardOf(t); got != "" {
			t.Errorf("wildcard domain = %q, want empty after clearing", got)
		}
	})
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
