package mcpserver_test

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestBuildTimeVariableTools checks that set_variable and import_variables refuse a build-time name docker reads,
// that nothing of a refused import is stored, and that the proxy names are accepted here.
func TestBuildTimeVariableTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cs := f.actorServer(t)

	stored := func(t *testing.T) []string {
		vars, err := f.svc.Variables(context.Background(), actor, store.VariableFilter{Scope: model.OrganizationScope})
		if err != nil {
			t.Fatalf("Variables: %v", err)
		}
		var names []string
		for _, v := range vars {
			names = append(names, v.Name)
		}
		return names
	}
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "set_variable DOCKER_HOST build-time", tool: "set_variable",
			args:    map[string]any{"scope": "organization", "name": "DOCKER_HOST", "value": "x", "build_time": true},
			wantErr: "is read by docker itself",
		},
		{
			name: "import_variables of three names with the refused one last", tool: "import_variables",
			args: map[string]any{"scope": "organization", "build_time": true,
				"content": "ALPHA=1\nBETA=2\nDOCKER_HOST=x\n"},
			wantErr: "is read by docker itself",
		},
		{
			name: "set_variable HTTP_PROXY build-time", tool: "set_variable", events: 1,
			args: map[string]any{"scope": "organization", "name": "HTTP_PROXY", "value": "x", "build_time": true},
		},
		{
			name: "import_variables HTTP_PROXY build-time", tool: "import_variables", events: 1,
			args: map[string]any{"scope": "organization", "build_time": true, "content": "NO_PROXY=x\n"},
		},
		{
			name: "set_variable DOCKER_HOST that is not build-time", tool: "set_variable", events: 1,
			args: map[string]any{"scope": "organization", "name": "DOCKER_HOST", "value": "x"},
		},
	})
	if names := stored(t); len(names) != 3 {
		t.Errorf("stored %v, want the three that were accepted", names)
	}
}
