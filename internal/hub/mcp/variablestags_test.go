package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub/api"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestVariableAndTagTools drives the tools that write variables and tags and
// the one that resolves them for an application.
func TestVariableAndTagTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	host := f.seed(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.Name})

	neighbour := f.otherOrgPrincipal(t)
	otherProject := f.addProject(t, neighbour, "theirs")
	otherApp := f.addApplication(t, neighbour, otherProject.ID, nil)
	otherVar, err := f.svc.SetVariable(ctx, neighbour, model.Variable{
		Scope: model.OrganizationScope, Name: "THEIRS", Value: "x",
	})
	if err != nil {
		t.Fatalf("SetVariable (other org): %v", err)
	}
	doomed, err := f.svc.SetVariable(ctx, actor, model.Variable{
		Scope: model.ProjectScope, ScopeID: project.ID, Name: "DOOMED", Value: "x",
	})
	if err != nil {
		t.Fatalf("SetVariable: %v", err)
	}
	cs := f.actorServer(t)

	const secretValue = "hunter2-the-secret-value"
	const orgSecret = "org-level-secret-bytes"
	appArgs := map[string]any{"project": "shop", "environment": "production", "application": app.ID}
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "delete_variable of another organization's variable", tool: "delete_variable",
			args: map[string]any{"id": otherVar.ID}, wantErr: "not found: variable",
		},
		{
			name: "delete_variable", tool: "delete_variable", events: 1,
			args: map[string]any{"id": doomed.ID},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				vars, err := f.svc.Variables(ctx, actor, store.VariableFilter{Scope: model.ProjectScope, ScopeID: project.ID})
				if err != nil || len(vars) != 0 {
					t.Errorf("variables = %+v, %v, want none", vars, err)
				}
			},
		},
		{
			name: "import_variables answers every secret as <secret>", tool: "import_variables", events: 1,
			args: map[string]any{"scope": "project", "id": project.ID, "secret": true,
				"content": "API_KEY=" + secretValue + "\nDB_PASSWORD=" + secretValue + "\n"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Variable
				decode(t, res, &got)
				if len(got) != 2 {
					t.Fatalf("variables = %+v, want the two the file names", got)
				}
				for _, v := range got {
					if !v.Secret || v.Value != model.Redacted {
						t.Errorf("variable %s = %+v, want a secret reading %s", v.Name, v, model.Redacted)
					}
				}
				absentFrom(t, res, secretValue)
			},
		},
		{
			name: "import_variables refuses a scope that is none", tool: "import_variables",
			args:    map[string]any{"scope": "galaxy", "content": "A=1"},
			wantErr: "not a scope",
		},
		{
			name: "import_variables refuses a file that is not a .env file", tool: "import_variables",
			args:    map[string]any{"scope": "organization", "content": "this is not a variable"},
			wantErr: "line 1",
		},
		{
			name: "import_variables at another organization's project", tool: "import_variables",
			args:    map[string]any{"scope": "project", "id": otherProject.ID, "content": "A=1"},
			wantErr: "not found",
		},
		{
			name: "set the organization secret the resolution must redact", tool: "set_variable", events: 1,
			args: map[string]any{"scope": "organization", "name": "ORG_SECRET", "value": orgSecret, "secret": true},
		},
		{
			name: "resolved_variables redacts every secret and writes no event", tool: "resolved_variables",
			args: appArgs,
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.ResolvedVariable
				decode(t, res, &got)
				seen := map[string]model.ResolvedVariable{}
				for _, v := range got {
					seen[v.Name] = v
				}
				for _, name := range []string{"API_KEY", "DB_PASSWORD", "ORG_SECRET"} {
					if v, ok := seen[name]; !ok || !v.Secret || v.Value != model.Redacted {
						t.Errorf("%s = %+v, want a secret reading %s", name, v, model.Redacted)
					}
				}
				absentFrom(t, res, secretValue, orgSecret)

				_, secret, err := f.org.CreateToken(ctx, "resolver", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
				if err != nil {
					t.Fatalf("CreateToken: %v", err)
				}
				req := httptest.NewRequest(http.MethodGet,
					"/api/projects/"+project.ID+"/environments/production/applications/"+app.ID+"/variables/resolved", nil)
				req.Header.Set("Authorization", "Bearer "+secret)
				rec := httptest.NewRecorder()
				api.New(f.svc, "v-test", nil).ServeHTTP(rec, req)
				var want, have any
				_ = json.Unmarshal(rec.Body.Bytes(), &want)
				raw, _ := json.Marshal(res.StructuredContent)
				_ = json.Unmarshal(raw, &have)
				if rec.Code != http.StatusOK || !reflect.DeepEqual(want, have) {
					t.Errorf("the route answers %d %s, the tool %s", rec.Code, rec.Body.String(), raw)
				}
			},
		},
		{
			name: "resolved_variables of another organization's application", tool: "resolved_variables",
			args:    map[string]any{"project": "shop", "environment": "production", "application": otherApp.ID},
			wantErr: "not found: application",
		},
		{
			name: "set_tag", tool: "set_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project.ID, "tag": "payments"},
		},
		{
			name: "set_tag again answers the same", tool: "set_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project.ID, "tag": "payments"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				tags, err := f.svc.Tags(ctx, actor, store.TagFilter{TargetID: project.ID})
				if err != nil || len(tags) != 1 {
					t.Errorf("tags = %+v, %v, want the one", tags, err)
				}
			},
		},
		{
			name: "set_tag refuses a kind that is none", tool: "set_tag",
			args:    map[string]any{"kind": "galaxy", "id": project.ID, "tag": "x"},
			wantErr: "kind: use project, environment, application or host",
		},
		{
			name: "set_tag on another organization's project", tool: "set_tag",
			args:    map[string]any{"kind": "project", "id": otherProject.ID, "tag": "x"},
			wantErr: "not found: project",
		},
		{
			name: "list_tags", tool: "list_tags", args: map[string]any{"kind": "project", "tag": "payments"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 1 {
					t.Errorf("tags = %d, want 1", n)
				}
				f.sameAsRoute(t, res, "/api/tags?kind=project&tag=payments")
			},
		},
		{
			name: "list_tags with nothing to list is [] and not null", tool: "list_tags",
			args: map[string]any{"tag": "nonesuch"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if res.StructuredContent == nil || listLen(t, res) != 0 {
					t.Errorf("structured content = %v, want []", res.StructuredContent)
				}
			},
		},
		{
			name: "remove_tag of a tag that is not there", tool: "remove_tag",
			args:    map[string]any{"kind": "project", "id": project.ID, "tag": "nonesuch"},
			wantErr: "not found",
		},
		{
			name: "remove_tag", tool: "remove_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project.ID, "tag": "payments"},
		},
	})

	t.Run("resolved_variables refuses a read-only token and leaves the log as it was", func(t *testing.T) {
		reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
		before := f.actionEvents(t)
		res := callTool(t, reader, "resolved_variables", appArgs)
		if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
			t.Errorf("result = %+v, want the act scope refused", res)
		}
		if after := f.actionEvents(t); len(after) != len(before) {
			t.Errorf("the log holds %d action events, had %d", len(after), len(before))
		}
	})
}
