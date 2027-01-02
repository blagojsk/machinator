package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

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
