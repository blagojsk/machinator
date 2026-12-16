package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestProjectsPageRuntimeSettings checks the two things the projects page
// grew: the settings form an operator saves through, and the tasks listed
// under each application.
func TestProjectsPageRuntimeSettings(t *testing.T) {
	t.Run("the form saves one service's settings", func(t *testing.T) {
		f := newFixture(t)
		_, _, app := f.seededProject(t)
		session := f.signIn(t, f.operator)

		rec := f.post(t, "/applications/"+app.ID+"/settings", url.Values{
			"service": {"web"},
			"restart": {string(model.RestartUnlessStop)},
			"cpus":    {"0.5"},
			"memory":  {"536870912"},
			"ports":   {"8080:80\n8443:443"},
			"volumes": {"data:/var/lib/data"},
			"labels":  {"owner=platform"},
			// The one field on the form whose value is a command: split into
			// an argv here, never re-joined into a shell string.
			"healthcheck": {"curl -f http://localhost/"},
		}, session)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST settings = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
		}

		stored, err := f.org.ApplicationByID(context.Background(), app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		svc := stored.Settings.Services["web"]
		if svc.Restart != model.RestartUnlessStop || svc.CPUs != 0.5 || svc.Memory != 536870912 {
			t.Errorf("settings = %+v, want the form's values", svc)
		}
		if len(svc.Ports) != 2 || svc.Ports[0] != "8080:80" || svc.Ports[1] != "8443:443" {
			t.Errorf("ports = %v, want one per line", svc.Ports)
		}
		if svc.Labels["owner"] != "platform" {
			t.Errorf("labels = %v, want the key=value line", svc.Labels)
		}
		if svc.Healthcheck == nil || strings.Join(svc.Healthcheck.Test, " ") != "curl -f http://localhost/" {
			t.Errorf("healthcheck = %+v, want the argv the field was split into", svc.Healthcheck)
		}

		rec = f.get(t, "/projects", session)
		body := rec.Body.String()
		for _, want := range []string{"unless-stopped", "8080:80", "data:/var/lib/data", "owner=platform"} {
			if !strings.Contains(body, want) {
				t.Errorf("the projects page does not show %q: %s", want, body)
			}
		}
	})

	t.Run("a setting that cannot be rendered is refused", func(t *testing.T) {
		f := newFixture(t)
		_, _, app := f.seededProject(t)

		rec := f.post(t, "/applications/"+app.ID+"/settings", url.Values{
			"service": {"web"},
			"ports":   {"nope"},
		}, f.signIn(t, f.operator))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad settings = %d, want %d; body: %s", rec.Code, http.StatusBadRequest, rec.Body)
		}
		stored, err := f.org.ApplicationByID(context.Background(), app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if !stored.Settings.Empty() {
			t.Errorf("a refused form still wrote %+v", stored.Settings)
		}
	})

	t.Run("a viewer sees no form and cannot post one", func(t *testing.T) {
		f := newFixture(t)
		_, _, app := f.seededProject(t)
		session := f.signIn(t, f.member)

		rec := f.get(t, "/projects", session)
		if strings.Contains(rec.Body.String(), "Save settings") {
			t.Errorf("a viewer is shown the settings form: %s", rec.Body)
		}
		rec = f.post(t, "/applications/"+app.ID+"/settings", url.Values{
			"service": {"web"}, "restart": {"always"},
		}, session)
		if rec.Code != http.StatusForbidden {
			t.Errorf("a viewer's settings post = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})

	t.Run("tasks are listed under their application", func(t *testing.T) {
		f := newFixture(t)
		_, _, app := f.seededProject(t)
		if _, err := f.org.AddApplicationTask(context.Background(), model.ApplicationTask{
			ApplicationID: app.ID, Name: "nightly", Service: "web",
			Argv: []string{"ls", "/"}, Schedule: "daily at 03:30", Enabled: true,
		}); err != nil {
			t.Fatalf("AddApplicationTask: %v", err)
		}

		body := f.get(t, "/projects", f.signIn(t, f.operator)).Body.String()
		for _, want := range []string{"nightly", "daily at 03:30", "ls /"} {
			if !strings.Contains(body, want) {
				t.Errorf("the projects page does not show %q: %s", want, body)
			}
		}
	})
}
