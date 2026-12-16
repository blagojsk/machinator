package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// databaseFixture is a store with a key, one project with its two default
// environments, and one host -- what every test below runs a managed
// database or a storage target against.
type databaseFixture struct {
	st      *store.Store
	org     *store.OrgStore
	orgID   string
	project model.Project
	prod    model.Environment
	staging model.Environment
	hostID  string
}

func newDatabaseFixture(t *testing.T) *databaseFixture {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	project, prod := projectWithProduction(t, org, "shop")
	staging, err := org.EnvironmentByName(ctx, project.ID, "staging")
	if err != nil {
		t.Fatalf("EnvironmentByName(staging): %v", err)
	}
	host, _, err := org.AddHost(ctx, "db-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return &databaseFixture{
		st: st, org: org, orgID: orgID, project: project, prod: prod, staging: staging, hostID: host.ID,
	}
}

// addDatabase records a PostgreSQL database in the environment named --
// f.prod when environmentID is "" -- and fails the test if it could not.
func (f *databaseFixture) addDatabase(t *testing.T, name, environmentID string) model.Database {
	t.Helper()
	if environmentID == "" {
		environmentID = f.prod.ID
	}
	db, err := f.org.AddDatabase(context.Background(), model.Database{
		ProjectID: f.project.ID, EnvironmentID: environmentID, HostID: f.hostID,
		Name: name, Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase(%q): %v", name, err)
	}
	return db
}

// addTarget records a storage target and fails the test if it could not.
func (f *databaseFixture) addTarget(t *testing.T, name string) model.StorageTarget {
	t.Helper()
	target, err := f.org.AddStorageTarget(context.Background(), model.StorageTarget{
		Name: name, Endpoint: "https://s3.example.com", Region: "us-east-1",
		Bucket: "backups", AccessKeyID: "AKIAEXAMPLE",
	}, "s3cr3taccesskey")
	if err != nil {
		t.Fatalf("AddStorageTarget(%q): %v", name, err)
	}
	return target
}

func TestAddDatabaseSealsThePassword(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)

	db := f.addDatabase(t, "app", "")
	if db.Status != model.DatabaseCreating {
		t.Errorf("status = %q, want creating", db.Status)
	}

	// The row itself never carries the password: model.Database has no field
	// for it. What is on disk is checked directly here, which is the part a
	// type alone cannot prove.
	n, err := f.st.Count(ctx, `SELECT COUNT(*) FROM databases WHERE id = $1 AND credentials_ciphertext = $2`,
		db.ID, []byte("s3cr3tpassword"))
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if n != 0 {
		t.Error("the password is stored in the clear")
	}

	password, err := f.org.DatabasePassword(ctx, db.ID)
	if err != nil {
		t.Fatalf("DatabasePassword: %v", err)
	}
	if password != "s3cr3tpassword" {
		t.Errorf("DatabasePassword = %q, want the password it was created with", password)
	}

	t.Run("another organization cannot read the row at all", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		b := f.st.Org(other.ID)
		if _, err := b.DatabaseByID(ctx, db.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabaseByID = %v, want ErrNotFound", err)
		}
		if _, err := b.DatabasePassword(ctx, db.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabasePassword = %v, want ErrNotFound", err)
		}
	})
}

func TestAddDatabaseRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)

	tests := []struct {
		name string
		db   model.Database
	}{
		{"an unknown engine", model.Database{
			ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
			Name: "app", Engine: "oracle", Version: "19",
		}},
		{"an invalid name", model.Database{
			ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
			Name: "App-1", Engine: model.EnginePostgreSQL, Version: "18-alpine",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.org.AddDatabase(ctx, tc.db, "password"); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestAddDatabaseUniqueName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	f.addDatabase(t, "app", f.prod.ID)

	t.Run("the same name in the same environment fails", func(t *testing.T) {
		_, err := f.org.AddDatabase(ctx, model.Database{
			ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
			Name: "app", Engine: model.EngineMySQL, Version: "8",
		}, "another-password")
		if err == nil {
			t.Error("accepted a second database of the same name in the same environment")
		}
	})

	t.Run("the same name in another environment is fine", func(t *testing.T) {
		if _, err := f.org.AddDatabase(ctx, model.Database{
			ProjectID: f.project.ID, EnvironmentID: f.staging.ID, HostID: f.hostID,
			Name: "app", Engine: model.EnginePostgreSQL, Version: "18-alpine",
		}, "yet-another-password"); err != nil {
			t.Errorf("AddDatabase in another environment: %v", err)
		}
	})
}

func TestListAndGetDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	prod := f.addDatabase(t, "app", f.prod.ID)
	staging := f.addDatabase(t, "app", f.staging.ID)

	t.Run("every environment", func(t *testing.T) {
		got, err := f.org.ListDatabases(ctx, "")
		if err != nil {
			t.Fatalf("ListDatabases: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d databases, want 2", len(got))
		}
	})

	t.Run("one environment", func(t *testing.T) {
		got, err := f.org.ListDatabases(ctx, f.prod.ID)
		if err != nil {
			t.Fatalf("ListDatabases: %v", err)
		}
		if len(got) != 1 || got[0].ID != prod.ID {
			t.Fatalf("ListDatabases(prod) = %+v, want only %s", got, prod.ID)
		}
	})

	t.Run("DatabaseByID", func(t *testing.T) {
		got, err := f.org.DatabaseByID(ctx, prod.ID)
		if err != nil {
			t.Fatalf("DatabaseByID: %v", err)
		}
		if got.Name != "app" || got.EnvironmentID != f.prod.ID {
			t.Errorf("DatabaseByID = %+v", got)
		}
	})

	t.Run("DatabaseByName", func(t *testing.T) {
		got, err := f.org.DatabaseByName(ctx, f.staging.ID, "app")
		if err != nil {
			t.Fatalf("DatabaseByName: %v", err)
		}
		if got.ID != staging.ID {
			t.Errorf("DatabaseByName(staging, app) = %s, want %s", got.ID, staging.ID)
		}
	})

	t.Run("missing", func(t *testing.T) {
		if _, err := f.org.DatabaseByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabaseByID(nope) = %v, want ErrNotFound", err)
		}
		if _, err := f.org.DatabaseByName(ctx, f.prod.ID, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabaseByName(nope) = %v, want ErrNotFound", err)
		}
	})

	t.Run("another organization sees nothing", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		b := f.st.Org(other.ID)
		if _, err := b.DatabaseByID(ctx, prod.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabaseByID = %v, want ErrNotFound", err)
		}
		if _, err := b.DatabaseByName(ctx, f.prod.ID, "app"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DatabaseByName = %v, want ErrNotFound", err)
		}
		list, err := b.ListDatabases(ctx, "")
		if err != nil {
			t.Fatalf("ListDatabases: %v", err)
		}
		if len(list) != 0 {
			t.Errorf("the other organization sees %+v", list)
		}
	})
}

// TestDatabasesOnHost is the database equivalent of TestApplicationsAndHosts:
// a database is found by the host it runs on, a host running none of its own
// gets an empty slice back rather than an error, and another organization
// sees nothing at all.
func TestDatabasesOnHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")

	t.Run("on the host it names", func(t *testing.T) {
		got, err := f.org.DatabasesOnHost(ctx, f.hostID)
		if err != nil {
			t.Fatalf("DatabasesOnHost: %v", err)
		}
		if len(got) != 1 || got[0].ID != db.ID {
			t.Fatalf("DatabasesOnHost(%s) = %+v, want only %s", f.hostID, got, db.ID)
		}
	})

	t.Run("not on a host it does not", func(t *testing.T) {
		got, err := f.org.DatabasesOnHost(ctx, "other-host")
		if err != nil {
			t.Fatalf("DatabasesOnHost: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("DatabasesOnHost(other-host) = %+v, want none", got)
		}
	})

	t.Run("another organization sees nothing", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		got, err := f.st.Org(other.ID).DatabasesOnHost(ctx, f.hostID)
		if err != nil {
			t.Fatalf("DatabasesOnHost: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("the other organization sees %+v", got)
		}
	})
}

func TestSetDatabaseStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")

	if err := f.org.SetDatabaseStatus(ctx, db.ID, model.DatabaseRunning); err != nil {
		t.Fatalf("SetDatabaseStatus: %v", err)
	}
	got, err := f.org.DatabaseByID(ctx, db.ID)
	if err != nil {
		t.Fatalf("DatabaseByID: %v", err)
	}
	if got.Status != model.DatabaseRunning {
		t.Errorf("status = %q, want running", got.Status)
	}

	t.Run("an unknown status is refused", func(t *testing.T) {
		if err := f.org.SetDatabaseStatus(ctx, db.ID, "booting"); err == nil {
			t.Error("accepted a status that is not one of the four")
		}
	})
}

// TestDeleteDatabaseCascades checks that a database takes its schedule and
// its backups with it: DeleteDatabase leaves no row behind that names a
// database that is gone.
func TestDeleteDatabaseCascades(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")

	if _, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 6, AtMinute: 0, Keep: 3, TargetID: target.ID,
	}); err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}
	if _, err := f.org.AddBackup(ctx, model.Backup{
		DatabaseID: db.ID, TargetID: target.ID, Key: "k", Actor: "test",
	}); err != nil {
		t.Fatalf("AddBackup: %v", err)
	}

	if err := f.org.DeleteDatabase(ctx, db.ID); err != nil {
		t.Fatalf("DeleteDatabase: %v", err)
	}

	if n, err := f.st.Count(ctx, `SELECT COUNT(*) FROM backups`); err != nil {
		t.Fatalf("Count(backups): %v", err)
	} else if n != 0 {
		t.Errorf("backups = %d, want 0", n)
	}
	if n, err := f.st.Count(ctx, `SELECT COUNT(*) FROM backup_schedules`); err != nil {
		t.Fatalf("Count(backup_schedules): %v", err)
	} else if n != 0 {
		t.Errorf("backup_schedules = %d, want 0", n)
	}
	if _, err := f.org.DatabaseByID(ctx, db.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DatabaseByID after delete = %v, want ErrNotFound", err)
	}
}

func TestStorageTargetSealsTheSecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	target := f.addTarget(t, "s3")

	n, err := f.st.Count(ctx, `SELECT COUNT(*) FROM storage_targets WHERE id = $1 AND secret_ciphertext = $2`,
		target.ID, []byte("s3cr3taccesskey"))
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if n != 0 {
		t.Error("the secret access key is stored in the clear")
	}

	secret, err := f.org.StorageTargetSecret(ctx, target.ID)
	if err != nil {
		t.Fatalf("StorageTargetSecret: %v", err)
	}
	if secret != "s3cr3taccesskey" {
		t.Errorf("StorageTargetSecret = %q, want the secret it was created with", secret)
	}

	byName, err := f.org.StorageTargetByName(ctx, "s3")
	if err != nil {
		t.Fatalf("StorageTargetByName: %v", err)
	}
	if byName.ID != target.ID {
		t.Errorf("StorageTargetByName = %s, want %s", byName.ID, target.ID)
	}

	t.Run("another organization cannot read it", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		b := f.st.Org(other.ID)
		if _, err := b.StorageTargetByID(ctx, target.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("StorageTargetByID = %v, want ErrNotFound", err)
		}
		if _, err := b.StorageTargetSecret(ctx, target.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("StorageTargetSecret = %v, want ErrNotFound", err)
		}
	})
}

func TestDeleteStorageTargetRefusesWhenNamed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")

	t.Run("named by a backup", func(t *testing.T) {
		target := f.addTarget(t, "backup-target")
		row, err := f.org.AddBackup(ctx, model.Backup{DatabaseID: db.ID, TargetID: target.ID, Key: "k", Actor: "test"})
		if err != nil {
			t.Fatalf("AddBackup: %v", err)
		}

		err = f.org.DeleteStorageTarget(ctx, target.ID)
		if err == nil {
			t.Fatal("deleted a storage target a backup still names")
		}
		if !strings.Contains(err.Error(), "still name") {
			t.Errorf("error = %q, want it to mention what still names the target", err)
		}

		if err := f.org.DeleteBackup(ctx, row.ID); err != nil {
			t.Fatalf("DeleteBackup: %v", err)
		}
		if err := f.org.DeleteStorageTarget(ctx, target.ID); err != nil {
			t.Errorf("DeleteStorageTarget once nothing names it: %v", err)
		}
	})

	t.Run("named by a schedule", func(t *testing.T) {
		target := f.addTarget(t, "schedule-target")
		if _, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
			DatabaseID: db.ID, EveryHours: 1, AtMinute: 0, Keep: 1, TargetID: target.ID,
		}); err != nil {
			t.Fatalf("SetBackupSchedule: %v", err)
		}

		err := f.org.DeleteStorageTarget(ctx, target.ID)
		if err == nil {
			t.Fatal("deleted a storage target a schedule still names")
		}
		if !strings.Contains(err.Error(), "still name") {
			t.Errorf("error = %q, want it to mention what still names the target", err)
		}

		if err := f.org.DeleteBackupSchedule(ctx, db.ID); err != nil {
			t.Fatalf("DeleteBackupSchedule: %v", err)
		}
		if err := f.org.DeleteStorageTarget(ctx, target.ID); err != nil {
			t.Errorf("DeleteStorageTarget once nothing names it: %v", err)
		}
	})
}

func TestSetBackupScheduleUpsert(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")

	first, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 6, AtMinute: 30, Keep: 5, TargetID: target.ID,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}
	if err := f.org.MarkBackupScheduleRun(ctx, first.ID, time.Time{}, base); err != nil {
		t.Fatalf("MarkBackupScheduleRun: %v", err)
	}

	second, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 12, AtMinute: 45, Keep: 10, TargetID: target.ID,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule again: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("id changed from %s to %s, want one row kept", first.ID, second.ID)
	}
	if second.EveryHours != 12 || second.AtMinute != 45 || second.Keep != 10 {
		t.Errorf("second = %+v, want the replaced fields", second)
	}
	if !second.LastRun.Equal(base) {
		t.Errorf("LastRun = %v, want %v kept across the replace", second.LastRun, base)
	}

	n, err := f.st.Count(ctx, `SELECT COUNT(*) FROM backup_schedules WHERE database_id = $1`, db.ID)
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if n != 1 {
		t.Errorf("backup_schedules for the database = %d, want 1", n)
	}

	bad := []struct {
		name string
		s    model.BackupSchedule
	}{
		{"every_hours 0", model.BackupSchedule{DatabaseID: db.ID, EveryHours: 0, AtMinute: 0, Keep: 1, TargetID: target.ID}},
		{"at_minute 60", model.BackupSchedule{DatabaseID: db.ID, EveryHours: 1, AtMinute: 60, Keep: 1, TargetID: target.ID}},
		{"keep 0", model.BackupSchedule{DatabaseID: db.ID, EveryHours: 1, AtMinute: 0, Keep: 0, TargetID: target.ID}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.org.SetBackupSchedule(ctx, tc.s); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// TestMarkBackupScheduleRun is the compare-and-swap two hubs sweeping the
// same minute rely on to queue one backup between them, not two.
func TestMarkBackupScheduleRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")
	sched, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 1, AtMinute: 0, Keep: 1, TargetID: target.ID,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}
	if !sched.LastRun.IsZero() {
		t.Fatalf("a fresh schedule has LastRun = %v, want the zero time", sched.LastRun)
	}

	t.Run("was matching the NULL last_run succeeds", func(t *testing.T) {
		if err := f.org.MarkBackupScheduleRun(ctx, sched.ID, time.Time{}, base); err != nil {
			t.Fatalf("MarkBackupScheduleRun: %v", err)
		}
		got, err := f.org.BackupScheduleFor(ctx, db.ID)
		if err != nil {
			t.Fatalf("BackupScheduleFor: %v", err)
		}
		if !got.LastRun.Equal(base) {
			t.Errorf("LastRun = %v, want %v", got.LastRun, base)
		}
	})

	t.Run("a stale was is ErrNotFound", func(t *testing.T) {
		err := f.org.MarkBackupScheduleRun(ctx, sched.ID, time.Time{}, base.Add(time.Minute))
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("MarkBackupScheduleRun with a stale was = %v, want ErrNotFound", err)
		}
	})

	t.Run("was matching the now-set last_run succeeds", func(t *testing.T) {
		if err := f.org.MarkBackupScheduleRun(ctx, sched.ID, base, base.Add(time.Hour)); err != nil {
			t.Fatalf("MarkBackupScheduleRun: %v", err)
		}
	})
}

func TestFinishBackup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")

	row, err := f.org.AddBackup(ctx, model.Backup{DatabaseID: db.ID, TargetID: target.ID, Key: "key-1", Actor: "test"})
	if err != nil {
		t.Fatalf("AddBackup: %v", err)
	}
	if row.Status != model.BackupRunning {
		t.Errorf("status = %q, want running", row.Status)
	}
	if row.StartedAt.IsZero() {
		t.Error("started_at was not set")
	}

	finished, err := f.org.FinishBackup(ctx, row.ID, model.BackupSucceeded, "wrote 10 bytes", 10)
	if err != nil {
		t.Fatalf("FinishBackup: %v", err)
	}
	if finished.Status != model.BackupSucceeded || finished.SizeBytes != 10 || finished.Log != "wrote 10 bytes" {
		t.Errorf("finished = %+v", finished)
	}
	if finished.FinishedAt.IsZero() {
		t.Error("finished_at was not set")
	}

	t.Run("finishing again is ErrNotFound", func(t *testing.T) {
		if _, err := f.org.FinishBackup(ctx, row.ID, model.BackupFailed, "again", 0); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second FinishBackup = %v, want ErrNotFound", err)
		}
	})

	t.Run("an unfinishing status is refused", func(t *testing.T) {
		other, err := f.org.AddBackup(ctx, model.Backup{DatabaseID: db.ID, TargetID: target.ID, Key: "key-2", Actor: "test"})
		if err != nil {
			t.Fatalf("AddBackup: %v", err)
		}
		if _, err := f.org.FinishBackup(ctx, other.ID, model.BackupVerified, "", 0); err == nil {
			t.Error("accepted verified as a status a backup finishes with")
		}
		if _, err := f.org.FinishBackup(ctx, other.ID, model.BackupRunning, "", 0); err == nil {
			t.Error("accepted running as a status a backup finishes with")
		}
	})

	t.Run("SetBackupStatus moves a finished backup to verified", func(t *testing.T) {
		if err := f.org.SetBackupStatus(ctx, row.ID, model.BackupVerified); err != nil {
			t.Fatalf("SetBackupStatus: %v", err)
		}
		got, err := f.org.BackupByID(ctx, row.ID)
		if err != nil {
			t.Fatalf("BackupByID: %v", err)
		}
		if got.Status != model.BackupVerified {
			t.Errorf("status = %q, want verified", got.Status)
		}
	})

	t.Run("an unknown backup status is refused", func(t *testing.T) {
		if err := f.org.SetBackupStatus(ctx, row.ID, "archived"); err == nil {
			t.Error("accepted a status that is not one of the four")
		}
	})
}

// TestPrunableBackups is the ranking the nightly prune depends on: succeeded
// (and verified) rows and failed rows are ranked separately, each keeping its
// own newest keep, and a running backup is never a candidate.
func TestPrunableBackups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")

	at := base
	add := func(key string, status model.BackupStatus) model.Backup {
		at = at.Add(time.Minute)
		startedAt := at
		f.st.Clock = func() time.Time { return startedAt }
		row, err := f.org.AddBackup(ctx, model.Backup{DatabaseID: db.ID, TargetID: target.ID, Key: key, Actor: "test"})
		if err != nil {
			t.Fatalf("AddBackup(%s): %v", key, err)
		}
		if status == model.BackupRunning {
			return row
		}
		at = at.Add(time.Minute)
		finishedAt := at
		f.st.Clock = func() time.Time { return finishedAt }
		row, err = f.org.FinishBackup(ctx, row.ID, status, "", 0)
		if err != nil {
			t.Fatalf("FinishBackup(%s): %v", key, err)
		}
		return row
	}

	var succeeded []model.Backup
	for i := range 4 {
		succeeded = append(succeeded, add(keyOf("succeeded", i), model.BackupSucceeded))
	}
	var failed []model.Backup
	for i := range 3 {
		failed = append(failed, add(keyOf("failed", i), model.BackupFailed))
	}
	running := add("running-1", model.BackupRunning)

	got, err := f.org.PrunableBackups(ctx, db.ID, 2)
	if err != nil {
		t.Fatalf("PrunableBackups: %v", err)
	}
	want := []model.Backup{succeeded[0], succeeded[1], failed[0]}
	if len(got) != len(want) {
		t.Fatalf("PrunableBackups returned %d backups, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].ID != w.ID {
			t.Errorf("result[%d] = %s (key %s), want %s (key %s), oldest first", i, got[i].ID, got[i].Key, w.ID, w.Key)
		}
	}
	for _, b := range got {
		if b.ID == running.ID {
			t.Error("a running backup was returned as prunable")
		}
	}
	kept := []model.Backup{succeeded[2], succeeded[3], failed[1], failed[2]}
	prunable := map[string]bool{}
	for _, b := range got {
		prunable[b.ID] = true
	}
	for _, k := range kept {
		if prunable[k.ID] {
			t.Errorf("backup %s (key %s) is inside its own keep window and should not be prunable", k.ID, k.Key)
		}
	}
}

// keyOf names a backup object for a test that only cares which group it
// belongs to.
func keyOf(group string, i int) string {
	return group + "-" + string(rune('a'+i))
}

func TestListBackups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	dbA := f.addDatabase(t, "app_a", f.prod.ID)
	dbB, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID: f.project.ID, EnvironmentID: f.staging.ID, HostID: f.hostID,
		Name: "app_a", Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, "another-password")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	target := f.addTarget(t, "s3")

	at := base
	add := func(db model.Database) model.Backup {
		at = at.Add(time.Minute)
		startedAt := at
		f.st.Clock = func() time.Time { return startedAt }
		row, err := f.org.AddBackup(ctx, model.Backup{DatabaseID: db.ID, TargetID: target.ID, Key: "k", Actor: "test"})
		if err != nil {
			t.Fatalf("AddBackup: %v", err)
		}
		return row
	}
	a1 := add(dbA)
	b1 := add(dbB)
	a2 := add(dbA)

	t.Run("one database, newest first", func(t *testing.T) {
		got, err := f.org.ListBackups(ctx, dbA.ID, 0)
		if err != nil {
			t.Fatalf("ListBackups: %v", err)
		}
		if len(got) != 2 || got[0].ID != a2.ID || got[1].ID != a1.ID {
			t.Fatalf("ListBackups(dbA) = %+v, want [a2, a1]", got)
		}
	})

	t.Run("every database, newest first", func(t *testing.T) {
		got, err := f.org.ListBackups(ctx, "", 0)
		if err != nil {
			t.Fatalf("ListBackups: %v", err)
		}
		if len(got) != 3 || got[0].ID != a2.ID || got[1].ID != b1.ID || got[2].ID != a1.ID {
			t.Fatalf("ListBackups(\"\") = %+v, want [a2, b1, a1]", got)
		}
	})

	t.Run("limit", func(t *testing.T) {
		got, err := f.org.ListBackups(ctx, "", 1)
		if err != nil {
			t.Fatalf("ListBackups: %v", err)
		}
		if len(got) != 1 || got[0].ID != a2.ID {
			t.Fatalf("ListBackups(limit 1) = %+v, want [a2]", got)
		}
	})
}

func TestBackupSchedulesAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)
	db := f.addDatabase(t, "app", "")
	target := f.addTarget(t, "s3")
	mine, err := f.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 6, AtMinute: 0, Keep: 3, TargetID: target.ID,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}

	otherOrg, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(otherOrg.ID)
	otherProject, otherEnv := projectWithProduction(t, b, "storefront-b")
	otherHost, _, err := b.AddHost(ctx, "b-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	otherDB, err := b.AddDatabase(ctx, model.Database{
		ProjectID: otherProject.ID, EnvironmentID: otherEnv.ID, HostID: otherHost.ID,
		Name: "app", Engine: model.EngineRedis, Version: "7-alpine",
	}, "password")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	otherTarget, err := b.AddStorageTarget(ctx, model.StorageTarget{
		Name: "s3", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "backups", AccessKeyID: "AKIA",
	}, "secret")
	if err != nil {
		t.Fatalf("AddStorageTarget: %v", err)
	}
	theirs, err := b.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: otherDB.ID, EveryHours: 1, AtMinute: 15, Keep: 1, TargetID: otherTarget.ID,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}

	all, err := f.st.Across().BackupSchedulesAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("BackupSchedulesAcrossOrganizations: %v", err)
	}
	seen := map[string]bool{}
	for _, s := range all {
		seen[s.ID] = true
	}
	if !seen[mine.ID] {
		t.Error("the first organization's schedule was not returned")
	}
	if !seen[theirs.ID] {
		t.Error("the other organization's schedule was not returned")
	}
}

func TestMoreDatabasesMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDatabaseFixture(t)

	t.Run("mariadb is accepted at stack revision 2", func(t *testing.T) {
		db, err := f.org.AddDatabase(ctx, model.Database{
			ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
			Name: "maria", Engine: model.EngineMariaDB, Version: "11.8",
		}, "s3cr3tpassword")
		if err != nil {
			t.Fatalf("AddDatabase: %v", err)
		}
		got, err := f.org.DatabaseByID(ctx, db.ID)
		if err != nil || got.Engine != model.EngineMariaDB {
			t.Fatalf("read back %+v, %v", got, err)
		}
		if rev, err := f.org.DatabaseStackRevision(ctx, db.ID); err != nil || rev != model.StackRevisionEnvFile {
			t.Errorf("revision = %d, %v, want %d", rev, err, model.StackRevisionEnvFile)
		}
	})

	t.Run("the check refuses an engine outside the four", func(t *testing.T) {
		err := f.st.Exec(ctx, fmt.Sprintf(`INSERT INTO databases (id, org_id, project_id, environment_id, host_id, name,
			engine, version, credentials_ciphertext, status, created_at) VALUES ('deadbeef', '%s', '%s', '%s', '%s',
			'raw', 'mongodb', '7', '\x00'::bytea, 'running', now())`, f.orgID, f.project.ID, f.prod.ID, f.hostID))
		if err == nil || !strings.Contains(err.Error(), "databases_engine_check") {
			t.Errorf("raw insert of mongodb: %v, want a violation of databases_engine_check", err)
		}
	})

	t.Run("the file runs twice and leaves one check", func(t *testing.T) {
		body, err := store.MigrationBody("036_more_databases.sql")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.st.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		n := count(t, f.st, `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'databases'::regclass
			AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%engine%'`)
		if n != 1 {
			t.Errorf("%d checks on engine, want 1", n)
		}
	})
}
