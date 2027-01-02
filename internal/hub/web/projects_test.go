package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestProjectsPage(t *testing.T) {
	t.Run("nothing stored", func(t *testing.T) {
		f := newFixture(t)
		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "no projects configured") {
			t.Errorf("projects page with nothing stored does not show its empty state: %s", rec.Body)
		}
	})

	f := newFixture(t)
	rows := f.earlier(t)
	owner := f.signIn(t, f.owner)

	t.Run("shows the hierarchy, the kind, the hosts and the tags", func(t *testing.T) {
		rec := f.get(t, "/projects", owner)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		tag := ` <span class="badge muted">payments</span>`
		for _, want := range []string{
			"<h2>" + rows.One.ProjectName + tag + "</h2>", "<h2>" + rows.Two.ProjectName + "</h2>",
			"<h3>production" + tag + "</h3>", "<h3>staging</h3>",
			"<h4>" + rows.One.ApplicationName + ` <span class="badge muted">compose</span>` +
				` <span class="badge health-unknown">unknown</span>` + tag + "</h4>",
			"<h4>" + rows.Two.ApplicationName + ` <span class="badge muted">dockerfile</span>`,
			`<p>Hosts: <a href="/hosts/` + f.hostName + `">` + f.hostName + "</a></p>",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("projects page does not contain %s:\n%s", want, body)
			}
		}
	})

	t.Run("an application that held a preview is listed in its environment", func(t *testing.T) {
		_, environment, ok := strings.Cut(f.get(t, "/projects", owner).Body.String(), "<h3>preview")
		if !ok {
			t.Fatal("the environment is not listed")
		}
		for _, want := range []string{"<h4>storefront-pr-7 ", "<h4>storefront-next ", `<a href="/hosts/relay-1">`} {
			if !strings.Contains(environment, want) {
				t.Errorf("the environment does not contain %s:\n%s", want, environment)
			}
		}
	})

	t.Run("nothing on it can be changed", func(t *testing.T) {
		_, main, ok := strings.Cut(f.get(t, "/projects", owner).Body.String(), "<main>")
		if !ok {
			t.Fatal("the page has no main")
		}
		for _, control := range []string{"<form", "<button", "<input", "<select", "<textarea"} {
			if strings.Contains(main, control) {
				t.Errorf("the page has a %s>", control)
			}
		}
	})

	t.Run("a member of the other organization sees none of it", func(t *testing.T) {
		outsider := f.newAccount(t, "outsider@example.com", false, map[string]model.Role{
			f.otherOrgID: model.RoleViewer,
		})
		rec := f.get(t, "/projects", f.signIn(t, outsider))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		for _, mustNotHave := range []string{rows.One.ProjectName, rows.One.ApplicationName, rows.Two.ProjectName} {
			if strings.Contains(rec.Body.String(), mustNotHave) {
				t.Errorf("a member of another organization sees %q on /projects: %s", mustNotHave, rec.Body)
			}
		}
	})
}

// TestHostPageApplications checks the host page's row of an application of a project: its project and its
// environment stand beside it.
func TestHostPageApplications(t *testing.T) {
	f := newFixture(t)
	rows := f.earlier(t)

	rec := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hosts/%s = %d, want %d; body: %s", f.hostName, rec.Code, http.StatusOK, rec.Body)
	}
	table := applicationsTable(t, rec.Body.String())
	for _, p := range []struct{ name, project, kind string }{
		{rows.One.ApplicationName, rows.One.ProjectName, "compose"},
		{rows.Two.ApplicationName, rows.Two.ProjectName, "dockerfile"},
	} {
		want := "<td>" + p.name + "</td>\n<td>" + p.project + "</td>\n<td>production</td>\n<td>" + p.kind + "</td>"
		if !strings.Contains(table, want) {
			t.Errorf("the Applications table does not contain %s:\n%s", want, table)
		}
	}
}
