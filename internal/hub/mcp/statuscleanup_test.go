package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// TestStatusPageAndCleanupTools drives the tools that manage status pages and
// cleanup schedules.
func TestStatusPageAndCleanupTools(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	otherHost, _ := f.seedOther(t)
	neighbour := f.otherOrgPrincipal(t)
	ctx := context.Background()
	otherPage, err := f.svc.AddStatusPage(ctx, neighbour, model.StatusPage{
		Slug: "theirs", Title: "Theirs", Enabled: true, Checks: []int64{},
	})
	if err != nil {
		t.Fatalf("AddStatusPage (other org): %v", err)
	}
	otherSched, err := f.svc.AddCleanupSchedule(ctx, neighbour, otherHost, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule (other org): %v", err)
	}
	checks, err := f.svc.Checks(ctx, f.principal("actor", model.ScopeRead))
	if err != nil || len(checks) != 1 {
		t.Fatalf("Checks = %+v, %v, want the seeded one", checks, err)
	}
	cs := f.actorServer(t)

	var pageID, schedID any
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "create_status_page", tool: "create_status_page", events: 1,
			args: map[string]any{"slug": "fleet", "title": "Fleet", "description": "how we are doing",
				"checks": []int64{checks[0].Check.ID}},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.StatusPage
				decode(t, res, &got)
				if got.Slug != "fleet" || !got.Enabled || len(got.Checks) != 1 {
					t.Errorf("page = %+v, want it enabled with the one check", got)
				}
				pageID = idOf(t, res)
				f.rowIn(t, res, "/api/status-pages")
			},
		},
		{
			name: "create_status_page refuses a slug the route refuses", tool: "create_status_page",
			args:    map[string]any{"slug": "Not Valid", "title": "x"},
			wantErr: "slug",
		},
		{
			name: "create_status_page answers an empty list of checks as [] and not null", tool: "create_status_page", events: 1,
			args: map[string]any{"slug": "bare", "title": "Bare"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got struct {
					Checks []int64 `json:"checks"`
				}
				decode(t, res, &got)
				if got.Checks == nil {
					t.Error("checks is null, want []")
				}
			},
		},
		{
			name: "update_status_page replaces the page whole", tool: "update_status_page", events: 1,
			argsFn: func() map[string]any {
				return map[string]any{"id": pageID, "slug": "fleet", "title": "Fleet status"}
			},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.StatusPage
				decode(t, res, &got)
				if got.Title != "Fleet status" || got.Description != "" || len(got.Checks) != 0 {
					t.Errorf("page = %+v, want the description and the check gone", got)
				}
				f.rowIn(t, res, "/api/status-pages")
			},
		},
		{
			name: "update_status_page of another organization's page", tool: "update_status_page",
			args:    map[string]any{"id": otherPage.ID, "slug": "theirs", "title": "mine now"},
			wantErr: "not found: status page",
		},
		{
			name: "update_status_page refuses an invalid slug", tool: "update_status_page",
			argsFn:  func() map[string]any { return map[string]any{"id": pageID, "slug": "NOT VALID", "title": "x"} },
			wantErr: "slug",
		},
		{
			name: "delete_status_page of another organization's page", tool: "delete_status_page",
			args:    map[string]any{"id": otherPage.ID},
			wantErr: "not found: status page",
		},
		{
			name: "delete_status_page", tool: "delete_status_page", events: 1,
			argsFn: func() map[string]any { return map[string]any{"id": pageID} },
		},
		{
			name: "create_cleanup_schedule", tool: "create_cleanup_schedule", events: 1,
			args: map[string]any{"host": host.Name, "kinds": []string{"images", "build-cache"}, "every_hours": 24,
				"when_disk_over": 90},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.CleanupSchedule
				decode(t, res, &got)
				if got.EveryHours != 24 || got.WhenDiskOver != 90 || !got.Enabled || len(got.Kinds) != 2 {
					t.Errorf("schedule = %+v", got)
				}
				schedID = idOf(t, res)
				f.rowIn(t, res, "/api/hosts/web1/cleanup")
			},
		},
		{
			name: "create_cleanup_schedule refuses a kind outside the four", tool: "create_cleanup_schedule",
			args:    map[string]any{"host": host.Name, "kinds": []string{"everything"}, "every_hours": 24},
			wantErr: "everything",
		},
		{
			name: "create_cleanup_schedule on another organization's host", tool: "create_cleanup_schedule",
			args:    map[string]any{"host": otherHost.ID, "kinds": []string{"images"}, "every_hours": 24},
			wantErr: "not found: host",
		},
		{
			name: "delete_cleanup_schedule of another organization's schedule", tool: "delete_cleanup_schedule",
			args:    map[string]any{"host": host.Name, "id": otherSched.ID},
			wantErr: "not found",
		},
		{
			name: "delete_cleanup_schedule", tool: "delete_cleanup_schedule", events: 1,
			argsFn: func() map[string]any { return map[string]any{"host": host.Name, "id": schedID} },
			check: func(t *testing.T, res *mcp.CallToolResult) {
				left, err := f.svc.ListCleanupSchedules(ctx, f.principal("actor", model.ScopeRead), host.ID)
				if err != nil || len(left) != 0 {
					t.Errorf("schedules = %+v, %v, want none", left, err)
				}
			},
		},
	})
}
