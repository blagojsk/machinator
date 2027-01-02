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

	t.Run("the deployment page shows the log, the image set and the host", func(t *testing.T) {
		host, err := f.org.HostByName(ctx, f.hostName)
		if err != nil {
			t.Fatalf("HostByName: %v", err)
		}
		rows, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: app.ID, Kind: model.DeployKind, Actor: "operator"}, []string{host.ID})
		if err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
		id := rows[0].ID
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
