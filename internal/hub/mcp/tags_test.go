package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestTagTools drives the tools that list, set and remove tags.
func TestTagTools(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	project := f.earlier(t, f.seed(t)).Two.Project
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	otherProject, _, _ := f.neighbourProject(t, f.otherOrgPrincipal(t).OrgID)
	cs := f.actorServer(t)

	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "set_tag", tool: "set_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project, "tag": "billing"},
		},
		{
			name: "set_tag again answers the same", tool: "set_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project, "tag": "billing"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				tags, err := f.svc.Tags(ctx, actor, store.TagFilter{TargetID: project})
				if err != nil || len(tags) != 1 {
					t.Errorf("tags = %+v, %v, want the one", tags, err)
				}
			},
		},
		{
			name: "set_tag refuses a kind that is none", tool: "set_tag",
			args:    map[string]any{"kind": "galaxy", "id": project, "tag": "x"},
			wantErr: "kind: use project, environment, application or host",
		},
		{
			name: "set_tag on another organization's project", tool: "set_tag",
			args:    map[string]any{"kind": "project", "id": otherProject, "tag": "x"},
			wantErr: "not found: project",
		},
		{
			name: "list_tags", tool: "list_tags", args: map[string]any{"kind": "project", "tag": "billing"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 1 {
					t.Errorf("tags = %d, want 1", n)
				}
				f.sameAsRoute(t, res, "/api/tags?kind=project&tag=billing")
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
			args:    map[string]any{"kind": "project", "id": project, "tag": "nonesuch"},
			wantErr: "not found",
		},
		{
			name: "remove_tag", tool: "remove_tag", events: 1,
			args: map[string]any{"kind": "project", "id": project, "tag": "billing"},
		},
	})
}
