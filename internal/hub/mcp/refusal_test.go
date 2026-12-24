package mcpserver_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func TestARefusalIsShownAndAFailureIsNot(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	logged := &bytes.Buffer{}
	server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test",
		slog.New(slog.NewTextHandler(logged, nil)))
	cs := connect(t, server)

	channel := map[string]any{"name": "ops", "kind": "discord",
		"config": map[string]any{"webhook_url": "https://example.com/h"}}
	var made model.Channel
	decode(t, callTool(t, cs, "create_channel", channel), &made)
	in := map[string]any{"project": "shop", "environment": "production", "application": "web"}
	if res := callTool(t, cs, "create_project", map[string]any{"name": "shop"}); res.IsError {
		t.Fatalf("create_project: %s", contentText(t, res))
	}
	if res := callTool(t, cs, "create_application", map[string]any{"project": "shop", "environment": "production",
		"name": "web", "kind": "image", "source_ref": "nginx", "hosts": []string{host.Name}}); res.IsError {
		t.Fatalf("create_application: %s", contentText(t, res))
	}

	installSecretsKey(t, f.st)
	cred, err := f.org.AddTunnelCredential(context.Background(), model.CloudflareTunnel, "cf",
		model.TunnelCredentialConfig{AccountID: "a", ZoneID: "z", APIToken: "t"}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}

	refusals := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"create_channel", map[string]any{"name": "c", "kind": "x"}, `unknown channel kind "x"`},
		{"create_channel", channel, `channel "ops" already exists`},
		{"set_domain", map[string]any{"project": in["project"], "environment": in["environment"],
			"application": in["application"], "domain": "a.example.com", "host": host.Name, "port": 99999}, "port"},
	}
	for _, c := range refusals {
		res := callTool(t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(contentText(t, res), c.want) {
			t.Errorf("%s: IsError = %v, content = %q, want a refusal saying %q",
				c.tool, res.IsError, contentText(t, res), c.want)
		}
	}

	storetest.Exec(t, f.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$`)
	storetest.Exec(t, f.st, `CREATE TRIGGER fail_write BEFORE INSERT OR DELETE ON channels
		FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	storetest.Exec(t, f.st, `CREATE TRIGGER fail_write BEFORE DELETE ON tunnel_credentials
		FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"create_channel", map[string]any{"name": "new", "kind": "discord",
			"config": map[string]any{"webhook_url": "https://example.com/h"}}},
		{"delete_channel", map[string]any{"id": made.ID}},
		{"delete_tunnel_credential", map[string]any{"credential": cred.ID}},
	} {
		logged.Reset()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			got = contentText(t, res)
		}
		if !strings.Contains(got, "internal error") || strings.Contains(got, "disk on fire") {
			t.Errorf("%s: answer = %q, want internal error and no cause", c.tool, got)
		}
		if !strings.Contains(logged.String(), "disk on fire") {
			t.Errorf("%s: log = %q, want the cause", c.tool, logged.String())
		}
	}
}
