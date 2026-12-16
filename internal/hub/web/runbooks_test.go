package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// addRunbook stores a plan directly through the store -- CreateRunbook's own
// validation and event are Service's concern, already covered in
// internal/hub/runbooks_test.go; this page only needs the row.
func (f *fixture) addRunbook(t *testing.T, name string, steps ...model.RunbookStep) model.Runbook {
	t.Helper()
	rb, err := f.org.AddRunbook(context.Background(), model.Runbook{
		Name: name, Description: "what to do when the site is down", Steps: steps, CreatedBy: "claude",
	})
	if err != nil {
		t.Fatalf("AddRunbook(%q): %v", name, err)
	}
	return rb
}

// restartStep is the one step every test below uses: it names the fixture's
// own host and needs approval, which is the case this page's approval flow
// exists for.
func (f *fixture) restartStep() model.RunbookStep {
	return model.RunbookStep{Kind: model.StepRestartUnit, Host: f.hostName, Unit: "nginx.service", NeedsApproval: true}
}

// startRun asks for one run of a runbook as an AI operator would, through an
// act token -- exactly the caller "Waiting for approval" exists for. It is
// how a test gets a pending run into the store before it drives this page's
// own approve or reject route.
func (f *fixture) startRun(t *testing.T, runbookID string) model.RunbookRun {
	t.Helper()
	actor := model.Principal{
		OrgID: f.orgID, Token: &model.Token{Name: "claude", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}
	run, err := f.svc.StartRunbook(context.Background(), actor, runbookID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	return run
}

// navRunbooksLink is the slice of the page body around the nav's Runbooks
// link, which is where its pending-count badge lives -- narrowing to it
// keeps a badge test from tripping over an unrelated "badge warn" elsewhere
// on the page.
func navRunbooksLink(body string) string {
	i := strings.Index(body, `href="/runbooks"`)
	if i == -1 {
		return ""
	}
	end := i + 200
	if end > len(body) {
		end = len(body)
	}
	return body[i:end]
}

// TestRunbooksPage covers "GET /runbooks": an operator sees the runbook's
// name, its steps and the Run button; a viewer sees the same runbook with
// none of the three write buttons the page can show.
func TestRunbooksPage(t *testing.T) {
	f := newFixture(t)
	rb := f.addRunbook(t, "restart-web", f.restartStep())
	runButton := `action="/runbooks/` + rb.ID + `/run"`

	t.Run("operator sees the runbook, its steps and the Run button", func(t *testing.T) {
		rec := f.get(t, "/runbooks", f.signIn(t, f.operator))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /runbooks = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if !strings.Contains(body, rb.Name) {
			t.Errorf("runbooks page does not mention %q:\n%s", rb.Name, body)
		}
		if !strings.Contains(body, "restart_unit nginx.service on "+f.hostName) {
			t.Errorf("runbooks page does not describe the step:\n%s", body)
		}
		if !strings.Contains(body, runButton) {
			t.Errorf("runbooks page does not offer the Run button:\n%s", body)
		}
	})

	t.Run("viewer sees the runbook with no Run, Approve or Reject button", func(t *testing.T) {
		rec := f.get(t, "/runbooks", f.signIn(t, f.member))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /runbooks as viewer = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if !strings.Contains(body, rb.Name) {
			t.Errorf("a viewer's runbooks page does not mention %q:\n%s", rb.Name, body)
		}
		if strings.Contains(body, runButton) {
			t.Errorf("a viewer's runbooks page offers the Run button:\n%s", body)
		}
		if strings.Contains(body, "/approve") || strings.Contains(body, "/reject") {
			t.Errorf("a viewer's runbooks page offers Approve or Reject:\n%s", body)
		}
	})
}

// TestPostRunRunbook covers "POST /runbooks/{id}/run": an operator's click
// redirects and leaves behind a run waiting for a person, since the
// fixture's only step needs approval.
func TestPostRunRunbook(t *testing.T) {
	f := newFixture(t)
	rb := f.addRunbook(t, "restart-web", f.restartStep())

	rec := f.post(t, "/runbooks/"+rb.ID+"/run", url.Values{}, f.signIn(t, f.operator))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /runbooks/%s/run = %d, want %d; body: %s", rb.ID, rec.Code, http.StatusSeeOther, rec.Body)
	}
	if loc := rec.Header().Get("Location"); loc != "/runbooks" {
		t.Errorf("Location = %q, want /runbooks", loc)
	}

	runs, err := f.org.ListRunbookRuns(context.Background(), rb.ID, 10)
	if err != nil {
		t.Fatalf("ListRunbookRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Status != model.RunPendingApproval || runs[0].ApprovedBy != "" {
		t.Fatalf("runs = %+v, want one run pending approval", runs)
	}
}

// TestApproveRunAsViewerIsForbidden covers requireOperator on the approve
// route: a viewer is refused outright and the run is left exactly as it was.
func TestApproveRunAsViewerIsForbidden(t *testing.T) {
	f := newFixture(t)
	rb := f.addRunbook(t, "restart-web", f.restartStep())
	run := f.startRun(t, rb.ID)

	rec := f.post(t, "/runbook-runs/"+run.ID+"/approve", url.Values{}, f.signIn(t, f.member))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer approve = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body)
	}

	still, err := f.org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if still.Status != model.RunPendingApproval || still.ApprovedBy != "" {
		t.Errorf("run = %+v, want it still waiting", still)
	}
}

// TestApproveRun covers "POST /runbook-runs/{id}/approve" for an operator:
// the redirect, and the run left carrying who allowed it.
func TestApproveRun(t *testing.T) {
	f := newFixture(t)
	rb := f.addRunbook(t, "restart-web", f.restartStep())
	run := f.startRun(t, rb.ID)

	rec := f.post(t, "/runbook-runs/"+run.ID+"/approve", url.Values{}, f.signIn(t, f.operator))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /runbook-runs/%s/approve = %d, want %d; body: %s", run.ID, rec.Code, http.StatusSeeOther, rec.Body)
	}

	approved, err := f.org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if approved.ApprovedBy != f.operator.user.Email {
		t.Errorf("approved_by = %q, want %q", approved.ApprovedBy, f.operator.user.Email)
	}
}

// TestRejectRun covers "POST /runbook-runs/{id}/reject" for an operator: the
// redirect, and the run left rejected.
func TestRejectRun(t *testing.T) {
	f := newFixture(t)
	rb := f.addRunbook(t, "restart-web", f.restartStep())
	run := f.startRun(t, rb.ID)

	rec := f.post(t, "/runbook-runs/"+run.ID+"/reject", url.Values{}, f.signIn(t, f.operator))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /runbook-runs/%s/reject = %d, want %d; body: %s", run.ID, rec.Code, http.StatusSeeOther, rec.Body)
	}

	rejected, err := f.org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if rejected.Status != model.RunRejected {
		t.Errorf("status = %q, want %q", rejected.Status, model.RunRejected)
	}
}

// TestRunbooksNavBadge covers the nav's own pending-count badge, read on
// every page, not only "/runbooks": absent with nothing pending, and naming
// the count once a run is waiting for a person.
func TestRunbooksNavBadge(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	badge := `<span class="badge warn">1</span>`

	before := f.get(t, "/", session)
	if before.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want %d; body: %s", before.Code, http.StatusOK, before.Body)
	}
	if strings.Contains(navRunbooksLink(before.Body.String()), "badge") {
		t.Errorf("nav shows a pending badge with nothing pending:\n%s", before.Body)
	}

	rb := f.addRunbook(t, "restart-web", f.restartStep())
	f.startRun(t, rb.ID)

	after := f.get(t, "/", session)
	if after.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want %d; body: %s", after.Code, http.StatusOK, after.Body)
	}
	if !strings.Contains(navRunbooksLink(after.Body.String()), badge) {
		t.Errorf("nav does not show the pending badge with one run waiting:\n%s", after.Body)
	}
}
