package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// seededProject installs a non-zero secrets key on the fixture's store and
// seeds a project with one environment's application: one host, one tag,
// and two variables -- a plain one and a secret -- so both the projects page
// and the host page's application table have something to show.
func (f *fixture) seededProject(t *testing.T) (model.Project, model.Environment, model.Application) {
	t.Helper()
	ctx := context.Background()

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	if err := f.st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}

	project, err := f.org.AddProject(ctx, "shop", "the storefront")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	// The operator and the viewer reach the project through grants, as a member below admin does.
	for user, role := range map[string]model.Role{f.operator.user.ID: model.RoleOperator, f.member.user.ID: model.RoleViewer} {
		if _, _, err := f.org.SetGrant(ctx, project.ID, user, role); err != nil {
			t.Fatalf("SetGrant: %v", err)
		}
	}
	envs, err := f.org.ListEnvironments(ctx, project.ID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	if len(envs) == 0 {
		t.Fatalf("project %q was created with no environments", project.Name)
	}
	env := envs[0]

	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName(%q): %v", f.hostName, err)
	}

	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		Name:          "web",
		Kind:          model.KindCompose,
		Source:        model.SourceOf(model.KindCompose, "github.com/x/y"),
		Hosts:         []string{host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	if err := f.org.SetTag(ctx, model.TagApplication, app.ID, "payments"); err != nil {
		t.Fatalf("SetTag: %v", err)
	}

	if _, err := f.org.SetVariable(ctx, model.Variable{
		Scope: model.ApplicationScope, ScopeID: app.ID, Name: "API_URL", Value: "https://x", Secret: false,
	}); err != nil {
		t.Fatalf("SetVariable (plain): %v", err)
	}
	if _, err := f.org.SetVariable(ctx, model.Variable{
		Scope: model.ApplicationScope, ScopeID: app.ID, Name: "API_KEY", Value: "hunter2", Secret: true,
	}); err != nil {
		t.Fatalf("SetVariable (secret): %v", err)
	}

	return project, env, app
}

func TestProjectsPage(t *testing.T) {
	t.Run("no secrets key, nothing seeded", func(t *testing.T) {
		f := newFixture(t)
		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "no projects configured") {
			t.Errorf("projects page with nothing seeded does not show its empty state: %s", rec.Body)
		}
	})

	t.Run("shows the hierarchy, the host and the tag", func(t *testing.T) {
		f := newFixture(t)
		project, env, app := f.seededProject(t)

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		for _, want := range []string{project.Name, env.Name, app.Name, f.hostName, "payments"} {
			if !strings.Contains(body, want) {
				t.Errorf("projects page does not mention %q: %s", want, body)
			}
		}
	})

	t.Run("redacts the secret but not the plain variable", func(t *testing.T) {
		f := newFixture(t)
		f.seededProject(t)

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		body := rec.Body.String()
		if !strings.Contains(body, "https://x") {
			t.Errorf("projects page does not show the plain variable's value: %s", body)
		}
		if strings.Contains(body, "hunter2") {
			t.Errorf("projects page leaks a secret's real value: %s", body)
		}
		// model.Redacted is "<secret>"; html/template escapes it on the way
		// out, so this is what the rendered page actually carries.
		if !strings.Contains(body, "&lt;secret&gt;") {
			t.Errorf("projects page does not show the redacted value: %s", body)
		}
	})

	t.Run("a member of the other organization sees none of it", func(t *testing.T) {
		f := newFixture(t)
		project, _, app := f.seededProject(t)

		otherViewer := f.newAccount(t, "outsider@example.com", false, map[string]model.Role{
			f.otherOrgID: model.RoleViewer,
		})
		rec := f.get(t, "/projects", f.signIn(t, otherViewer))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		for _, mustNotHave := range []string{project.Name, app.Name} {
			if strings.Contains(body, mustNotHave) {
				t.Errorf("a member of another organization sees %q on /projects: %s", mustNotHave, body)
			}
		}
	})
}

// TestHostPageApplications checks the table the host page grew: an
// application running on the host, with its project's name alongside it.
func TestHostPageApplications(t *testing.T) {
	f := newFixture(t)
	project, env, app := f.seededProject(t)

	rec := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hosts/%s = %d, want %d; body: %s", f.hostName, rec.Code, http.StatusOK, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{app.Name, project.Name, env.Name} {
		if !strings.Contains(body, want) {
			t.Errorf("host page does not mention %q in its applications table: %s", want, body)
		}
	}
}
