package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's runbooks: every plan the organization has written down,
// the runs waiting for a person to allow them, and the newest few whatever
// they ended in. All three read through exactly the Service calls the API
// and the MCP tools use.
//
// Approving or rejecting a run is a person's act: hub.Service.ApproveRun and
// RejectRun both refuse a token outright, whatever scope it carries, which is
// why this page and the command line are the two doors that reach them.

// recentRunbookRuns is how many runs "Recent runs" shows, newest first.
const recentRunbookRuns = 50

// stepRow is one step described as the single line Describe already
// renders, marked when it waits for a person -- shared by a runbook's own
// steps and a pending run's plan, which are the same thing before either has
// executed.
type stepRow struct {
	Text          string
	NeedsApproval bool
}

// stepRows renders a plan's steps for the page.
func stepRows(steps []model.RunbookStep) []stepRow {
	rows := make([]stepRow, 0, len(steps))
	for _, step := range steps {
		rows = append(rows, stepRow{Text: step.Describe(), NeedsApproval: step.NeedsApproval})
	}
	return rows
}

// stepResultRow is one executed step's own record: what it was, whether it
// worked, and what it printed.
type stepResultRow struct {
	Text   string
	OK     bool
	Output string
}

// stepResultRows renders a run's own results for the page.
func stepResultRows(results []model.RunbookStepResult) []stepResultRow {
	rows := make([]stepResultRow, 0, len(results))
	for _, res := range results {
		rows = append(rows, stepResultRow{Text: res.Step.Describe(), OK: res.OK, Output: res.Output})
	}
	return rows
}

// runbookRow is one runbook as the page shows it, its steps already
// rendered to text -- the template only places what this struct decided.
type runbookRow struct {
	ID          string
	Name        string
	Description string
	Steps       []stepRow
}

// runbookRows flattens ListRunbooks' result into the page's rows.
func runbookRows(runbooks []model.Runbook) []runbookRow {
	rows := make([]runbookRow, 0, len(runbooks))
	for _, rb := range runbooks {
		rows = append(rows, runbookRow{ID: rb.ID, Name: rb.Name, Description: rb.Description, Steps: stepRows(rb.Steps)})
	}
	return rows
}

// pendingRunRow is one run of "Waiting for approval": the runbook's name,
// who asked, when, and the plan it would carry out -- not yet a record of
// what happened, since nothing has run.
type pendingRunRow struct {
	RunID       string
	Runbook     string
	RequestedBy string
	RequestedAt time.Time
	Steps       []stepRow
}

// recentRunRow is one run of "Recent runs": its own outcome, who requested
// and approved it, and what each step that got to execute printed.
type recentRunRow struct {
	ID          string
	Runbook     string
	Status      model.RunStatus
	RequestedBy string
	ApprovedBy  string
	CreatedAt   time.Time
	Results     []stepResultRow
}

// pendingRunRows renders the runs waiting for a person. They are read on
// their own rather than filtered out of the recent history below: a run
// nobody has decided is exactly the one a page of the newest runs would
// eventually lose, and this page is where somebody decides.
func pendingRunRows(runs []model.RunbookRun, runbooks map[string]model.Runbook) []pendingRunRow {
	rows := make([]pendingRunRow, 0, len(runs))
	for _, run := range runs {
		rows = append(rows, pendingRunRow{
			RunID:       run.ID,
			Runbook:     runbooks[run.RunbookID].Name,
			RequestedBy: run.RequestedBy,
			RequestedAt: run.CreatedAt,
			Steps:       stepRows(runbooks[run.RunbookID].Steps),
		})
	}
	return rows
}

// recentRunRows renders the history, resolving each run's runbook from the
// one ListRunbooks call already made for the whole page, never a lookup per
// row.
func recentRunRows(runs []model.RunbookRun, runbooks map[string]model.Runbook) []recentRunRow {
	rows := make([]recentRunRow, 0, len(runs))
	for _, run := range runs {
		rows = append(rows, recentRunRow{
			ID:          run.ID,
			Runbook:     runbooks[run.RunbookID].Name,
			Status:      run.Status,
			RequestedBy: run.RequestedBy,
			ApprovedBy:  run.ApprovedBy,
			CreatedAt:   run.CreatedAt,
			Results:     stepResultRows(run.Results),
		})
	}
	return rows
}

// runbooksPage is what "/runbooks" renders.
type runbooksPage struct {
	page
	CanOperate bool
	Runbooks   []runbookRow
	Pending    []pendingRunRow
	Recent     []recentRunRow
}

// handleRunbooks serves "GET /runbooks": every runbook, the runs waiting for
// a person, and the newest recentRunbookRuns runs whatever they ended in.
func (s *server) handleRunbooks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	principal := viewer.Principal()

	runbooks, err := s.svc.ListRunbooks(ctx, principal)
	if err != nil {
		s.serverError(w, err)
		return
	}
	runs, err := s.svc.RunbookRuns(ctx, principal, "", recentRunbookRuns)
	if err != nil {
		s.serverError(w, err)
		return
	}
	pending, err := s.svc.PendingRunbookRuns(ctx, principal)
	if err != nil {
		s.serverError(w, err)
		return
	}
	byID := make(map[string]model.Runbook, len(runbooks))
	for _, rb := range runbooks {
		byID[rb.ID] = rb
	}

	s.render(w, "runbooks", runbooksPage{
		page:       s.newPage(ctx, "runbooks", viewer),
		CanOperate: canOperate(viewer.Role),
		Runbooks:   runbookRows(runbooks),
		Pending:    pendingRunRows(pending, byID),
		Recent:     recentRunRows(runs, byID),
	})
}

// handleRunRunbook serves "POST /runbooks/{id}/run": ask for one run of a
// runbook. requireOperator has already turned back a viewer before this
// runs.
func (s *server) handleRunRunbook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	if _, err := s.svc.StartRunbook(ctx, principal, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "runbook")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/runbooks", http.StatusSeeOther)
}

// handleApproveRun serves "POST /runbook-runs/{id}/approve": a person allows
// a run to proceed. requireOperator has already turned back a viewer before
// this runs; Service.ApproveRun is the gate that matters, since an API token
// never reaches this handler at all.
func (s *server) handleApproveRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	if _, err := s.svc.ApproveRun(ctx, principal, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "run")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/runbooks", http.StatusSeeOther)
}

// handleRejectRun serves "POST /runbook-runs/{id}/reject", the twin refusal.
func (s *server) handleRejectRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	if _, err := s.svc.RejectRun(ctx, principal, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "run")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/runbooks", http.StatusSeeOther)
}
