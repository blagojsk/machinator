package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// addRunbook stores a plan of one restart of a unit on web-1.
func (h *testHub) addRunbook(t *testing.T, name string) model.Runbook {
	t.Helper()
	runbook, err := h.org.AddRunbook(t.Context(), model.Runbook{Name: name, Description: "restart nginx",
		Steps: []model.RunbookStep{{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service", NeedsApproval: true}}})
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	return runbook
}

// addRun stores a run of runbook that waits for an approval.
func (h *testHub) addRun(t *testing.T, runbook model.Runbook) model.RunbookRun {
	t.Helper()
	run, err := h.org.AddRunbookRun(t.Context(), runbook.ID, "actor", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	return run
}

// TestRunbooksLifecycle drives a runbook through creation, reading it back by
// name and by id, and listing, and checks that an organization with none of
// its own lists [] rather than null.
func TestRunbooksLifecycle(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	created := h.addRunbook(t, "restart-web")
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

func TestARunWaitingForApprovalIsRead(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)

	created := h.addRunbook(t, "needs-a-person")
	run := h.addRun(t, created)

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

	run := h.addRun(t, h.addRunbook(t, "gated-plan"))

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

	created := h.addRunbook(t, "cross-org-plan")
	run := h.addRun(t, created)

	tests := []struct {
		name         string
		method, path string
		bearer       string
		payload      any
	}{
		{"get runbook", "GET", "/api/runbooks/" + created.ID, h.bReadToken, nil},
		{"update runbook", "PUT", "/api/runbooks/" + created.ID, bActSecret, nil},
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

	resp := h.do("POST", "/api/runbooks", h.readToken, map[string]any{"name": "no-act-token"})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
	}
}
