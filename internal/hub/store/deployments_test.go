package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// deploymentFixture is a store with a key, one application and two hosts --
// what every test below deploys to. It opens with storetest.DSN rather than
// storetest.OrgFixture so the dsn is on hand for the one test that opens a
// second store with no key at all.
type deploymentFixture struct {
	st    *store.Store
	dsn   string
	orgID string
	org   *store.OrgStore
	app   model.Application
	web   model.Host
	db    model.Host
}

func newDeploymentFixture(t *testing.T) *deploymentFixture {
	t.Helper()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st := openWithKey(t, dsn, randomKey(t))
	orgRec, err := st.AddOrganization(ctx, "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(orgRec.ID)
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	web, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	db, _, err := org.AddHost(ctx, "db-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return &deploymentFixture{st: st, dsn: dsn, orgID: orgRec.ID, org: org, app: app, web: web, db: db}
}

// secondOrgApp creates another organization with one application and one
// host, for the tests that check a boundary against it.
func secondOrgApp(t *testing.T, st *store.Store) (org *store.OrgStore, app model.Application, host model.Host) {
	t.Helper()
	ctx := context.Background()
	rec, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org = st.Org(rec.ID)
	project, env := projectWithProduction(t, org, "storefront-b")
	app, err = org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "api", Kind: model.KindImage,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	host, _, err = org.AddHost(ctx, "b-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return org, app, host
}

func TestAddDeploymentsSharesOneNumber(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)

	deployed, err := f.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: f.app.ID, Kind: model.DeployKind, Commit: "abc1234", Actor: "cli",
	}, []string{f.web.ID, f.db.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	if len(deployed) != 2 {
		t.Fatalf("got %d deployments, want 2", len(deployed))
	}
	if deployed[0].Number != 1 || deployed[1].Number != 1 {
		t.Errorf("numbers = %d, %d, want both 1", deployed[0].Number, deployed[1].Number)
	}
	if deployed[0].ID == deployed[1].ID {
		t.Error("both rows share an id")
	}
	if deployed[0].HostID != f.web.ID || deployed[1].HostID != f.db.ID {
		t.Errorf("host order = %s, %s, want web then db", deployed[0].HostID, deployed[1].HostID)
	}
	for _, d := range deployed {
		if d.Status != model.DeploymentQueued {
			t.Errorf("status = %s, want queued", d.Status)
		}
		if d.ImageSet == nil {
			t.Error("image set is nil, want non-nil")
		}
	}

	t.Run("a second call gets the next number", func(t *testing.T) {
		again, err := f.org.AddDeployments(ctx, model.Deployment{
			ApplicationID: f.app.ID, Kind: model.DeployKind,
		}, []string{f.web.ID})
		if err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
		if again[0].Number != 2 {
			t.Errorf("number = %d, want 2", again[0].Number)
		}
	})

	t.Run("an unknown application is ErrNotFound", func(t *testing.T) {
		_, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: "nope", Kind: model.DeployKind}, []string{f.web.ID})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("AddDeployments = %v, want ErrNotFound", err)
		}
	})

	t.Run("no hosts is refused", func(t *testing.T) {
		if _, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, nil); err == nil {
			t.Error("accepted an empty host list")
		}
	})

	t.Run("an unknown kind is refused", func(t *testing.T) {
		if _, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: f.app.ID, Kind: "helm"}, []string{f.web.ID}); err == nil {
			t.Error("accepted an unknown kind")
		}
	})
}

func TestListAndGetDeployment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)

	first, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	if _, err := f.org.FinishDeployment(ctx, first[0].ID, model.DeploymentSucceeded,
		"built ok", "abc1234", map[string]string{"web": "acme/web@sha256:aaa"}); err != nil {
		t.Fatalf("FinishDeployment: %v", err)
	}
	second, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}

	t.Run("newest first", func(t *testing.T) {
		list, err := f.org.ListDeployments(ctx, f.app.ID, 0)
		if err != nil {
			t.Fatalf("ListDeployments: %v", err)
		}
		if len(list) != 2 || list[0].ID != second[0].ID || list[1].ID != first[0].ID {
			t.Fatalf("list = %+v, want newest first", list)
		}
	})

	t.Run("a listing carries no log", func(t *testing.T) {
		list, err := f.org.ListDeployments(ctx, f.app.ID, 0)
		if err != nil {
			t.Fatalf("ListDeployments: %v", err)
		}
		for _, d := range list {
			if d.Log != "" {
				t.Errorf("deployment %s carries a log in a listing: %q", d.ID, d.Log)
			}
		}
	})

	t.Run("DeploymentByID carries the log", func(t *testing.T) {
		got, err := f.org.DeploymentByID(ctx, first[0].ID)
		if err != nil {
			t.Fatalf("DeploymentByID: %v", err)
		}
		if got.Log != "built ok" {
			t.Errorf("log = %q, want %q", got.Log, "built ok")
		}
	})

	t.Run("missing", func(t *testing.T) {
		if _, err := f.org.DeploymentByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeploymentByID(nope) = %v, want ErrNotFound", err)
		}
	})
}

func TestClaimDeployment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)
	deployed, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	id := deployed[0].ID

	claimed, err := f.org.ClaimDeployment(ctx, id)
	if err != nil {
		t.Fatalf("ClaimDeployment: %v", err)
	}
	if claimed.Status != model.DeploymentRunning {
		t.Errorf("status = %s, want running", claimed.Status)
	}
	if claimed.StartedAt.IsZero() {
		t.Error("started_at was not set")
	}

	if _, err := f.org.ClaimDeployment(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second claim = %v, want ErrNotFound", err)
	}
}

func TestFinishDeployment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)
	deployed, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	id := deployed[0].ID
	if _, err := f.org.ClaimDeployment(ctx, id); err != nil {
		t.Fatalf("ClaimDeployment: %v", err)
	}

	imageSet := map[string]string{"web": "acme/web@sha256:aaa"}
	finished, err := f.org.FinishDeployment(ctx, id, model.DeploymentSucceeded, "build log", "abc1234", imageSet)
	if err != nil {
		t.Fatalf("FinishDeployment: %v", err)
	}
	if finished.Status != model.DeploymentSucceeded {
		t.Errorf("status = %s, want succeeded", finished.Status)
	}
	if finished.Log != "build log" || finished.Commit != "abc1234" || finished.ImageSet["web"] != imageSet["web"] {
		t.Errorf("finished = %+v", finished)
	}
	if finished.FinishedAt.IsZero() {
		t.Error("finished_at was not set")
	}

	t.Run("finishing again is ErrNotFound", func(t *testing.T) {
		if _, err := f.org.FinishDeployment(ctx, id, model.DeploymentFailed, "again", "def5678", nil); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second finish = %v, want ErrNotFound", err)
		}
	})

	t.Run("an unknown status is refused", func(t *testing.T) {
		other, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
		if err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
		if _, err := f.org.FinishDeployment(ctx, other[0].ID, model.DeploymentRunning, "", "", nil); err == nil {
			t.Error("accepted a status that is not how a deployment finishes")
		}
	})

	// A rollback's row is created carrying the image set and commit it is
	// going back to; a step that fails before it learns its own must not
	// blank either out.
	t.Run("an empty commit and image set keep what the row already held", func(t *testing.T) {
		rollback, err := f.org.AddDeployments(ctx, model.Deployment{
			ApplicationID: f.app.ID, Kind: model.RollbackKind, RollbackOf: id,
			Commit: "aaa1111", ImageSet: map[string]string{"web": "acme/web@sha256:old"},
		}, []string{f.web.ID})
		if err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
		rollbackID := rollback[0].ID
		if _, err := f.org.ClaimDeployment(ctx, rollbackID); err != nil {
			t.Fatalf("ClaimDeployment: %v", err)
		}
		finished, err := f.org.FinishDeployment(ctx, rollbackID, model.DeploymentFailed, "could not reach the host", "", nil)
		if err != nil {
			t.Fatalf("FinishDeployment: %v", err)
		}
		if finished.Commit != "aaa1111" {
			t.Errorf("commit = %q, want the row's own aaa1111", finished.Commit)
		}
		if finished.ImageSet["web"] != "acme/web@sha256:old" {
			t.Errorf("image set = %+v, want the rollback target kept", finished.ImageSet)
		}
		if finished.Log != "could not reach the host" {
			t.Errorf("log = %q", finished.Log)
		}
	})
}

// A busy application must not crowd a quiet one off the projects page: the
// ranking is per application, so the quiet one's single deploy is returned
// however many the busy one has had.
func TestLatestDeploymentsPerApplication(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)

	quiet, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.app.ProjectID, EnvironmentID: f.app.EnvironmentID, Name: "worker", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if _, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: quiet.ID, Kind: model.DeployKind}, []string{f.web.ID}); err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	for range 8 {
		if _, err := f.org.AddDeployments(ctx,
			model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID}); err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
	}

	rows, err := f.org.LatestDeploymentsPerApplication(ctx, 3)
	if err != nil {
		t.Fatalf("LatestDeploymentsPerApplication: %v", err)
	}
	byApplication := map[string][]model.Deployment{}
	for _, d := range rows {
		byApplication[d.ApplicationID] = append(byApplication[d.ApplicationID], d)
	}
	if got := len(byApplication[f.app.ID]); got != 3 {
		t.Errorf("busy application returned %d deployments, want 3", got)
	}
	if got := len(byApplication[quiet.ID]); got != 1 {
		t.Errorf("quiet application returned %d deployments, want 1", got)
	}
	// Newest first, and the log is the column a listing leaves behind.
	busy := byApplication[f.app.ID]
	if busy[0].Number != 8 || busy[2].Number != 6 {
		t.Errorf("busy numbers = %d, %d, %d, want 8, 7, 6", busy[0].Number, busy[1].Number, busy[2].Number)
	}
	if busy[0].Log != "" {
		t.Errorf("log = %q, want it left out of a listing", busy[0].Log)
	}
}

func TestQueuedDeploymentsAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)
	b, bApp, bHost := secondOrgApp(t, f.st)

	mine, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	theirs, err := b.AddDeployments(ctx,
		model.Deployment{ApplicationID: bApp.ID, Kind: model.DeployKind}, []string{bHost.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	finished, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.db.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	if _, err := f.org.FinishDeployment(ctx, finished[0].ID, model.DeploymentSucceeded, "ok", "abc", nil); err != nil {
		t.Fatalf("FinishDeployment: %v", err)
	}

	queued, err := f.st.Across().QueuedDeploymentsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("QueuedDeploymentsAcrossOrganizations: %v", err)
	}
	seen := map[string]bool{}
	for _, d := range queued {
		seen[d.ID] = true
		if d.Status != model.DeploymentQueued {
			t.Errorf("deployment %s has status %s, want queued", d.ID, d.Status)
		}
	}
	if !seen[mine[0].ID] {
		t.Error("the first organization's queued deployment was not returned")
	}
	if !seen[theirs[0].ID] {
		t.Error("the other organization's queued deployment was not returned")
	}
	if seen[finished[0].ID] {
		t.Error("a finished deployment was returned as queued")
	}
}

// TestDeploymentsDoNotCrossOrganizations is the boundary, at the layer that
// has to hold it: one organization's handle finds nothing of another's.
func TestDeploymentsDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(other.ID)

	deployed, err := f.org.AddDeployments(ctx,
		model.Deployment{ApplicationID: f.app.ID, Kind: model.DeployKind}, []string{f.web.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}

	if _, err := b.DeploymentByID(ctx, deployed[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeploymentByID = %v, want ErrNotFound", err)
	}
	t.Run("listing sees nothing", func(t *testing.T) {
		list, err := b.ListDeployments(ctx, f.app.ID, 0)
		if err != nil {
			t.Fatalf("ListDeployments: %v", err)
		}
		if len(list) != 0 {
			t.Errorf("the other organization sees %+v", list)
		}
	})
}

func TestHookSecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)

	first, err := f.org.SetHookSecret(ctx, f.app.ID)
	if err != nil {
		t.Fatalf("SetHookSecret: %v", err)
	}
	got, err := f.org.HookSecret(ctx, f.app.ID)
	if err != nil {
		t.Fatalf("HookSecret: %v", err)
	}
	if got != first {
		t.Errorf("HookSecret = %q, want %q", got, first)
	}

	t.Run("rotating replaces it", func(t *testing.T) {
		second, err := f.org.SetHookSecret(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("SetHookSecret again: %v", err)
		}
		if second == first {
			t.Error("the second secret is the same as the first")
		}
		got, err := f.org.HookSecret(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("HookSecret: %v", err)
		}
		if got != second {
			t.Errorf("HookSecret = %q, want the rotated secret %q", got, second)
		}
	})

	t.Run("no hook is ErrNotFound", func(t *testing.T) {
		project, env := projectWithProduction(t, f.org, "no-hook")
		app, err := f.org.AddApplication(ctx, model.Application{
			ProjectID: project.ID, EnvironmentID: env.ID, Name: "quiet", Kind: model.KindImage,
		})
		if err != nil {
			t.Fatalf("AddApplication: %v", err)
		}
		if _, err := f.org.HookSecret(ctx, app.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("HookSecret = %v, want ErrNotFound", err)
		}
	})

	t.Run("no secrets key is ErrNoSecretsKey", func(t *testing.T) {
		none, err := store.Open(ctx, f.dsn)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = none.Close() })
		if _, err := none.Org(f.orgID).SetHookSecret(ctx, f.app.ID); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("SetHookSecret with no key = %v, want ErrNoSecretsKey", err)
		}
	})
}

func TestApplicationAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDeploymentFixture(t)
	_, bApp, _ := secondOrgApp(t, f.st)

	for _, tc := range []struct {
		name string
		id   string
		want string
	}{
		{"the first organization's application", f.app.ID, f.app.Name},
		{"the other organization's application", bApp.ID, bApp.Name},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.st.Across().ApplicationAcrossOrganizations(ctx, tc.id)
			if err != nil {
				t.Fatalf("ApplicationAcrossOrganizations: %v", err)
			}
			if got.Name != tc.want {
				t.Errorf("name = %q, want %q", got.Name, tc.want)
			}
		})
	}

	t.Run("missing", func(t *testing.T) {
		if _, err := f.st.Across().ApplicationAcrossOrganizations(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationAcrossOrganizations(nope) = %v, want ErrNotFound", err)
		}
	})
}
