package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// seededRedisAt1 adds a Redis database on the fixture's host and sets it back to revision 1, as one created before
// the release that added the page is.
func (f *fixture) seededRedisAt1(t *testing.T, env model.Environment, name string) model.Database {
	t.Helper()
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID: env.ProjectID, EnvironmentID: env.ID, HostID: host.ID, Name: name,
		Engine: model.EngineRedis, Version: model.EngineRedis.DefaultVersion(),
	}, "hunter2")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	if err := f.org.SetDatabaseStackRevision(ctx, db.ID, model.StackRevisionCommandLine); err != nil {
		t.Fatalf("SetDatabaseStackRevision: %v", err)
	}
	return db
}

func TestStacksPage(t *testing.T) {
	f := newFixture(t)
	_, env, _ := f.seededProject(t)
	redis := f.seededRedisAt1(t, env, "cache")
	pg := f.seededDatabase(t, env, "orders")
	if err := f.org.SetDatabaseStackRevision(context.Background(), pg.ID, model.StackRevisionCommandLine); err != nil {
		t.Fatal(err)
	}
	admin := f.signIn(t, f.admin)
	action := `action="/admin/stacks/databases/` + redis.ID + `/reapply"`

	t.Run("the platform operator sees the row, the count and the downtime", func(t *testing.T) {
		rec := f.get(t, "/admin/stacks", admin)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
		}
		body := rec.Body.String()
		for _, want := range []string{"1 stack(s)", "cache", "fixture", f.hostName, "v0.1.0", "Redis database", action,
			"Re-apply a database when it is quiet", "needs its agent updated first"} {
			if !strings.Contains(body, want) {
				t.Errorf("the page does not contain %q: %s", want, body)
			}
		}
		if strings.Contains(body, "orders") {
			t.Error("a PostgreSQL database is listed")
		}
	})

	t.Run("nobody else finds it", func(t *testing.T) {
		for name, account := range map[string]account{"owner": f.owner, "operator": f.operator, "member": f.member} {
			session := f.signIn(t, account)
			if rec := f.get(t, "/admin/stacks", session); rec.Code != http.StatusNotFound {
				t.Errorf("GET as %s = %d, want 404", name, rec.Code)
			}
			rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}, session)
			if rec.Code != http.StatusNotFound {
				t.Errorf("POST as %s = %d, want 404", name, rec.Code)
			}
		}
		if rec := f.get(t, "/admin/stacks"); rec.Code != http.StatusSeeOther {
			t.Errorf("signed out = %d, want a redirect to sign in", rec.Code)
		}
		if rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}); rec.Code != http.StatusSeeOther {
			t.Errorf("POST signed out = %d, want a redirect to sign in", rec.Code)
		}
	})

	t.Run("the admin page links to it for the operator alone", func(t *testing.T) {
		if body := f.get(t, "/admin", admin).Body.String(); !strings.Contains(body, `href="/admin/stacks"`) {
			t.Error("the admin page does not link to the stacks")
		}
	})

	t.Run("a refused press", func(t *testing.T) {
		session := admin
		for _, path := range []string{
			"/admin/stacks/databases/" + pg.ID + "/reapply",
			"/admin/stacks/databases/00000000/reapply",
			"/admin/stacks/tunnels/00000000/reapply",
		} {
			if rec := f.post(t, path, url.Values{}, session); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s = %d, want 404", path, rec.Code)
			}
		}
	})

	t.Run("an offline host has no button", func(t *testing.T) {
		host, _ := f.org.HostByName(context.Background(), f.hostName)
		if err := f.org.SetHostOnline(context.Background(), host.ID, false); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.org.SetHostOnline(context.Background(), host.ID, true) }()
		body := f.get(t, "/admin/stacks", admin).Body.String()
		if strings.Contains(body, action) || !strings.Contains(body, "offline") {
			t.Errorf("the offline row offers a button or does not say offline: %s", body)
		}
		rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}, admin)
		if rec.Code != http.StatusConflict {
			t.Errorf("POST for an offline host = %d, want 409", rec.Code)
		}
	})

	t.Run("a press answers at once and the row shows re-applying with no button", func(t *testing.T) {
		session := admin
		rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}, session)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/stacks" {
			t.Fatalf("POST = %d to %q, want 303 to /admin/stacks", rec.Code, rec.Header().Get("Location"))
		}
		body := f.get(t, "/admin/stacks", session).Body.String()
		if !strings.Contains(body, "re-applying") || strings.Contains(body, action) {
			t.Errorf("the row does not show re-applying without a button: %s", body)
		}
		if rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}, session); rec.Code != http.StatusConflict {
			t.Errorf("a second press = %d, want 409", rec.Code)
		}
	})
}

func TestStacksReapplyOfADatabaseBeingDestroyedIs409(t *testing.T) {
	f := newFixture(t)
	_, env, _ := f.seededProject(t)
	redis := f.seededRedisAt1(t, env, "cache")
	if err := f.org.SetDatabaseStatus(context.Background(), redis.ID, model.DatabaseRunning); err != nil {
		t.Fatal(err)
	}
	actor := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "t", Scopes: []model.Scope{
		model.ScopeRead, model.ScopeAct}}, Reach: model.ReachAll()}
	if err := f.svc.DestroyDatabase(context.Background(), actor, redis); err != nil {
		t.Fatalf("DestroyDatabase: %v", err)
	}
	rec := f.post(t, "/admin/stacks/databases/"+redis.ID+"/reapply", url.Values{}, f.signIn(t, f.admin))
	if rec.Code != http.StatusConflict {
		t.Errorf("POST = %d, want 409; body: %s", rec.Code, rec.Body)
	}
}

func TestStacksPageListsATunnel(t *testing.T) {
	f := newFixture(t)
	f.seededProject(t) // installs the secrets key a credential is sealed under
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf",
		model.TunnelCredentialConfig{AccountID: "a", ZoneID: "z", APIToken: "t"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.org.SetHostTunnel(ctx, host.ID, cred.ID, "shop.example.com", "p"); err != nil {
		t.Fatal(err)
	}
	body := f.get(t, "/admin/stacks", f.signIn(t, f.admin)).Body.String()
	for _, want := range []string{"Cloudflare tunnel", `action="/admin/stacks/tunnels/` + host.ID + `/reapply"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not contain %q: %s", want, body)
		}
	}
}

func TestStacksPageIsEmptyWhenEveryStackIsCurrent(t *testing.T) {
	f := newFixture(t)
	body := f.get(t, "/admin/stacks", f.signIn(t, f.admin)).Body.String()
	if !strings.Contains(body, "0 stack(s)") || !strings.Contains(body, "holds its secret in a file") {
		t.Errorf("the empty page: %s", body)
	}
}
