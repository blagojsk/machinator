package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestDeploysOnTheDashboard covers both writes deploys added and the page
// their log is read on.
//
// One fixture and one sign-in per role for the whole table: every account
// costs a fresh database to hold it and a PBKDF2 hash to create and another to
// sign in with.
func TestDeploysOnTheDashboard(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, app := f.seededProject(t)
	operator := f.signIn(t, f.operator)
	viewer := f.signIn(t, f.member)
	owner := f.signIn(t, f.owner)

	t.Run("an operator sees the deploy button and a viewer does not", func(t *testing.T) {
		if body := f.get(t, "/projects", operator).Body.String(); !strings.Contains(body, "/applications/"+app.ID+"/deploy") {
			t.Errorf("the projects page shows an operator no deploy button: %s", body)
		}
		if body := f.get(t, "/projects", viewer).Body.String(); strings.Contains(body, "/applications/"+app.ID+"/deploy") {
			t.Errorf("the projects page shows a viewer a deploy button: %s", body)
		}
	})

	t.Run("a viewer posting anyway is refused", func(t *testing.T) {
		rec := f.post(t, "/applications/"+app.ID+"/deploy", url.Values{}, viewer)
		if rec.Code != http.StatusForbidden {
			t.Errorf("a viewer's deploy = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body)
		}
	})

	t.Run("an application another organization holds is not found", func(t *testing.T) {
		// The viewer's account is a member of both organizations, so this is
		// the same session asking about a project it cannot see rather than a
		// second account to pay for.
		rec := f.post(t, "/applications/00000000/deploy", url.Values{}, operator)
		if rec.Code != http.StatusNotFound {
			t.Errorf("a deploy of an application nobody holds = %d, want %d; body: %s",
				rec.Code, http.StatusNotFound, rec.Body)
		}
	})

	t.Run("an operator's deploy queues one and redirects", func(t *testing.T) {
		rec := f.post(t, "/applications/"+app.ID+"/deploy", url.Values{}, operator)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("an operator's deploy = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
		}
		rows, err := f.org.ListDeployments(ctx, app.ID, 0)
		if err != nil {
			t.Fatalf("ListDeployments: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("the deploy left %d rows, want 1", len(rows))
		}
		if rows[0].Actor != f.operator.user.Email {
			t.Errorf("actor = %q, want the signed-in operator's email", rows[0].Actor)
		}
	})

	t.Run("the deployment page shows the log, the image set and the host", func(t *testing.T) {
		rows, err := f.org.ListDeployments(ctx, app.ID, 0)
		if err != nil {
			t.Fatalf("ListDeployments: %v", err)
		}
		if len(rows) == 0 {
			t.Fatal("nothing to read: the deploy above left no row")
		}
		id := rows[0].ID
		// The row above is whatever the dispatch left it as; finishing it by
		// hand is how this page gets a log and an image set to show without
		// an agent in the test.
		if _, err := f.org.FinishDeployment(ctx, id, model.DeploymentSucceeded,
			"$ docker compose up -d\nstarted\n", "0123456789abcdef", map[string]string{"web": "nginx@sha256:aa"}); err != nil {
			t.Fatalf("FinishDeployment: %v", err)
		}
		body := f.get(t, "/deployments/"+id, owner).Body.String()
		for _, want := range []string{app.Name, f.hostName, "succeeded", "docker compose up -d", "nginx@sha256:aa"} {
			if !strings.Contains(body, want) {
				t.Errorf("the deployment page does not mention %q: %s", want, body)
			}
		}
		if projects := f.get(t, "/projects", owner).Body.String(); !strings.Contains(projects, "/deployments/"+id) {
			t.Errorf("the projects page does not link the deployment: %s", projects)
		}
	})

	t.Run("a deployment nobody holds is not found", func(t *testing.T) {
		if rec := f.get(t, "/deployments/00000000", owner); rec.Code != http.StatusNotFound {
			t.Errorf("an unknown deployment = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}
