package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// Runbooks and their runs. A runbook's {id} accepts an id or the name it was
// created with, the same rule every other resolved-by-name endpoint in this
// package follows.

// runbookRequest is the body POST and PUT /api/runbooks decode into. Steps
// unmarshal through model.RunbookStep's own UnmarshalJSON, which defaults a
// step that never mentioned approval to needing it.
type runbookRequest struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Steps       []model.RunbookStep `json:"steps"`
}

// listRunbooks handles GET /api/runbooks.
func (a *api) listRunbooks(w http.ResponseWriter, r *http.Request) {
	runbooks, err := a.svc.ListRunbooks(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, runbooks)
}

// createRunbook handles POST /api/runbooks, replying with the created runbook
// and 201.
func (a *api) createRunbook(w http.ResponseWriter, r *http.Request) {
	var req runbookRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.writeServiceError(w, hub.ErrMonitorOnly)
		return
	}
	created, err := a.svc.CreateRunbook(r.Context(), principalFrom(r.Context()), model.Runbook{
		Name:        req.Name,
		Description: req.Description,
		Steps:       req.Steps,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// resolveRunbook turns the {id} path value into a model.Runbook, writing the
// response itself and returning false when it could not.
func (a *api) resolveRunbook(w http.ResponseWriter, r *http.Request) (model.Runbook, bool) {
	runbook, err := a.svc.ResolveRunbook(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Runbook{}, false
	}
	return runbook, true
}

// getRunbook handles GET /api/runbooks/{id}.
func (a *api) getRunbook(w http.ResponseWriter, r *http.Request) {
	runbook, ok := a.resolveRunbook(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, runbook)
}

// updateRunbook handles PUT /api/runbooks/{id}, replacing the runbook's name,
// description and steps whole.
func (a *api) updateRunbook(w http.ResponseWriter, r *http.Request) {
	var req runbookRequest
	// A body that does not decode is left to the refusal below, which follows the lookup: another organization's runbook
	// is a 404 whatever was sent.
	_ = decodeJSON(w, r, &req)
	updated, err := a.svc.UpdateRunbook(r.Context(), principalFrom(r.Context()), r.PathValue("id"), model.Runbook{
		Name:        req.Name,
		Description: req.Description,
		Steps:       req.Steps,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// deleteRunbook handles DELETE /api/runbooks/{id}.
func (a *api) deleteRunbook(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteRunbook(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// runRunbook handles POST /api/runbooks/{id}/run. It answers 202 with the run
// before any of it has happened: a run waiting for a person is the usual
// case, and even one that starts at once takes as long as its steps do.
func (a *api) runRunbook(w http.ResponseWriter, r *http.Request) {
	run, err := a.svc.StartRunbook(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

// listRunbookRuns handles GET /api/runbook-runs. runbook, an id or the name a
// runbook was created with, narrows the listing to its runs; left out, every
// run in the organization is listed.
func (a *api) listRunbookRuns(w http.ResponseWriter, r *http.Request) {
	limit, err := parseIntParam(r, "limit", defaultLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	runs, err := a.svc.RunbookRuns(r.Context(), principalFrom(r.Context()), r.URL.Query().Get("runbook"), limit)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, runs)
}

// getRunbookRun handles GET /api/runbook-runs/{id}.
func (a *api) getRunbookRun(w http.ResponseWriter, r *http.Request) {
	run, err := a.svc.RunbookRun(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// approveRunbookRun handles POST /api/runbook-runs/{id}/approve. It carries
// no scope wrapper because no scope would grant it: approving a run is a
// person's act, and Service.ApproveRun refuses a token outright with
// hub.ErrApprovalIsAPersons, which writeServiceError already answers 403 with
// the sentence Service wrote. The endpoint exists so a token asking is told
// 403 rather than left to guess -- the dashboard and the management CLI are
// the doors that work.
func (a *api) approveRunbookRun(w http.ResponseWriter, r *http.Request) {
	run, err := a.svc.ApproveRun(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// rejectRunbookRun handles POST /api/runbook-runs/{id}/reject, under the same
// rule approveRunbookRun follows: no scope grants it, and a token is refused
// 403 with hub.ErrApprovalIsAPersons' own sentence.
func (a *api) rejectRunbookRun(w http.ResponseWriter, r *http.Request) {
	run, err := a.svc.RejectRun(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}
