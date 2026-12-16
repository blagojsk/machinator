package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// dbFixture is the fixture in hub_test.go with what a managed database needs
// on top of it: a secrets key, because the password and every storage
// target's secret are sealed, and one project with its production
// environment on the one online host every test below runs a database on.
type dbFixture struct {
	*fixture
	actor   model.Principal
	host    model.Host
	project model.Project
	env     model.Environment
}

func newDBFixture(t *testing.T) *dbFixture {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t, func(c *Config) {
		c.CommandTimeout = 2 * time.Second
		c.DeployTimeout = 2 * time.Second
	})
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	actor := f.principal("operator")
	host := f.online(t, "db-1")
	project, err := f.AddProject(ctx, actor, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, actor, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	return &dbFixture{fixture: f, actor: actor, host: host, project: project, env: env}
}

// newDatabase is what most tests below hand to CreateDatabase: the fixture's
// own project, environment and host, with the engine and name a test cares
// about.
func (f *dbFixture) newDatabase(engine model.DatabaseEngine, name string) NewDatabase {
	return NewDatabase{Project: f.project, Environment: f.env, Host: f.host, Name: name, Engine: engine}
}

// addStorageTarget records a storage target through the service and fails the
// test if it could not.
func (f *dbFixture) addStorageTarget(t *testing.T, name string) model.StorageTarget {
	t.Helper()
	target, err := f.AddStorageTarget(context.Background(), f.actor, model.StorageTarget{
		Name: name, Endpoint: "https://s3.example.com", Region: "us-east-1",
		Bucket: "backups", AccessKeyID: "AKIAEXAMPLE",
	}, "s3cr3taccesskey")
	if err != nil {
		t.Fatalf("AddStorageTarget(%q): %v", name, err)
	}
	return target
}

// settledDatabase polls the store until a database has left `creating`. A
// create is deliberately asynchronous, so this is what every assertion about
// its outcome waits on -- the same shape as deployFixture.settled.
func (f *dbFixture) settledDatabase(t *testing.T, id string) model.Database {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last model.Database
	for time.Now().Before(deadline) {
		got, err := f.Database(context.Background(), f.actor, id)
		if err != nil {
			t.Fatalf("Database: %v", err)
		}
		last = got
		if got.Status != model.DatabaseCreating {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for database %s to leave creating; have %+v", id, last)
	return model.Database{}
}

// settledBackup polls until a backup has left `running`.
func (f *dbFixture) settledBackup(t *testing.T, id string) model.Backup {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last model.Backup
	for time.Now().Before(deadline) {
		got, err := f.Backup(context.Background(), f.actor, id)
		if err != nil {
			t.Fatalf("Backup: %v", err)
		}
		last = got
		if got.Status != model.BackupRunning {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for backup %s to finish; have %+v", id, last)
	return model.Backup{}
}

// settledBackupStatus polls until a backup reaches exactly want -- what a
// verification waits on, since a verified backup keeps polling past
// settledBackup's "any terminal status" otherwise.
func (f *dbFixture) settledBackupStatus(t *testing.T, id string, want model.BackupStatus) model.Backup {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last model.Backup
	for time.Now().Before(deadline) {
		got, err := f.Backup(context.Background(), f.actor, id)
		if err != nil {
			t.Fatalf("Backup: %v", err)
		}
		last = got
		if got.Status == want {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for backup %s to reach %s; have %+v", id, want, last)
	return model.Backup{}
}

// settledBackups polls until a database has at least want backups, all of
// them past `running` -- what runDueBackups' queued work is checked through,
// since the ticker itself never waits on the agent either.
func (f *dbFixture) settledBackups(t *testing.T, databaseID string, want int) []model.Backup {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last []model.Backup
	for time.Now().Before(deadline) {
		rows, err := f.Backups(context.Background(), f.actor, databaseID, 0)
		if err != nil {
			t.Fatalf("Backups: %v", err)
		}
		last = rows
		done := 0
		for _, b := range rows {
			if b.Status != model.BackupRunning {
				done++
			}
		}
		if done >= want && len(rows) >= want {
			return rows
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d settled backup(s) of database %s; have %+v", want, databaseID, last)
	return nil
}

// waitForEvent polls the event log for one naming subject whose message
// contains contains. A verify or a restore changes no row a test can poll --
// only the log says what happened -- so this is what those outcomes wait on.
func (f *dbFixture) waitForEvent(t *testing.T, subject, contains string) model.Event {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		events, err := f.Events(context.Background(), f.actor, store.EventFilter{})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		for _, e := range events {
			if e.Subject == subject && strings.Contains(e.Message, contains) {
				return e
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for an event on %q containing %q", subject, contains)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitForEventKind polls for the newest event of kind.
func (f *dbFixture) waitForEventKind(t *testing.T, kind string) model.Event {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		events, err := f.Events(context.Background(), f.actor, store.EventFilter{Kind: kind})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(events) > 0 {
			return events[len(events)-1]
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for a %s event", kind)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// dbAgent stands in for the agent on the two managed-database command kinds:
// it answers every command with a canned success (or, when fail is set, the
// failure named -- scoped to failKind when that is set too) and keeps every
// command it was sent for the payload assertions to read.
type dbAgent struct {
	mu        sync.Mutex
	sent      []model.Command
	fail      string
	failKind  model.CommandKind
	sizeBytes int64
}

func (a *dbAgent) reply(cmd model.Command) model.CommandResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent = append(a.sent, cmd)
	res := model.CommandResult{ID: cmd.ID, Output: "ok\n"}
	if a.fail != "" && (a.failKind == "" || a.failKind == cmd.Kind) {
		res.Error = a.fail
		return res
	}
	res.OK = true
	res.SizeBytes = a.sizeBytes
	return res
}

func (a *dbAgent) commands() []model.Command {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]model.Command, len(a.sent))
	copy(out, a.sent)
	return out
}

func TestCreateDatabase(t *testing.T) {
	ctx := context.Background()

	t.Run("writes creating, returns the url, records the action, and settles running", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)

		db, url, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		if db.Status != model.DatabaseCreating {
			t.Errorf("status = %q, want creating", db.Status)
		}

		password, err := f.org.DatabasePassword(ctx, db.ID)
		if err != nil {
			t.Fatalf("DatabasePassword: %v", err)
		}
		if !strings.Contains(url, password) {
			t.Errorf("url = %q, want the generated password in it", url)
		}
		if !strings.Contains(url, f.host.Info.Hostname) {
			t.Errorf("url = %q, want the host's reported hostname %q in it", url, f.host.Info.Hostname)
		}

		events, err := f.Events(ctx, f.actor, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		var found bool
		for _, e := range events {
			if e.Subject == "app" && strings.Contains(e.Message, "added") {
				found = true
				if e.Actor != "operator" {
					t.Errorf("actor = %q, want operator", e.Actor)
				}
			}
		}
		if !found {
			t.Error("no action event named the create")
		}

		got := f.settledDatabase(t, db.ID)
		if got.Status != model.DatabaseRunning {
			t.Fatalf("status = %q, want running once the agent answered", got.Status)
		}
	})

	t.Run("a host that refuses fails the database", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{fail: "no space left on device"}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)

		db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		got := f.settledDatabase(t, db.ID)
		if got.Status != model.DatabaseFailed {
			t.Fatalf("status = %q, want failed", got.Status)
		}

		// The status moves before the event that says why: polling for the
		// row settling is not proof the event has landed yet.
		e := f.waitForEvent(t, "app", "could not be brought up")
		if e.Severity != model.Warning {
			t.Errorf("severity = %q, want warning", e.Severity)
		}
	})
}

// TestCreateDatabaseComposePayload checks the one-service compose file the
// hub writes for all three engines: the image, the container and volume
// names a backup and a restore depend on, the password interpolated rather
// than carried, and a published port only when one was asked for.
func TestCreateDatabaseComposePayload(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		engine     model.DatabaseEngine
		publicPort int
	}{
		{"postgresql", model.EnginePostgreSQL, 0},
		{"mysql", model.EngineMySQL, 0},
		{"mariadb", model.EngineMariaDB, 0},
		{"redis published on a port", model.EngineRedis, 16379},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDBFixture(t)
			agent := &dbAgent{}
			fakeAgent(t, f.fixture, f.host.ID, agent.reply)

			in := f.newDatabase(tc.engine, "app")
			in.PublicPort = tc.publicPort
			db, _, err := f.CreateDatabase(ctx, f.actor, in)
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			f.settledDatabase(t, db.ID)

			sent := agent.commands()
			if len(sent) != 1 {
				t.Fatalf("the host received %d commands, want 1", len(sent))
			}
			cmd := sent[0]
			if cmd.Kind != model.DeployApplication {
				t.Fatalf("kind = %q, want %q", cmd.Kind, model.DeployApplication)
			}
			if cmd.Deploy == nil {
				t.Fatal("the command carries no deploy")
			}
			compose := cmd.Deploy.Compose
			container := model.DatabaseContainer(db.ID)
			volume := model.DatabaseVolume(db.ID)

			if !strings.Contains(compose, tc.engine.Image(db.Version)) {
				t.Errorf("compose does not name the image %q:\n%s", tc.engine.Image(db.Version), compose)
			}
			if !strings.Contains(compose, `container_name: "`+container+`"`) {
				t.Errorf("compose does not name the container %q:\n%s", container, compose)
			}
			if !strings.Contains(compose, volume) {
				t.Errorf("compose does not name the volume %q:\n%s", volume, compose)
			}
			if !strings.Contains(compose, "${"+passwordVariable+"}") {
				t.Errorf("compose does not interpolate %s:\n%s", passwordVariable, compose)
			}

			password, err := f.org.DatabasePassword(ctx, db.ID)
			if err != nil {
				t.Fatalf("DatabasePassword: %v", err)
			}
			if strings.Contains(compose, password) {
				t.Error("the compose file carries the password in clear")
			}
			if cmd.Deploy.Variables[passwordVariable] != password {
				t.Errorf("Deploy.Variables[%s] = %q, want the generated password",
					passwordVariable, cmd.Deploy.Variables[passwordVariable])
			}

			if tc.engine == model.EngineMariaDB {
				for _, want := range []string{
					`MARIADB_DATABASE: "app"`, `MARIADB_ROOT_PASSWORD: "${` + passwordVariable + `}"`,
					`"data:/var/lib/mysql"`, "mariadb:11.8",
				} {
					if !strings.Contains(compose, want) {
						t.Errorf("the mariadb compose does not hold %q:\n%s", want, compose)
					}
				}
				if strings.Contains(compose, "command:") {
					t.Errorf("the mariadb compose has a command:\n%s", compose)
				}
			}
			if tc.engine == model.EngineRedis {
				for _, want := range []string{
					model.RedisPasswordVariable + `: "${` + passwordVariable + `}"`,
					"$$" + model.RedisPasswordVariable, "stop_grace_period: 5m",
				} {
					if !strings.Contains(compose, want) {
						t.Errorf("the redis compose does not hold %q:\n%s", want, compose)
					}
				}
				if strings.Contains(compose, "--requirepass") || strings.Contains(compose, "redis-server\", ") {
					t.Errorf("the redis compose still names redis-server's arguments:\n%s", compose)
				}
			}
			if tc.publicPort > 0 {
				want := fmt.Sprintf("%d:%d", tc.publicPort, tc.engine.Port())
				if !strings.Contains(compose, want) {
					t.Errorf("compose does not publish %q:\n%s", want, compose)
				}
			} else if strings.Contains(compose, "ports:") {
				t.Errorf("compose publishes a port when none was asked for:\n%s", compose)
			}
		})
	}
}

func TestCreateDatabaseRefusals(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)

	if _, _, err := f.CreateDatabase(ctx, f.actor, NewDatabase{
		Project: f.project, Environment: f.env, Host: f.host, Name: "app", Engine: "oracle",
	}); err == nil {
		t.Error("accepted an unknown engine")
	}
	if _, _, err := f.CreateDatabase(ctx, f.actor, NewDatabase{
		Project: f.project, Environment: f.env, Host: f.host, Name: "App-1", Engine: model.EnginePostgreSQL,
	}); err == nil {
		t.Error("accepted a bad name")
	}

	t.Run("a project and environment pair too long to name a compose project", func(t *testing.T) {
		longProject, err := f.AddProject(ctx, f.actor, strings.Repeat("p", 40), "")
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		longEnv, err := f.AddEnvironment(ctx, f.actor, longProject.ID, strings.Repeat("e", 40))
		if err != nil {
			t.Fatalf("AddEnvironment: %v", err)
		}
		if _, _, err := f.CreateDatabase(ctx, f.actor, NewDatabase{
			Project: longProject, Environment: longEnv, Host: f.host, Name: "app", Engine: model.EnginePostgreSQL,
		}); err == nil {
			t.Error("accepted a project and environment pair too long to name a compose project")
		}
	})
}

func TestResolveDatabase(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)

	t.Run("by id", func(t *testing.T) {
		got, err := f.ResolveDatabase(ctx, f.actor, f.env.ID, db.ID)
		if err != nil {
			t.Fatalf("ResolveDatabase: %v", err)
		}
		if got.ID != db.ID {
			t.Errorf("id = %s, want %s", got.ID, db.ID)
		}
	})

	t.Run("by name", func(t *testing.T) {
		got, err := f.ResolveDatabase(ctx, f.actor, f.env.ID, "app")
		if err != nil {
			t.Fatalf("ResolveDatabase: %v", err)
		}
		if got.ID != db.ID {
			t.Errorf("id = %s, want %s", got.ID, db.ID)
		}
	})

	t.Run("a database in another environment is not found", func(t *testing.T) {
		staging, err := f.ResolveEnvironment(ctx, f.actor, f.project.ID, "staging")
		if err != nil {
			t.Fatalf("ResolveEnvironment: %v", err)
		}
		if _, err := f.ResolveDatabase(ctx, f.actor, staging.ID, db.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveDatabase(by id) = %v, want ErrNotFound", err)
		}
		if _, err := f.ResolveDatabase(ctx, f.actor, staging.ID, "app"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveDatabase(by name) = %v, want ErrNotFound", err)
		}
	})
}

func TestDatabaseURLRecordsAnEvent(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)

	url, err := f.DatabaseURL(ctx, f.actor, db)
	if err != nil {
		t.Fatalf("DatabaseURL: %v", err)
	}
	password, err := f.org.DatabasePassword(ctx, db.ID)
	if err != nil {
		t.Fatalf("DatabasePassword: %v", err)
	}
	if !strings.Contains(url, password) {
		t.Errorf("url = %q, want the password in it", url)
	}

	events, err := f.Events(ctx, f.actor, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var found bool
	for _, e := range events {
		if e.Subject == "app" && strings.Contains(e.Message, "revealed") {
			found = true
		}
	}
	if !found {
		t.Error("DatabaseURL recorded no action event")
	}
}

// TestResolvedVariablesIncludesDatabaseURL is the promise ResolvedVariables
// makes for an application in the same environment as a managed database:
// a DATABASE_URL_<NAME> variable, marked secret, that a hand-set variable of
// the same name overrides.
func TestResolvedVariablesIncludesDatabaseURL(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)

	app, err := f.AddApplication(ctx, f.actor, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	name := model.DatabaseVariable("app")

	resolved, err := f.ResolvedVariables(ctx, f.actor, app.ID)
	if err != nil {
		t.Fatalf("ResolvedVariables: %v", err)
	}
	var found *model.ResolvedVariable
	for i := range resolved {
		if resolved[i].Name == name {
			found = &resolved[i]
		}
	}
	if found == nil {
		t.Fatalf("no %s among %+v", name, resolved)
	}
	if !found.Secret {
		t.Error("the database url is not marked secret")
	}
	wantURL, err := f.DatabaseURL(ctx, f.actor, db)
	if err != nil {
		t.Fatalf("DatabaseURL: %v", err)
	}
	if found.Value != wantURL {
		t.Errorf("value = %q, want %q", found.Value, wantURL)
	}

	t.Run("Redact hides it", func(t *testing.T) {
		redacted := Redact(resolved)
		for _, r := range redacted {
			if r.Name == name && r.Value != model.Redacted {
				t.Errorf("Redact left %q showing", r.Value)
			}
		}
	})

	t.Run("a hand-set variable of the same name wins", func(t *testing.T) {
		manual := "postgresql://manual@elsewhere/app"
		if _, err := f.SetVariable(ctx, f.actor, model.Variable{
			Scope: model.ApplicationScope, ScopeID: app.ID, Name: name, Value: manual,
		}); err != nil {
			t.Fatalf("SetVariable: %v", err)
		}
		again, err := f.ResolvedVariables(ctx, f.actor, app.ID)
		if err != nil {
			t.Fatalf("ResolvedVariables: %v", err)
		}
		var win *model.ResolvedVariable
		for i := range again {
			if again[i].Name == name {
				win = &again[i]
			}
		}
		if win == nil {
			t.Fatalf("no %s among %+v", name, again)
		}
		if win.Value != manual {
			t.Errorf("value = %q, want the hand-set value %q to win", win.Value, manual)
		}
	})
}

func TestBackupDatabase(t *testing.T) {
	ctx := context.Background()

	t.Run("a backup that succeeds", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{sizeBytes: 4096}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		f.settledDatabase(t, db.ID)
		target := f.addStorageTarget(t, "s3")

		row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		if row.Status != model.BackupRunning {
			t.Fatalf("status = %q, want running", row.Status)
		}
		done := f.settledBackup(t, row.ID)
		if done.Status != model.BackupSucceeded {
			t.Fatalf("status = %q, want succeeded", done.Status)
		}
		if done.SizeBytes != 4096 {
			t.Errorf("size_bytes = %d, want 4096", done.SizeBytes)
		}
		f.waitForEventKind(t, model.EventBackupSucceeded)
	})

	t.Run("a backup that fails", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		f.settledDatabase(t, db.ID)
		target := f.addStorageTarget(t, "s3")

		agent.mu.Lock()
		agent.fail, agent.failKind = "no space left on device", model.BackupDatabase
		agent.mu.Unlock()

		row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		done := f.settledBackup(t, row.ID)
		if done.Status != model.BackupFailed {
			t.Fatalf("status = %q, want failed", done.Status)
		}
		f.waitForEventKind(t, model.EventBackupFailed)
	})
}

// TestBackupDatabasePayload checks what the host receives to take a backup:
// the engine, the running container's name, the object key the row was given,
// and the storage target's secret access key in clear.
func TestBackupDatabasePayload(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")

	row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	f.settledBackup(t, row.ID)

	var backupCmd *model.Command
	for _, cmd := range agent.commands() {
		if cmd.Kind == model.BackupDatabase {
			c := cmd
			backupCmd = &c
		}
	}
	if backupCmd == nil {
		t.Fatal("the host received no backup_database command")
	}
	if backupCmd.Backup == nil {
		t.Fatal("the command carries no backup spec")
	}
	spec := *backupCmd.Backup
	if spec.Engine != model.EnginePostgreSQL {
		t.Errorf("engine = %q, want %q", spec.Engine, model.EnginePostgreSQL)
	}
	if spec.Container != model.DatabaseContainer(db.ID) {
		t.Errorf("container = %q, want %q", spec.Container, model.DatabaseContainer(db.ID))
	}
	if spec.Key != row.Key {
		t.Errorf("key = %q, want %q", spec.Key, row.Key)
	}
	secret, err := f.org.StorageTargetSecret(ctx, target.ID)
	if err != nil {
		t.Fatalf("StorageTargetSecret: %v", err)
	}
	if spec.Storage.SecretAccessKey != secret {
		t.Errorf("storage secret access key = %q, want the target's own in clear", spec.Storage.SecretAccessKey)
	}
}

// TestBackupTargetFallback is the order BackupDatabase picks a target in when
// none was named: the database's own schedule, then the organization's one
// target, and ErrNoStorageTarget when neither settles it.
func TestBackupTargetFallback(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)

	t.Run("no target configured is ErrNoStorageTarget", func(t *testing.T) {
		if _, err := f.BackupDatabase(ctx, f.actor, db, "", ""); !errors.Is(err, ErrNoStorageTarget) {
			t.Errorf("BackupDatabase = %v, want ErrNoStorageTarget", err)
		}
	})

	only := f.addStorageTarget(t, "only")

	t.Run("the organization's one target is used", func(t *testing.T) {
		row, err := f.BackupDatabase(ctx, f.actor, db, "", "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		if row.TargetID != only.ID {
			t.Errorf("target = %s, want the organization's one target %s", row.TargetID, only.ID)
		}
		f.settledBackup(t, row.ID)
	})

	f.addStorageTarget(t, "second")

	t.Run("more than one target with none named is ErrNoStorageTarget", func(t *testing.T) {
		if _, err := f.BackupDatabase(ctx, f.actor, db, "", ""); !errors.Is(err, ErrNoStorageTarget) {
			t.Errorf("BackupDatabase = %v, want ErrNoStorageTarget", err)
		}
	})

	scheduled := f.addStorageTarget(t, "scheduled")

	t.Run("the database's own schedule settles the ambiguity", func(t *testing.T) {
		if _, err := f.SetBackupSchedule(ctx, f.actor, db, model.BackupSchedule{
			TargetID: scheduled.ID, EveryHours: 6, AtMinute: 0, Keep: 3,
		}); err != nil {
			t.Fatalf("SetBackupSchedule: %v", err)
		}
		row, err := f.BackupDatabase(ctx, f.actor, db, "", "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		if row.TargetID != scheduled.ID {
			t.Errorf("target = %s, want the schedule's target %s", row.TargetID, scheduled.ID)
		}
		f.settledBackup(t, row.ID)
	})
}

func TestVerifyAndRestoreBackup(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")

	newSucceededBackup := func(t *testing.T) model.Backup {
		t.Helper()
		row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		row = f.settledBackup(t, row.ID)
		if row.Status != model.BackupSucceeded {
			t.Fatalf("backup status = %q, want succeeded", row.Status)
		}
		return row
	}

	t.Run("VerifyBackup queues a restore_database with Verify true and settles verified", func(t *testing.T) {
		row := newSucceededBackup(t)
		before := len(agent.commands())

		got, err := f.VerifyBackup(ctx, f.actor, row)
		if err != nil {
			t.Fatalf("VerifyBackup: %v", err)
		}
		if got.ID != row.ID {
			t.Errorf("VerifyBackup returned %s, want %s", got.ID, row.ID)
		}
		f.settledBackupStatus(t, row.ID, model.BackupVerified)

		sent := agent.commands()
		if len(sent) <= before {
			t.Fatal("VerifyBackup queued no command")
		}
		cmd := sent[len(sent)-1]
		if cmd.Kind != model.RestoreDatabase {
			t.Fatalf("kind = %q, want %q", cmd.Kind, model.RestoreDatabase)
		}
		if cmd.Backup == nil || !cmd.Backup.Verify {
			t.Errorf("Backup.Verify = %v, want true", cmd.Backup)
		}
	})

	t.Run("RestoreBackup queues the same kind with Verify false and leaves the row's status alone", func(t *testing.T) {
		row := newSucceededBackup(t)
		before := len(agent.commands())

		got, _, err := f.RestoreBackup(ctx, f.actor, row)
		if err != nil {
			t.Fatalf("RestoreBackup: %v", err)
		}
		if got.Status != row.Status {
			t.Errorf("the returned row's status is %q, want %q unchanged", got.Status, row.Status)
		}
		f.waitForEvent(t, db.Name, fmt.Sprintf("restore of %s from backup %s succeeded", db.Name, row.ID))

		after, err := f.Backup(ctx, f.actor, row.ID)
		if err != nil {
			t.Fatalf("Backup: %v", err)
		}
		if after.Status != model.BackupSucceeded {
			t.Errorf("status after the restore = %q, want succeeded, unchanged", after.Status)
		}

		sent := agent.commands()
		if len(sent) <= before {
			t.Fatal("RestoreBackup queued no command")
		}
		cmd := sent[len(sent)-1]
		if cmd.Kind != model.RestoreDatabase {
			t.Fatalf("kind = %q, want %q", cmd.Kind, model.RestoreDatabase)
		}
		if cmd.Backup == nil || cmd.Backup.Verify {
			t.Errorf("Backup.Verify = %v, want false", cmd.Backup)
		}
	})

	t.Run("VerifyBackup on a failed backup is ErrNotRestorable", func(t *testing.T) {
		agent.mu.Lock()
		agent.fail, agent.failKind = "disk full", model.BackupDatabase
		agent.mu.Unlock()
		defer func() {
			agent.mu.Lock()
			agent.fail, agent.failKind = "", ""
			agent.mu.Unlock()
		}()

		row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
		if err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		row = f.settledBackup(t, row.ID)
		if row.Status != model.BackupFailed {
			t.Fatalf("backup status = %q, want failed", row.Status)
		}
		if _, err := f.VerifyBackup(ctx, f.actor, row); !errors.Is(err, ErrNotRestorable) {
			t.Errorf("VerifyBackup on a failed backup = %v, want ErrNotRestorable", err)
		}
	})
}

// gatedAgent answers like a dbAgent, but holds every real restore until gate is closed, which is what keeps one in
// flight for as long as a test needs. The reply is built after the gate opens, so a test that changes the agent while
// the restore is held sees the change in the answer.
func gatedAgent(a *dbAgent, gate <-chan struct{}) func(model.Command) model.CommandResult {
	return func(cmd model.Command) model.CommandResult {
		if cmd.Kind == model.RestoreDatabase && cmd.Backup != nil && !cmd.Backup.Verify {
			<-gate
		}
		return a.reply(cmd)
	}
}

// restoreRequests counts the "requested" action events of real restores of db: one per restore queued.
func (f *dbFixture) restoreRequests(t *testing.T, db model.Database) int {
	t.Helper()
	events, err := f.Events(context.Background(), f.actor, store.EventFilter{Kind: model.EventAction, Subject: db.Name})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	n := 0
	for _, e := range events {
		if strings.HasPrefix(e.Message, "restore of database "+db.Name+" ") {
			n++
		}
	}
	return n
}

// waitRestoreFree waits until no restore of the database is marked in flight.
func (f *dbFixture) waitRestoreFree(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.restoreMu.Lock()
		_, busy := f.restoring[id]
		f.restoreMu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the restore never left the in-flight set")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRestoreInFlight is the refusal of a second restore of one database while the first has not ended.
func TestRestoreInFlight(t *testing.T) {
	ctx := context.Background()

	// setup holds one restore of "app" in flight and returns the fixture, both databases' backups and a release.
	setup := func(t *testing.T, agent *dbAgent) (f *dbFixture, app model.Database, backups map[string]model.Backup,
		release func()) {
		t.Helper()
		f = newDBFixture(t)
		gate := make(chan struct{})
		var once sync.Once
		release = func() { once.Do(func() { close(gate) }) }
		fakeAgent(t, f.fixture, f.host.ID, gatedAgent(agent, gate))
		t.Cleanup(release)
		target := f.addStorageTarget(t, "s3")
		backups = map[string]model.Backup{}
		for _, name := range []string{"app", "other"} {
			db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, name))
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			f.settledDatabase(t, db.ID)
			if name == "app" {
				app = db
			}
			for _, key := range []string{name, name + "-2"} {
				row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
				if err != nil {
					t.Fatalf("BackupDatabase: %v", err)
				}
				backups[key] = f.settledBackup(t, row.ID)
			}
		}
		if _, _, err := f.RestoreBackup(ctx, f.actor, backups["app"]); err != nil {
			t.Fatalf("the first RestoreBackup: %v", err)
		}
		return f, app, backups, release
	}

	t.Run("a second request while one is in flight", func(t *testing.T) {
		tests := []struct {
			name     string
			backup   string
			verify   bool
			wantErr  bool
			wantSent int // real restores requested for "app" afterwards
		}{
			{"the same backup is refused", "app", false, true, 1},
			{"another backup of the same database is refused", "app-2", false, true, 1},
			{"a verification of the same database is accepted", "app-2", true, false, 1},
			{"a restore of another database is accepted", "other", false, false, 1},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				f, app, backups, _ := setup(t, &dbAgent{})
				var err error
				if tt.verify {
					_, err = f.VerifyBackup(ctx, f.actor, backups[tt.backup])
				} else {
					_, _, err = f.RestoreBackup(ctx, f.actor, backups[tt.backup])
				}
				if tt.wantErr != errors.Is(err, ErrRestoreInFlight) || (err != nil) != tt.wantErr {
					t.Errorf("request = %v, want ErrRestoreInFlight: %v", err, tt.wantErr)
				}
				if got := f.restoreRequests(t, app); got != tt.wantSent {
					t.Errorf("restores of app requested = %d, want %d", got, tt.wantSent)
				}
			})
		}
	})

	t.Run("a new restore is accepted once the first has ended", func(t *testing.T) {
		for _, tt := range []struct {
			name string
			fail string
			want string
		}{
			{"ok", "", "succeeded"},
			{"failed", "disk full", "failed"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				agent := &dbAgent{}
				f, app, backups, release := setup(t, agent)
				agent.mu.Lock()
				agent.fail, agent.failKind = tt.fail, model.RestoreDatabase
				agent.mu.Unlock()
				release()
				f.waitForEvent(t, app.Name, fmt.Sprintf("restore of %s from backup %s %s", app.Name, backups["app"].ID, tt.want))
				f.waitRestoreFree(t, app.ID)
				if _, _, err := f.RestoreBackup(ctx, f.actor, backups["app-2"]); err != nil {
					t.Errorf("RestoreBackup after the first ended %s = %v, want accepted", tt.name, err)
				}
			})
		}
	})
}

// TestRestoreAcceptedAfterTheLastEnded is the window between one restore's end and the next restore's acceptance: the
// next restore is accepted the moment the end event can be read, and the clock has not moved, so the end event and
// the next restore's since carry the same instant. That event is not the next restore's outcome.
func TestRestoreAcceptedAfterTheLastEnded(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	turns := make(chan struct{})
	fakeAgent(t, f.fixture, f.host.ID, func(cmd model.Command) model.CommandResult {
		if cmd.Kind == model.RestoreDatabase && cmd.Backup != nil && !cmd.Backup.Verify {
			<-turns
		}
		return (&dbAgent{}).reply(cmd)
	})
	t.Cleanup(func() { close(turns) })
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	backup := f.settledBackup(t, row.ID)

	if _, _, err := f.RestoreBackup(ctx, f.actor, backup); err != nil {
		t.Fatalf("the first RestoreBackup: %v", err)
	}
	turns <- struct{}{}
	ended := f.waitForEvent(t, db.Name, fmt.Sprintf("restore of %s from backup %s succeeded", db.Name, backup.ID))

	// No wait for the database to be free: the end event is what the first call's caller saw, and a restore asked
	// for then must be accepted.
	_, since, err := f.RestoreBackup(ctx, f.actor, backup)
	if err != nil {
		t.Fatalf("RestoreBackup right after the first one's end event = %v, want accepted", err)
	}
	if since.Before(ended.At) {
		t.Errorf("since = %v, want it no earlier than the first restore's end event at %v", since, ended.At)
	}
	if outcome, done, err := f.RestoreOutcomeSince(ctx, f.actor, backup.ID, since); err != nil || done {
		t.Fatalf("RestoreOutcomeSince before the second restore ended = %q, %v, %v, want nothing", outcome, done, err)
	}

	f.clock.advance(time.Second)
	turns <- struct{}{}
	deadline := time.Now().Add(10 * time.Second)
	for {
		outcome, done, err := f.RestoreOutcomeSince(ctx, f.actor, backup.ID, since)
		if err != nil {
			t.Fatalf("RestoreOutcomeSince: %v", err)
		}
		if done {
			if outcome != "succeeded" {
				t.Errorf("RestoreOutcomeSince = %q, want succeeded", outcome)
			}
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatal("the second restore's own end event was never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRestoreQueueFailureFreesTheDatabase is the path where a restore is entered and then fails to queue.
func TestRestoreQueueFailureFreesTheDatabase(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	row = f.settledBackup(t, row.ID)
	broken := row
	broken.TargetID = "no-such-target"
	if _, _, err := f.RestoreBackup(ctx, f.actor, broken); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("RestoreBackup of a backup whose target is gone = %v, want store.ErrNotFound", err)
	}
	if _, _, err := f.RestoreBackup(ctx, f.actor, row); err != nil {
		t.Errorf("RestoreBackup after the queueing failure = %v, want accepted", err)
	}
}

// TestRunDueBackups is the ticker: a due schedule is queued with the
// schedule's own actor and its last_run moved, and a second sweep in the same
// minute queues nothing more.
func TestRunDueBackups(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	if _, err := f.SetBackupSchedule(ctx, f.actor, db, model.BackupSchedule{
		TargetID: target.ID, EveryHours: 1, AtMinute: 0, Keep: 2,
	}); err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}

	f.runDueBackups(ctx)
	backups := f.settledBackups(t, db.ID, 1)
	if len(backups) != 1 {
		t.Fatalf("backups = %+v, want exactly one queued", backups)
	}
	if backups[0].Actor != ScheduleActor {
		t.Errorf("actor = %q, want %q", backups[0].Actor, ScheduleActor)
	}

	sched, err := f.BackupSchedule(ctx, f.actor, db.ID)
	if err != nil {
		t.Fatalf("BackupSchedule: %v", err)
	}
	if !sched.LastRun.Equal(f.clock.Now()) {
		t.Errorf("last_run = %v, want %v", sched.LastRun, f.clock.Now())
	}

	// The schedule is not due again for another hour: this second sweep
	// never reaches the branch that would queue a backup at all.
	f.runDueBackups(ctx)
	again, err := f.Backups(ctx, f.actor, db.ID, 0)
	if err != nil {
		t.Fatalf("Backups: %v", err)
	}
	if len(again) != 1 {
		t.Errorf("a second sweep in the same minute left %d backups, want 1", len(again))
	}
}

// TestRunDueBackupsPrunesAtTheTarget is the other half of the ticker: the
// object at the storage target is deleted before the row is, for whatever is
// beyond the schedule's keep. The target's endpoint is an httptest server so
// the DELETE it receives can be observed directly.
func TestRunDueBackupsPrunesAtTheTarget(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)

	var mu sync.Mutex
	var deletes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deletes = append(deletes, r.URL.Path)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	target, err := f.AddStorageTarget(ctx, f.actor, model.StorageTarget{
		Name: "prune-target", Endpoint: srv.URL, Region: "us-east-1", Bucket: "backups",
		AccessKeyID: "AKIAEXAMPLE", PathStyle: true,
	}, "s3cr3taccesskey")
	if err != nil {
		t.Fatalf("AddStorageTarget: %v", err)
	}

	sched, err := f.SetBackupSchedule(ctx, f.actor, db, model.BackupSchedule{
		TargetID: target.ID, EveryHours: 1, AtMinute: 0, Keep: 1,
	})
	if err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}
	// Not due: without this, runDueBackups would queue a third backup of its
	// own before the prune below runs, making the counts asserted on racy.
	if err := f.org.MarkBackupScheduleRun(ctx, sched.ID, time.Time{}, f.clock.Now()); err != nil {
		t.Fatalf("MarkBackupScheduleRun: %v", err)
	}

	first, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	first = f.settledBackup(t, first.ID)
	if first.Status != model.BackupSucceeded {
		t.Fatalf("first backup status = %q, want succeeded", first.Status)
	}

	f.clock.advance(time.Minute)
	second, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	second = f.settledBackup(t, second.ID)
	if second.Status != model.BackupSucceeded {
		t.Fatalf("second backup status = %q, want succeeded", second.Status)
	}

	f.runDueBackups(ctx)

	mu.Lock()
	gotDeletes := append([]string(nil), deletes...)
	mu.Unlock()
	if len(gotDeletes) != 1 {
		t.Fatalf("the target received %d DELETEs, want 1: %v", len(gotDeletes), gotDeletes)
	}
	if !strings.Contains(gotDeletes[0], first.Key) {
		t.Errorf("DELETE path = %q, want it to name the oldest backup's key %q", gotDeletes[0], first.Key)
	}

	if _, err := f.Backup(ctx, f.actor, first.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the pruned backup's row = %v, want it gone", err)
	}
	if _, err := f.Backup(ctx, f.actor, second.ID); err != nil {
		t.Errorf("the kept backup's row: %v, want it still there", err)
	}
}

func TestRestoreOutcomeSince(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	type ended struct {
		after   time.Duration // after the start of the test
		backup  string
		verb    string
		message string
	}
	since := base.Add(time.Hour)
	tests := []struct {
		name   string
		events []ended
		want   string
		done   bool
	}{
		{"no event at all is not an outcome", nil, "", false},
		{"an outcome before since is not answered", []ended{
			{30 * time.Minute, "this", "restore of", "succeeded"},
		}, "", false},
		{"a success after since is answered", []ended{
			{90 * time.Minute, "this", "restore of", "succeeded"},
		}, "succeeded", true},
		{"a failure after since is answered with no detail", []ended{
			{90 * time.Minute, "this", "restore of", "failed: disk full"},
		}, "failed", true},
		{"the outcome after since wins over an earlier one", []ended{
			{30 * time.Minute, "this", "restore of", "succeeded"},
			{90 * time.Minute, "this", "restore of", "failed: boom"},
		}, "failed", true},
		{"the oldest outcome after since is this restore's, not a later restore's", []ended{
			{90 * time.Minute, "this", "restore of", "succeeded"},
			{100 * time.Minute, "this", "restore of", "failed: boom"},
		}, "succeeded", true},
		{"another backup's outcome is not answered", []ended{
			{90 * time.Minute, "other", "restore of", "succeeded"},
		}, "", false},
		{"a verification of the same backup is not a restore", []ended{
			{90 * time.Minute, "this", "verification of", "succeeded"},
		}, "", false},
		{"the request line is not an outcome", []ended{
			{90 * time.Minute, "this", "restore of database", "requested by operator"},
		}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backups := map[string]model.Backup{}
			for _, name := range []string{"this", "other"} {
				row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
				if err != nil {
					t.Fatalf("BackupDatabase: %v", err)
				}
				backups[name] = f.settledBackup(t, row.ID)
			}
			for _, e := range tt.events {
				err := f.Emit(ctx, f.orgID, model.Event{
					At: base.Add(e.after), HostID: db.HostID, Kind: model.EventAction, Subject: db.Name,
					Message: fmt.Sprintf("%s %s from backup %s %s", e.verb, db.Name, backups[e.backup].ID, e.message),
				})
				if err != nil {
					t.Fatalf("Emit: %v", err)
				}
			}
			got, done, err := f.RestoreOutcomeSince(ctx, f.actor, backups["this"].ID, since)
			if err != nil {
				t.Fatalf("RestoreOutcomeSince: %v", err)
			}
			if got != tt.want || done != tt.done {
				t.Errorf("RestoreOutcomeSince = %q, %v, want %q, %v", got, done, tt.want, tt.done)
			}
		})
	}

	t.Run("an unknown backup is an error, not an outcome", func(t *testing.T) {
		_, done, err := f.RestoreOutcomeSince(ctx, f.actor, "no-such-backup", since)
		if !errors.Is(err, store.ErrNotFound) || done {
			t.Errorf("RestoreOutcomeSince = done %v, %v, want store.ErrNotFound", done, err)
		}
	})
}

// mustCompose is databaseCompose for a test that has no use for its error.
func mustCompose(t *testing.T, db model.Database) string {
	t.Helper()
	text, err := databaseCompose(db)
	if err != nil {
		t.Fatalf("databaseCompose(%s): %v", db.Engine, err)
	}
	return text
}
