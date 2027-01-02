package mcpserver_test

import (
	"slices"
	"testing"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestListProjectsTool checks that list_projects reports a project together
// with its environments and the tags attached to it -- the one call a client
// makes instead of one per project to see all three.
func TestListProjectsTool(t *testing.T) {
	f := newFixture(t)
	rows := f.earlier(t, f.onlineHost(t, "web-1"))

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_projects", nil)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	// projectDetail itself is unexported; this is its shape, not its type.
	var got []struct {
		Project      model.Project       `json:"project"`
		Environments []model.Environment `json:"environments"`
		Tags         []string            `json:"tags"`
	}
	decode(t, res, &got)
	if len(got) != 2 {
		t.Fatalf("list_projects = %+v, want the 2 projects", got)
	}
	for _, p := range got {
		want, tags := []string{"production", "staging"}, []string{}
		if p.Project.ID == rows.One.Project {
			want, tags = []string{"preview", "production", "staging"}, []string{"payments"}
		}
		var envs []string
		for _, e := range p.Environments {
			envs = append(envs, e.Name)
		}
		slices.Sort(envs)
		if !slices.Equal(envs, want) {
			t.Errorf("environments of %s = %v, want %v", p.Project.Name, envs, want)
		}
		if p.Tags == nil || !slices.Equal(p.Tags, tags) {
			t.Errorf("tags of %s = %#v, want %v", p.Project.Name, p.Tags, tags)
		}
	}
}

// TestListApplicationsTool calls list_applications with every filter it
// takes.
func TestListApplicationsTool(t *testing.T) {
	f := newFixture(t)
	rows := f.earlier(t, f.onlineHost(t, "web-1"))
	cs := f.actorServer(t)

	previews := []string{rows.Preview.Application, rows.RemovingPreview.Application}
	tests := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"no filter", nil, append([]string{rows.One.Application, rows.Two.Application}, previews...)},
		{"by project", map[string]any{"project": "shop"}, append([]string{rows.One.Application}, previews...)},
		{"by project and environment", map[string]any{"project": "shop", "environment": "production"},
			[]string{rows.One.Application}},
		{"by host", map[string]any{"host": "web-1"}, []string{rows.One.Application, rows.Two.Application}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, "list_applications", tt.args)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var apps []model.Application
			decode(t, res, &apps)
			var got []string
			for _, a := range apps {
				got = append(got, a.ID)
			}
			slices.Sort(got)
			slices.Sort(tt.want)
			if !slices.Equal(got, tt.want) {
				t.Errorf("list_applications = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestProjectsToolsRespectOrgBoundary is the tenancy wall from the MCP
// side, for the tools this file adds: a principal of a second organization
// sees none of the first organization's projects or applications.
func TestProjectsToolsRespectOrgBoundary(t *testing.T) {
	f := newFixture(t)
	f.earlier(t, f.onlineHost(t, "web-1"))
	cs := connect(t, mcpserver.NewServer(f.svc, f.otherOrgPrincipal(t), "v-test", nil))

	for _, tool := range []string{"list_projects", "list_applications"} {
		t.Run(tool, func(t *testing.T) {
			res := callTool(t, cs, tool, nil)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got []any
			decode(t, res, &got)
			if len(got) != 0 {
				t.Errorf("%s = %+v, want none visible to the other organization", tool, got)
			}
		})
	}
}
