package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// previewSetup enables previews on the seeded shop application and creates one branch preview, as an operator would
// through Service, and returns them with the settings and remove paths the dashboard posts to.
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
	setup := model.Principal{OrgID: f.orgID, Reach: model.ReachAll(), Token: &model.Token{
		Name: "setup", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}}}
	yes := true
	if _, err := f.svc.SetPreviewSettings(ctx, setup, app.ID, previewEnable(&yes, &host.ID)); err != nil {
		t.Fatalf("SetPreviewSettings: %v", err)
	}
	pv, err := f.svc.CreatePreview(ctx, setup, previewBranch(app.ID, "feature", "feature"))
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	return app, pv
}

func TestPreviewsOnTheProjectsPage(t *testing.T) {
	f := newFixture(t, queueOnly)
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
	t.Run("a refusal answers its sentence", func(t *testing.T) {
		op := f.signIn(t, f.operator)
		rec := f.post(t, createPath, url.Values{"branch": {"second"}, "label": {"second"}}, op)
		want := "the application already has its maximum number of previews"
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("create at the cap = %d %q", rec.Code, rec.Body.String())
		}
	})
	t.Run("a create writes its row and an event naming the viewer", func(t *testing.T) {
		owner := f.signIn(t, f.owner)
		// Raise the cap through the form, then create.
		rec := f.post(t, settingsPath, url.Values{
			"enabled": {"on"}, "host": {previewHostID(t, f)}, "max_count": {"5"}, "max_age_days": {"14"},
		}, owner)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("settings = %d %s", rec.Code, rec.Body)
		}
		rec = f.post(t, createPath, url.Values{"branch": {"second"}, "label": {"second"}}, owner)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("create = %d %s", rec.Code, rec.Body)
		}
		rows, err := f.org.Previews(context.Background(), store.PreviewFilter{})
		if err != nil || len(rows) != 2 {
			t.Fatalf("previews = %+v, %v", rows, err)
		}
		events, err := f.org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatal(err)
		}
		var named bool
		for _, e := range events {
			if strings.Contains(e.Message, "second") && e.Actor == f.owner.user.Email {
				named = true
			}
		}
		if !named {
			t.Errorf("no event names %s: %+v", f.owner.user.Email, events)
		}
	})
	t.Run("remove marks the row removing", func(t *testing.T) {
		rec := f.post(t, removePath, url.Values{}, f.signIn(t, f.operator))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("remove = %d %s", rec.Code, rec.Body)
		}
		got, err := f.org.PreviewByID(context.Background(), pv.ID)
		if err != nil || got.Status != model.PreviewRemoving {
			t.Errorf("preview = %+v, %v", got, err)
		}
	})
}

func TestPreviewTextIsEscaped(t *testing.T) {
	f := newFixture(t, queueOnly)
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

func previewHostID(t *testing.T, f *fixture) string {
	t.Helper()
	host, err := f.org.HostByName(context.Background(), f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	return host.ID
}

func queueOnly(c *hub.Config) { c.QueueOnly = true }

func previewEnable(on *bool, host *string) hub.PreviewSettingsUpdate {
	return hub.PreviewSettingsUpdate{Enabled: on, Host: host, MaxCount: intPtr(1)}
}

func previewBranch(appID, branch, label string) hub.PreviewRequest {
	return hub.PreviewRequest{ApplicationID: appID, Branch: branch, Label: label}
}

func intPtr(n int) *int { return &n }

func TestPreviewDeployThatCannotBeQueuedIs503(t *testing.T) {
	f := newFixture(t, queueOnly)
	app, _ := previewSetup(t, f)
	owner := f.signIn(t, f.owner)
	rec := f.post(t, "/applications/"+app.ID+"/previews/settings", url.Values{
		"enabled": {"on"}, "host": {previewHostID(t, f)}, "max_count": {"5"}, "max_age_days": {"14"},
	}, owner)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("settings = %d %s", rec.Code, rec.Body)
	}
	storetest.Exec(t, f.st, `CREATE FUNCTION refuse_deploy() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'deploy refused'; END $$;
		CREATE TRIGGER refuse_deploy BEFORE INSERT ON deployments FOR EACH ROW EXECUTE FUNCTION refuse_deploy()`)
	rec = f.post(t, "/applications/"+app.ID+"/previews", url.Values{"branch": {"second"}, "label": {"second"}}, owner)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "the preview's deploy could not be queued; try again") {
		t.Errorf("create = %d %q, want 503 with the sentence", rec.Code, rec.Body.String())
	}
}
