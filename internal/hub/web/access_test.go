package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestNarrowedViewer drives the dashboard as an operator and as a viewer who hold a grant on one project of two, both
// stored by an earlier release and both running on the fixture's host beside a container of no project.
func TestNarrowedViewer(t *testing.T) {
	f := newFixture(t)
	rows := f.earlier(t)
	f.reportStacks(t, rows)
	own, others := []string{"one-app", "one-db"}, []string{"two-app", "two-db", "plain"}
	tail := func(name string) string { return "/hosts/" + f.hostName + "/containers/" + name + "/tail" }

	for who, a := range map[string]account{"operator": f.operator, "viewer": f.member} {
		t.Run(who, func(t *testing.T) {
			session := f.signIn(t, a)
			projects := f.get(t, "/projects", session).Body.String()
			if !strings.Contains(projects, rows.One.ApplicationName) || strings.Contains(projects, rows.Two.ProjectName) {
				t.Errorf("projects drawn wrongly:\n%s", projects)
			}
			page := f.get(t, "/hosts/"+f.hostName, session).Body.String()
			table := applicationsTable(t, page)
			if !strings.Contains(table, rows.One.ApplicationName) || strings.Contains(table, rows.Two.ProjectName) {
				t.Errorf("applications drawn wrongly:\n%s", table)
			}
			for _, name := range own {
				if !strings.Contains(page, `href="`+tail(name)+`"`) {
					t.Errorf("no link to the log of %s, which is the member's own project's", name)
				}
				if rec := f.get(t, tail(name), session); rec.Code != http.StatusOK {
					t.Errorf("the log of %s = %d, want 200", name, rec.Code)
				}
			}
			for _, name := range others {
				if !strings.Contains(page, "<td>"+name+"</td>") {
					t.Errorf("%s is not listed", name)
				}
				if strings.Contains(page, tail(name)) {
					t.Errorf("a link to the log of %s is drawn", name)
				}
				if rec := f.get(t, tail(name), session); rec.Code != http.StatusForbidden {
					t.Errorf("the log of %s typed into the address bar = %d, want 403", name, rec.Code)
				}
			}
		})
	}
	t.Run("the owner has every link", func(t *testing.T) {
		page := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner)).Body.String()
		for _, name := range append(own, others...) {
			if !strings.Contains(page, `href="`+tail(name)+`"`) {
				t.Errorf("no link to the log of %s", name)
			}
		}
	})
}
