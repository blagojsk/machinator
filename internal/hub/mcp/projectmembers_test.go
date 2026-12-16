package mcpserver_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func TestProjectAccessTools(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	project, err := f.svc.AddProject(ctx, f.principal("setup", model.ScopeAct), "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: "pat@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	actor := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	_, secret, err := f.org.CreateToken(ctx, "r", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	restrictedP, err := f.svc.AuthenticateToken(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	restricted := connect(t, mcpserver.NewServer(f.svc, restrictedP, "v-test", nil))

	args := map[string]any{"project": "shop", "user": "pat@example.test", "role": "viewer"}
	tests := []struct {
		name  string
		cs    *mcp.ClientSession
		tool  string
		args  map[string]any
		isErr bool
		says  string
	}{
		{"read-only token cannot grant, project or not", reader, "grant_project_access",
			map[string]any{"project": "nope", "user": "x", "role": "viewer"}, true, "act scope"},
		{"restricted token is refused with its sentence", restricted, "grant_project_access", args, true,
			"token is restricted to a project"},
		{"another organization's user is not found", actor, "grant_project_access",
			map[string]any{"project": "shop", "user": "stranger@example.test", "role": "viewer"}, true, "not found"},
		{"a grant", actor, "grant_project_access", args, false, "pat@example.test"},
		{"the list shows it", actor, "list_project_members", map[string]any{"project": "shop"}, false, "pat@example.test"},
		{"revoke", actor, "revoke_project_access", map[string]any{"project": "shop", "user": "pat@example.test"}, false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, tc.cs, tc.tool, tc.args)
			raw, _ := json.Marshal(res.StructuredContent)
			text := string(raw)
			for _, c := range res.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					text += tc.Text
				}
			}
			text = strings.ToLower(text)
			if res.IsError != tc.isErr || !strings.Contains(text, strings.ToLower(tc.says)) {
				t.Errorf("IsError = %v, content %s", res.IsError, text)
			}
		})
	}
}
