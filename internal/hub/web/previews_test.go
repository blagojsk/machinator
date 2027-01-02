package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// previewSetup stores preview settings and one branch preview of the seeded shop application.
func previewSetup(t *testing.T, f *fixture) (model.Application, model.Preview) {
	t.Helper()
	ctx := context.Background()
	_, _, app := f.seededProject(t)
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.org.SetHostWildcard(ctx, host.ID, "preview.example.test"); err != nil {
		t.Fatal(err)
	}
	if err := f.org.SetHostProxy(ctx, host.ID, true, "ops@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.org.SetPreviewSettings(ctx, model.PreviewSettings{
		ApplicationID: app.ID, Enabled: true, HostID: host.ID, MaxCount: 1, MaxAgeDays: 14,
		CPUs: 1, Memory: 512 << 20,
	}); err != nil {
		t.Fatalf("SetPreviewSettings: %v", err)
	}
	pv, _, err := f.org.CreatePreview(ctx, store.NewPreview{
		Application: model.Application{ProjectID: app.ProjectID, EnvironmentID: app.EnvironmentID, Name: app.Name + "-feature",
			Kind: app.Kind, Source: app.Source, Hosts: app.Hosts},
		BaseApplicationID: app.ID, Kind: model.PreviewBranch, Label: "feature", Ref: "feature", MaxCount: 1,
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	return app, pv
}

func TestPreviewsOnTheProjectsPage(t *testing.T) {
	f := newFixture(t)
	app, pv := previewSetup(t, f)
	stranger := f.newAccount(t, "stranger@example.com", false, map[string]model.Role{f.orgID: model.RoleViewer})
	settingsPath := "/applications/" + app.ID + "/previews/settings"
	createPath := "/applications/" + app.ID + "/previews"
	removePath := "/previews/" + pv.ID + "/remove"

	t.Run("an owner sees the list, Remove, the create form and the settings form", func(t *testing.T) {
		body := f.get(t, "/projects", f.signIn(t, f.owner)).Body.String()
		for _, want := range []string{pv.Name, "branch feature", removePath, createPath, settingsPath, "Save preview settings"} {
			if !strings.Contains(body, want) {
				t.Errorf("the owner's page lacks %q", want)
			}
		}
		if strings.Contains(body, ">"+pv.Name+"</h4>") {
			t.Errorf("the preview is drawn as an application of its own")
		}
	})
	t.Run("an operator with a grant sees the list, Remove and create and no settings form", func(t *testing.T) {
		op := f.signIn(t, f.operator)
		body := f.get(t, "/projects", op).Body.String()
		for _, want := range []string{pv.Name, removePath, createPath} {
			if !strings.Contains(body, want) {
				t.Errorf("the operator's page lacks %q", want)
			}
		}
		if strings.Contains(body, settingsPath) {
			t.Errorf("the operator is drawn the settings form")
		}
		if rec := f.post(t, settingsPath, url.Values{"enabled": {"on"}}, op); rec.Code != http.StatusForbidden {
			t.Errorf("a posted settings form = %d, want 403", rec.Code)
		}
	})
	t.Run("a viewer grant draws the list and no button, and every post is 403", func(t *testing.T) {
		member := f.signIn(t, f.member)
		body := f.get(t, "/projects", member).Body.String()
		if !strings.Contains(body, pv.Name) {
			t.Errorf("the viewer does not see the preview")
		}
		for _, bad := range []string{removePath, createPath, settingsPath} {
			if strings.Contains(body, bad) {
				t.Errorf("the viewer is drawn %q", bad)
			}
		}
		for _, path := range []string{settingsPath, createPath, removePath} {
			if rec := f.post(t, path, url.Values{"branch": {"b"}, "label": {"b"}}, member); rec.Code != http.StatusForbidden {
				t.Errorf("POST %s = %d, want 403", path, rec.Code)
			}
		}
	})
	t.Run("a member with no grant sees nothing of it and every post is 404", func(t *testing.T) {
		cookie := f.signIn(t, stranger)
		body := f.get(t, "/projects", cookie).Body.String()
		if strings.Contains(body, pv.Name) || strings.Contains(body, removePath) {
			t.Errorf("the page shows the project's previews")
		}
		for _, path := range []string{settingsPath, createPath, removePath} {
			if rec := f.post(t, path, url.Values{"branch": {"b"}, "label": {"b"}}, cookie); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s = %d, want 404", path, rec.Code)
			}
		}
	})
}

func TestPreviewTextIsEscaped(t *testing.T) {
	f := newFixture(t)
	app, pv := previewSetup(t, f)
	ctx := context.Background()
	if err := f.org.SetPreviewError(ctx, pv.ApplicationID, "<script>alert(1)</script>"); err != nil {
		t.Fatal(err)
	}
	_ = app
	body := f.get(t, "/projects", f.signIn(t, f.owner)).Body.String()
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "&lt;script&gt;alert(1)") {
		t.Errorf("the error text is not escaped:\n%s", body)
	}
}
