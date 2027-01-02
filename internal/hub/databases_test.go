package hub

import (
	"context"
	"errors"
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

// create stores a running database as an earlier release left it, and returns it with its password and no error.
func (f *dbFixture) create(t *testing.T, in NewDatabase) (model.Database, string, error) {
	t.Helper()
	ctx := context.Background()
	version := in.Version
	if version == "" {
		version = in.Engine.DefaultVersion()
	}
	db, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID: in.Project.ID, EnvironmentID: in.Environment.ID, HostID: in.Host.ID, Name: in.Name,
		Engine: in.Engine, Version: version, PublicPort: in.PublicPort,
	}, "a-password")
	if err != nil {
		return model.Database{}, "", err
	}
	if err := f.org.SetDatabaseStatus(ctx, db.ID, model.DatabaseRunning); err != nil {
		return model.Database{}, "", err
	}
	db.Status = model.DatabaseRunning
	return db, "a-password", nil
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

func TestResolveDatabase(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.create(t, f.newDatabase(model.EnginePostgreSQL, "app"))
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
	db, _, err := f.create(t, f.newDatabase(model.EnginePostgreSQL, "app"))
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
	db, _, err := f.create(t, f.newDatabase(model.EnginePostgreSQL, "app"))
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

// mustCompose is databaseCompose for a test that has no use for its error.
func mustCompose(t *testing.T, db model.Database) string {
	t.Helper()
	text, err := databaseCompose(db)
	if err != nil {
		t.Fatalf("databaseCompose(%s): %v", db.Engine, err)
	}
	return text
}
