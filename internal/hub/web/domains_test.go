package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestDomainsOnTheDashboard covers both writes the projects page grew --
// adding and removing a domain on an application's card -- and the list
// itself, following the shape TestDeploysOnTheDashboard already set for a
// write and the page that shows what it did.
func TestDomainsOnTheDashboard(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, app := f.seededProject(t)
	operator := f.signIn(t, f.operator)
	viewer := f.signIn(t, f.member)

	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName(%q): %v", f.hostName, err)
	}

	domainForm := func(name string) url.Values {
		return url.Values{"domain": {name}, "host": {host.ID}, "port": {"8080"}}
	}

	t.Run("an operator sees the domain form and a viewer does not", func(t *testing.T) {
		domainsPath := "/applications/" + app.ID + "/domains"
		if body := f.get(t, "/projects", operator).Body.String(); !strings.Contains(body, domainsPath) {
			t.Errorf("the projects page shows an operator no domain form: %s", body)
		}
		if body := f.get(t, "/projects", viewer).Body.String(); strings.Contains(body, `name="domain"`) {
			t.Errorf("the projects page shows a viewer a domain form: %s", body)
		}
	})

	t.Run("a viewer posting either write is refused", func(t *testing.T) {
		addRec := f.post(t, "/applications/"+app.ID+"/domains", domainForm("viewer.example.com"), viewer)
		if addRec.Code != http.StatusForbidden {
			t.Errorf("a viewer's domain add = %d, want %d; body: %s", addRec.Code, http.StatusForbidden, addRec.Body)
		}
		removePath := "/applications/" + app.ID + "/domains/app.example.com/delete"
		removeRec := f.post(t, removePath, url.Values{}, viewer)
		if removeRec.Code != http.StatusForbidden {
			t.Errorf("a viewer's domain remove = %d, want %d; body: %s", removeRec.Code, http.StatusForbidden, removeRec.Body)
		}
	})

	t.Run("an application nobody holds is not found", func(t *testing.T) {
		rec := f.post(t, "/applications/00000000/domains", domainForm("x.example.com"), operator)
		if rec.Code != http.StatusNotFound {
			t.Errorf("a domain add on an application nobody holds = %d, want %d; body: %s",
				rec.Code, http.StatusNotFound, rec.Body)
		}
	})

	t.Run("the page shows a stored domain", func(t *testing.T) {
		if _, err := f.org.SetDomain(ctx, model.Domain{
			ApplicationID: app.ID, HostID: host.ID, Domain: "app.example.com", Service: app.Name, Port: 8080,
		}); err != nil {
			t.Fatalf("SetDomain: %v", err)
		}
		body := f.get(t, "/projects", operator).Body.String()
		for _, want := range []string{"app.example.com", f.hostName, app.Name + ":8080"} {
			if !strings.Contains(body, want) {
				t.Errorf("the projects page does not mention %q: %s", want, body)
			}
		}
	})

}

// TestHostPageProxy covers the read-only proxy block a host's page grew: off
// by default, and on with its routes once the store carries them -- turning
// the proxy on is `mach host proxy enable`, the API and MCP, never a write
// this page makes, so both are set up directly against the store the way
// TestDeploysOnTheDashboard finishes a deployment by hand instead of running
// an agent.
func TestHostPageProxy(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, app := f.seededProject(t)
	owner := f.signIn(t, f.owner)

	t.Run("off by default", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, owner).Body.String()
		if !strings.Contains(body, "no routes configured") {
			t.Errorf("the host page does not show its empty proxy state: %s", body)
		}
	})

	t.Run("on with its routes once enabled", func(t *testing.T) {
		host, err := f.org.HostByName(ctx, f.hostName)
		if err != nil {
			t.Fatalf("HostByName(%q): %v", f.hostName, err)
		}
		if err := f.org.SetHostProxy(ctx, host.ID, true, "ops@example.com"); err != nil {
			t.Fatalf("SetHostProxy: %v", err)
		}
		if _, err := f.org.SetDomain(ctx, model.Domain{
			ApplicationID: app.ID, HostID: host.ID, Domain: "app.example.com",
			Service: app.Name, Port: 8080, TLS: true,
		}); err != nil {
			t.Fatalf("SetDomain: %v", err)
		}

		body := f.get(t, "/hosts/"+f.hostName, owner).Body.String()
		for _, want := range []string{"ops@example.com", "app.example.com", app.Name + ":8080"} {
			if !strings.Contains(body, want) {
				t.Errorf("the host page does not mention %q: %s", want, body)
			}
		}
	})
}

// TestHostPageInstantAddress covers the Applications table's Address column:
// a "-" for an application with no instant address, and a link to it, over
// the scheme it is actually served under, once one exists.
func TestHostPageInstantAddress(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, app := f.seededProject(t)
	owner := f.signIn(t, f.owner)

	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName(%q): %v", f.hostName, err)
	}

	t.Run("no instant address is a dash", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, owner).Body.String()
		row := hostAppRow(t, body, app.Name)
		if !strings.Contains(row, "<td>-</td>") {
			t.Errorf("the application row = %q, want its address cell to be a dash", row)
		}
		if strings.Contains(row, "<a href") {
			t.Errorf("the application row = %q, want no link with no instant address", row)
		}
	})

	t.Run("an instant domain becomes a link on its own row", func(t *testing.T) {
		if _, err := f.org.SetDomain(ctx, model.Domain{
			ApplicationID: app.ID, HostID: host.ID, Domain: "web-production.apps.example.com",
			Service: app.Name, Port: 80, TLS: true, Instant: true,
		}); err != nil {
			t.Fatalf("SetDomain (instant): %v", err)
		}

		body := f.get(t, "/hosts/"+f.hostName, owner).Body.String()
		row := hostAppRow(t, body, app.Name)
		wantHref := `href="https://web-production.apps.example.com"`
		if !strings.Contains(row, wantHref) {
			t.Errorf("the application row = %q, want it linking the instant address", row)
		}
		if !strings.Contains(row, "web-production.apps.example.com</a>") {
			t.Errorf("the application row = %q, want the instant address as its own link text", row)
		}
	})
}

// hostAppRow returns the single "<tr>...</tr>" block of the host page's
// Applications table whose first cell is name, failing the test if there is
// none -- what lets a test assert on that one application's row without a
// substring match landing on some other table's dash or link by accident.
func hostAppRow(t *testing.T, body, name string) string {
	t.Helper()
	marker := "<td>" + name + "</td>"
	start := strings.Index(body, marker)
	if start == -1 {
		t.Fatalf("no application row for %q: %s", name, body)
	}
	rowStart := strings.LastIndex(body[:start], "<tr>")
	rowEnd := strings.Index(body[start:], "</tr>")
	if rowStart == -1 || rowEnd == -1 {
		t.Fatalf("could not bound the row for %q: %s", name, body)
	}
	return body[rowStart : start+rowEnd+len("</tr>")]
}
