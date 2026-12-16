package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// seededStorageTarget adds a storage target every backup below writes to.
// seededProject must have run first: it is what installs a secrets key on
// the fixture's store, and a target's secret access key is sealed under it
// exactly as a database's password is.
func (f *fixture) seededStorageTarget(t *testing.T) model.StorageTarget {
	t.Helper()
	target, err := f.org.AddStorageTarget(context.Background(), model.StorageTarget{
		Name:     "backups",
		Endpoint: "https://s3.example.com",
		Region:   "eu-central-1",
		Bucket:   "machinator-backups",
	}, "s3-secret-access-key")
	if err != nil {
		t.Fatalf("AddStorageTarget: %v", err)
	}
	return target
}

// seededDatabase adds a managed database to env, on the fixture's own host,
// left at the "creating" status AddDatabase gives it -- there is no agent
// here to bring it up.
func (f *fixture) seededDatabase(t *testing.T, env model.Environment, name string) model.Database {
	t.Helper()
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName(%q): %v", f.hostName, err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID:     env.ProjectID,
		EnvironmentID: env.ID,
		HostID:        host.ID,
		Name:          name,
		Engine:        model.EnginePostgreSQL,
		Version:       model.EnginePostgreSQL.DefaultVersion(),
		PublicPort:    5432,
	}, "hunter2")
	if err != nil {
		t.Fatalf("AddDatabase(%q): %v", name, err)
	}
	return db
}

// seededBackup adds a finished backup of db against target, with status --
// succeeded, failed or verified -- and size as its outcome. AddBackup itself
// always starts a backup running, so a verified one is finished succeeded
// first and then moved on, exactly as VerifyBackup does to a real one.
func (f *fixture) seededBackup(t *testing.T, db model.Database, target model.StorageTarget,
	status model.BackupStatus, size int64) model.Backup {
	t.Helper()
	ctx := context.Background()
	row, err := f.org.AddBackup(ctx, model.Backup{
		DatabaseID: db.ID,
		TargetID:   target.ID,
		Key:        model.BackupKey(f.orgID, db.ID, time.Now()),
		Actor:      "test",
	})
	if err != nil {
		t.Fatalf("AddBackup: %v", err)
	}
	finishAs := status
	if status == model.BackupVerified {
		finishAs = model.BackupSucceeded
	}
	done, err := f.org.FinishBackup(ctx, row.ID, finishAs, "ok", size)
	if err != nil {
		t.Fatalf("FinishBackup: %v", err)
	}
	if status == model.BackupVerified {
		if err := f.org.SetBackupStatus(ctx, row.ID, model.BackupVerified); err != nil {
			t.Fatalf("SetBackupStatus: %v", err)
		}
		done.Status = model.BackupVerified
	}
	return done
}

func TestProjectsPageDatabases(t *testing.T) {
	t.Run("shows a database's name, engine, status and its latest backup", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		f.seededBackup(t, db, target, model.BackupSucceeded, 2048)

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		for _, want := range []string{db.Name, string(model.EnginePostgreSQL), string(model.DatabaseCreating), "2.0 KiB"} {
			if !strings.Contains(body, want) {
				t.Errorf("projects page does not mention %q for its database: %s", want, body)
			}
		}
		if strings.Contains(body, "verified") {
			t.Errorf("projects page shows a verified marker for a merely succeeded backup: %s", body)
		}
	})

	t.Run("shows the verified marker only for a verified backup", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		f.seededBackup(t, db, target, model.BackupVerified, 4096)

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		body := rec.Body.String()
		if !strings.Contains(body, "verified") {
			t.Errorf("projects page does not show a verified marker for a verified backup: %s", body)
		}
	})

	t.Run("a database with no backup says so plainly", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		db := f.seededDatabase(t, env, "app")

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		body := rec.Body.String()
		if !strings.Contains(body, db.Name) {
			t.Errorf("projects page does not mention its database %q: %s", db.Name, body)
		}
		if !strings.Contains(body, "no backups yet") {
			t.Errorf("projects page leaves a database with no backup blank instead of saying so: %s", body)
		}
	})

	t.Run("an environment with no databases renders the page without the section and without error", func(t *testing.T) {
		f := newFixture(t)
		f.seededProject(t)

		rec := f.get(t, "/projects", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /projects = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "Databases") {
			t.Errorf("projects page shows a Databases section for an environment with none: %s", rec.Body)
		}
	})

	t.Run("a viewer sees no write form, an operator does", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		backup := f.seededBackup(t, db, target, model.BackupSucceeded, 1024)

		actions := []string{
			`action="/databases/` + db.ID + `/backup"`,
			`action="/backups/` + backup.ID + `/verify"`,
			`action="/backups/` + backup.ID + `/restore"`,
		}

		viewerBody := f.get(t, "/projects", f.signIn(t, f.member)).Body.String()
		for _, action := range actions {
			if strings.Contains(viewerBody, action) {
				t.Errorf("a viewer sees the form posting to %s: %s", action, viewerBody)
			}
		}

		operatorBody := f.get(t, "/projects", f.signIn(t, f.operator)).Body.String()
		for _, action := range actions {
			if !strings.Contains(operatorBody, action) {
				t.Errorf("an operator does not see the form posting to %s: %s", action, operatorBody)
			}
		}
	})
}

func TestBackupDatabaseForm(t *testing.T) {
	t.Run("a viewer is forbidden", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		db := f.seededDatabase(t, env, "app")

		rec := f.post(t, "/databases/"+db.ID+"/backup", url.Values{}, f.signIn(t, f.member))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /databases/%s/backup as viewer = %d, want %d; body: %s",
				db.ID, rec.Code, http.StatusForbidden, rec.Body)
		}
	})

	t.Run("an operator with no storage target configured gets a 400, not a 500", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		db := f.seededDatabase(t, env, "app")

		rec := f.post(t, "/databases/"+db.ID+"/backup", url.Values{}, f.signIn(t, f.owner))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /databases/%s/backup with no storage target = %d, want %d; body: %s",
				db.ID, rec.Code, http.StatusBadRequest, rec.Body)
		}
	})

	t.Run("an unknown database is 404", func(t *testing.T) {
		f := newFixture(t)
		rec := f.post(t, "/databases/deadbeef/backup", url.Values{}, f.signIn(t, f.owner))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST /databases/deadbeef/backup = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body)
		}
	})
}

func TestVerifyAndRestoreBackupForm(t *testing.T) {
	t.Run("verifying a failed backup is a 400, not a 500", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		backup := f.seededBackup(t, db, target, model.BackupFailed, 0)

		rec := f.post(t, "/backups/"+backup.ID+"/verify", url.Values{}, f.signIn(t, f.owner))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /backups/%s/verify on a failed backup = %d, want %d; body: %s",
				backup.ID, rec.Code, http.StatusBadRequest, rec.Body)
		}
	})

	t.Run("a second restore of a database in flight is a 409 with the refusal", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		backup := f.seededBackup(t, db, target, model.BackupSucceeded, 512)
		session := f.signIn(t, f.owner)

		// No agent answers here, so the first restore is held in flight for as long as the test runs.
		first := f.post(t, "/backups/"+backup.ID+"/restore", url.Values{}, session)
		if first.Code != http.StatusSeeOther {
			t.Fatalf("first POST /backups/%s/restore = %d, want %d; body: %s",
				backup.ID, first.Code, http.StatusSeeOther, first.Body)
		}
		second := f.post(t, "/backups/"+backup.ID+"/restore", url.Values{}, session)
		if second.Code != http.StatusConflict {
			t.Fatalf("second POST /backups/%s/restore = %d, want %d; body: %s",
				backup.ID, second.Code, http.StatusConflict, second.Body)
		}
		if !strings.Contains(second.Body.String(), hub.ErrRestoreInFlight.Error()) {
			t.Errorf("body = %q, want it to contain %q", second.Body, hub.ErrRestoreInFlight.Error())
		}
	})

	t.Run("a restore of a database being destroyed is a 409 with the refusal", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		if err := f.org.SetDatabaseStatus(context.Background(), db.ID, model.DatabaseRunning); err != nil {
			t.Fatal(err)
		}
		backup := f.seededBackup(t, db, target, model.BackupSucceeded, 512)
		actor := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "t", Scopes: []model.Scope{
			model.ScopeRead, model.ScopeAct}}, Reach: model.ReachAll()}
		// No agent answers, so the destroy holds its claim until the command times out.
		if err := f.svc.DestroyDatabase(context.Background(), actor, db); err != nil {
			t.Fatalf("DestroyDatabase: %v", err)
		}
		rec := f.post(t, "/backups/"+backup.ID+"/restore", url.Values{}, f.signIn(t, f.owner))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), hub.ErrDatabaseRemoving.Error()) {
			t.Fatalf("POST restore = %d, body %q, want 409 with the refusal", rec.Code, rec.Body)
		}
	})

	t.Run("an unknown backup is 404 for both verify and restore", func(t *testing.T) {
		f := newFixture(t)
		session := f.signIn(t, f.owner)

		verify := f.post(t, "/backups/deadbeef/verify", url.Values{}, session)
		if verify.Code != http.StatusNotFound {
			t.Errorf("POST /backups/deadbeef/verify = %d, want %d; body: %s", verify.Code, http.StatusNotFound, verify.Body)
		}
		restore := f.post(t, "/backups/deadbeef/restore", url.Values{}, session)
		if restore.Code != http.StatusNotFound {
			t.Errorf("POST /backups/deadbeef/restore = %d, want %d; body: %s", restore.Code, http.StatusNotFound, restore.Body)
		}
	})

	t.Run("a viewer is forbidden", func(t *testing.T) {
		f := newFixture(t)
		_, env, _ := f.seededProject(t)
		target := f.seededStorageTarget(t)
		db := f.seededDatabase(t, env, "app")
		backup := f.seededBackup(t, db, target, model.BackupSucceeded, 512)

		rec := f.post(t, "/backups/"+backup.ID+"/restore", url.Values{}, f.signIn(t, f.member))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /backups/%s/restore as viewer = %d, want %d; body: %s",
				backup.ID, rec.Code, http.StatusForbidden, rec.Body)
		}
	})
}
