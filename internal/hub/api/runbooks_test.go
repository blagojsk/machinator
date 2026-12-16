package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// runbookBody is the smallest well-formed body createRunbook accepts: one
// restart_unit step against this hub's own host, with needs_approval spelled
// out so a test that does not care about approval never waits for one.
func runbookBody(name string) map[string]any {
	return map[string]any{
		"name":        name,
		"description": "restart nginx",
		"steps": []map[string]any{
			{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service", "needs_approval": false},
		},
	}
}

// TestRunbooksLifecycle drives a runbook through creation, reading it back by
// name and by id, and listing, and checks that an organization with none of
// its own lists [] rather than null.
func TestRunbooksLifecycle(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	createResp := h.do("POST", "/api/runbooks", h.actToken, runbookBody("restart-web"))
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, body(t, createResp))
	}
	created := decode[model.Runbook](t, createResp)
	if created.ID == "" {
		t.Fatal("created runbook has no id")
	}
	if created.Name != "restart-web" || created.Description != "restart nginx" || len(created.Steps) != 1 {
		t.Fatalf("created = %+v", created)
	}
	if created.CreatedBy != "actor" {
		t.Errorf("created_by = %q, want %q", created.CreatedBy, "actor")
	}

	byName := decode[model.Runbook](t, h.do("GET", "/api/runbooks/restart-web", h.readToken, nil))
	if byName.ID != created.ID {
		t.Errorf("get by name = %+v, want id %q", byName, created.ID)
	}

	byID := decode[model.Runbook](t, h.do("GET", "/api/runbooks/"+created.ID, h.readToken, nil))
	if byID.Name != "restart-web" {
		t.Errorf("get by id = %+v, want name %q", byID, "restart-web")
	}

	list := decode[[]model.Runbook](t, h.do("GET", "/api/runbooks", h.readToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want one runbook with id %q", list, created.ID)
	}

	// A second organization with no runbooks of its own lists [], never null.
	empty := body(t, h.do("GET", "/api/runbooks", h.bReadToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("list for an organization with none = %s, want []", empty)
	}
}

// TestRunbookUpdateAndDelete checks the wholesale-replacement PUT and the
// DELETE that removes a runbook, including the 404 for deleting it again.
func TestRunbookUpdateAndDelete(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	created := decode[model.Runbook](t, h.do("POST", "/api/runbooks", h.actToken, runbookBody("cleanup-web")))

	update := map[string]any{
		"name":        "cleanup-web",
		"description": "renamed",
		"steps": []map[string]any{
			{"kind": "restart_container", "host": "web-1", "container": "app", "needs_approval": false},
		},
	}
	updateResp := h.do("PUT", "/api/runbooks/"+created.ID, h.actToken, update)
	if updateResp.StatusCode != http.StatusOK {
		t.Fatalf("update: status = %d, want %d, body = %s", updateResp.StatusCode, http.StatusOK, body(t, updateResp))
	}
	updated := decode[model.Runbook](t, updateResp)
	if updated.ID != created.ID || updated.Description != "renamed" || len(updated.Steps) != 1 {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.Steps[0].Kind != model.StepRestartContainer {
		t.Errorf("updated step kind = %q, want %q", updated.Steps[0].Kind, model.StepRestartContainer)
	}

	delResp := h.do("DELETE", "/api/runbooks/"+created.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", delResp.StatusCode, http.StatusNoContent, body(t, delResp))
	}
	delResp.Body.Close()

	delAgain := h.do("DELETE", "/api/runbooks/"+created.ID, h.actToken, nil)
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
	delAgain.Body.Close()
}

// TestCreateRunbookInvalidStepKind checks that a step naming an operation
// outside the closed vocabulary is refused with 400 before a row is ever
// written -- the same refusal a runbook run hitting the same code would get,
// caught here instead at creation.
func TestCreateRunbookInvalidStepKind(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	reqBody := map[string]any{
		"name": "bad-plan",
		"steps": []map[string]any{
			{"kind": "delete_everything", "host": "web-1"},
		},
	}
	resp := h.do("POST", "/api/runbooks", h.actToken, reqBody)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
}

// TestRunRunbookPendingApproval checks that starting a run of a plan whose
// step never mentioned approval -- which defaults to needing it -- answers
// 202 with a run whose status is pending_approval, never running.
func TestRunRunbookPendingApproval(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	planBody := map[string]any{
		"name": "needs-a-person",
		"steps": []map[string]any{
			{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service"},
		},
	}
	created := decode[model.Runbook](t, h.do("POST", "/api/runbooks", h.actToken, planBody))

	runResp := h.do("POST", "/api/runbooks/"+created.ID+"/run", h.actToken, nil)
	if runResp.StatusCode != http.StatusAccepted {
		t.Fatalf("run: status = %d, want %d, body = %s", runResp.StatusCode, http.StatusAccepted, body(t, runResp))
	}
	run := decode[model.RunbookRun](t, runResp)
	if run.Status != model.RunPendingApproval {
		t.Fatalf("status = %q, want %q", run.Status, model.RunPendingApproval)
	}
	if run.RunbookID != created.ID || run.RequestedBy != "actor" {
		t.Fatalf("run = %+v", run)
	}

	got := decode[model.RunbookRun](t, h.do("GET", "/api/runbook-runs/"+run.ID, h.readToken, nil))
	if got.Status != model.RunPendingApproval {
		t.Fatalf("get run status = %q, want %q", got.Status, model.RunPendingApproval)
	}

	list := decode[[]model.RunbookRun](t, h.do("GET", "/api/runbook-runs?runbook="+created.ID, h.readToken, nil))
	if len(list) != 1 || list[0].ID != run.ID {
		t.Fatalf("list runs for runbook = %+v, want one run with id %q", list, run.ID)
	}
}

// TestApproveAndRejectAreAPersonsOnly checks that an API token -- act scope
// included -- is refused 403 on both approve and reject, and that the run it
// tried to decide on is left exactly where it was: a token may propose a
// plan, but only a person may allow or refuse one.
func TestApproveAndRejectAreAPersonsOnly(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	planBody := map[string]any{
		"name": "gated-plan",
		"steps": []map[string]any{
			{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service"},
		},
	}
	created := decode[model.Runbook](t, h.do("POST", "/api/runbooks", h.actToken, planBody))
	run := decode[model.RunbookRun](t, h.do("POST", "/api/runbooks/"+created.ID+"/run", h.actToken, nil))

	t.Run("approve", func(t *testing.T) {
		resp := h.do("POST", "/api/runbook-runs/"+run.ID+"/approve", h.actToken, nil)
		msg := errorMessage(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
		}

		still := decode[model.RunbookRun](t, h.do("GET", "/api/runbook-runs/"+run.ID, h.readToken, nil))
		if still.Status != model.RunPendingApproval {
			t.Fatalf("status after refused approve = %q, want %q", still.Status, model.RunPendingApproval)
		}
	})

	t.Run("reject", func(t *testing.T) {
		resp := h.do("POST", "/api/runbook-runs/"+run.ID+"/reject", h.actToken, nil)
		msg := errorMessage(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
		}

		still := decode[model.RunbookRun](t, h.do("GET", "/api/runbook-runs/"+run.ID, h.readToken, nil))
		if still.Status != model.RunPendingApproval {
			t.Fatalf("status after refused reject = %q, want %q", still.Status, model.RunPendingApproval)
		}
	})
}

// TestRunbooksCrossOrganization checks the tenancy wall for every endpoint
// this file adds: a token of another organization naming this organization's
// runbook or run answers 404 on every path shape, never 403 (which would
// confirm the runbook or run exists) and never 200.
func TestRunbooksCrossOrganization(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	ctx := context.Background()

	// bActSecret carries the other organization's own act scope, so the
	// write endpoints below are exercised with a token that could act, were
	// this its own runbook.
	_, bActSecret, err := h.st.Org(h.bOrgID).CreateToken(ctx, "b-actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}

	created := decode[model.Runbook](t, h.do("POST", "/api/runbooks", h.actToken, runbookBody("cross-org-plan")))
	run := decode[model.RunbookRun](t, h.do("POST", "/api/runbooks/"+created.ID+"/run", h.actToken, nil))

	tests := []struct {
		name         string
		method, path string
		bearer       string
		payload      any
	}{
		{"get runbook", "GET", "/api/runbooks/" + created.ID, h.bReadToken, nil},
		{"update runbook", "PUT", "/api/runbooks/" + created.ID, bActSecret, runbookBody("cross-org-plan")},
		{"delete runbook", "DELETE", "/api/runbooks/" + created.ID, bActSecret, nil},
		{"run runbook", "POST", "/api/runbooks/" + created.ID + "/run", bActSecret, nil},
		{"get run", "GET", "/api/runbook-runs/" + run.ID, h.bReadToken, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer, tt.payload)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}

// TestRunbookScope checks that a read-only token is refused the same way
// every other act endpoint refuses one -- 403 with "forbidden: act scope
// required" -- on POST /api/runbooks.
func TestRunbookScope(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	resp := h.do("POST", "/api/runbooks", h.readToken, runbookBody("no-act-token"))
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
	}
}
