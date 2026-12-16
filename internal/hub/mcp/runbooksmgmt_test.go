package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestRunbookManagementTools drives get_runbook, update_runbook,
// delete_runbook and list_runbook_runs.
func TestRunbookManagementTools(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	step := func(unit string) model.RunbookStep {
		return model.RunbookStep{Kind: model.StepRestartUnit, Host: "web1", Unit: unit, NeedsApproval: true}
	}
	mk := func(p model.Principal, name string) model.Runbook {
		rb, err := f.svc.CreateRunbook(ctx, p, model.Runbook{Name: name, Steps: []model.RunbookStep{step("nginx.service")}})
		if err != nil {
			t.Fatalf("CreateRunbook %s: %v", name, err)
		}
		return rb
	}
	editable, doomed, busy := mk(actor, "editable"), mk(actor, "doomed"), mk(actor, "busy")
	neighbour := f.otherOrgPrincipal(t)
	other := mk(neighbour, "theirs")
	otherRun, err := f.svc.StartRunbook(ctx, neighbour, other.ID)
	if err != nil {
		t.Fatalf("StartRunbook (other org): %v", err)
	}
	_ = otherRun

	// A run of "doomed", decided by a person, so that it is a run the delete
	// takes with it and not one that holds it back.
	decided, err := f.svc.StartRunbook(ctx, actor, doomed.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	person := model.Principal{OrgID: f.orgID, User: &model.User{Email: "alice@example.test"}, Role: model.RoleOperator, Reach: model.ReachAll()}
	if _, err := f.svc.RejectRun(ctx, person, decided.ID); err != nil {
		t.Fatalf("RejectRun: %v", err)
	}
	first, err := f.svc.StartRunbook(ctx, actor, busy.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	cs := f.actorServer(t)

	newSteps := []map[string]any{{"kind": "stop_unit", "host": "web1", "unit": "cron.service", "needs_approval": true}}
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "get_runbook by name", tool: "get_runbook", args: map[string]any{"runbook": "editable"},
			check: func(t *testing.T, res *mcp.CallToolResult) { f.sameAsRoute(t, res, "/api/runbooks/"+editable.ID) },
		},
		{
			name: "get_runbook of another organization's runbook", tool: "get_runbook",
			args: map[string]any{"runbook": other.ID}, wantErr: "not found: runbook",
		},
		{
			name: "update_runbook replaces the runbook whole", tool: "update_runbook", events: 1,
			args: map[string]any{"runbook": "editable", "name": "edited", "steps": newSteps},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Runbook
				decode(t, res, &got)
				if got.ID != editable.ID || got.Name != "edited" || got.Description != "" ||
					len(got.Steps) != 1 || got.Steps[0].Kind != model.StepStopUnit {
					t.Errorf("runbook = %+v, want the same row replaced whole", got)
				}
				f.sameAsRoute(t, res, "/api/runbooks/"+editable.ID)
			},
		},
		{
			name: "update_runbook refuses a step outside the vocabulary", tool: "update_runbook",
			args: map[string]any{"runbook": "edited", "name": "edited",
				"steps": []map[string]any{{"kind": "delete_everything", "needs_approval": true}}},
			wantErr: model.ErrInvalidRunbook.Error(),
		},
		{
			name: "update_runbook is refused while a run is outstanding", tool: "update_runbook",
			args:    map[string]any{"runbook": "busy", "name": "busy", "steps": newSteps},
			wantErr: store.ErrRunbookInFlight.Error(),
		},
		{
			name: "update_runbook of another organization's runbook", tool: "update_runbook",
			args:    map[string]any{"runbook": other.ID, "name": "mine", "steps": newSteps},
			wantErr: "not found: runbook",
		},
		{
			name: "delete_runbook is refused while a run is outstanding", tool: "delete_runbook",
			args: map[string]any{"runbook": "busy"}, wantErr: store.ErrRunbookInFlight.Error(),
		},
		{
			name: "delete_runbook of another organization's runbook", tool: "delete_runbook",
			args: map[string]any{"runbook": other.ID}, wantErr: "not found: runbook",
		},
		{
			name: "delete_runbook takes its runs with it", tool: "delete_runbook", events: 1,
			args: map[string]any{"runbook": "doomed"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if _, err := f.svc.RunbookRun(ctx, actor, decided.ID); err == nil {
					t.Error("the run of the deleted runbook is still there")
				}
			},
		},
	})

	// Two more runs of "busy", so that there are three to order and cap.
	second, err := f.svc.StartRunbook(ctx, actor, busy.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	third, err := f.svc.StartRunbook(ctx, actor, busy.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "list_runbook_runs is newest first and keeps to its runbook", tool: "list_runbook_runs",
			args: map[string]any{"runbook": "busy"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.RunbookRun
				decode(t, res, &got)
				if len(got) != 3 || got[0].ID != third.ID || got[1].ID != second.ID || got[2].ID != first.ID {
					t.Errorf("runs = %+v, want %s, %s, %s", got, third.ID, second.ID, first.ID)
				}
				f.sameAsRoute(t, res, "/api/runbook-runs?runbook="+busy.ID)
			},
		},
		{
			name: "list_runbook_runs honours limit", tool: "list_runbook_runs",
			args: map[string]any{"runbook": "busy", "limit": 2},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.RunbookRun
				decode(t, res, &got)
				if len(got) != 2 || got[0].ID != third.ID {
					t.Errorf("runs = %+v, want the newest two", got)
				}
			},
		},
		{
			name: "list_runbook_runs of every runbook never holds another organization's", tool: "list_runbook_runs",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 3 {
					t.Errorf("runs = %d, want this organization's three", n)
				}
			},
		},
		{
			name: "list_runbook_runs of another organization's runbook", tool: "list_runbook_runs",
			args: map[string]any{"runbook": other.ID}, wantErr: "not found: runs of runbook",
		},
	})
}
