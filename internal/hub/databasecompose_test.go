package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestDatabaseComposeIsByteIdentical keeps the three engines this change did not touch exactly as they were: a
// stack re-applied by a newer hub must not differ from the one it replaces.
func TestDatabaseComposeIsByteIdentical(t *testing.T) {
	t.Parallel()
	for _, engine := range []model.DatabaseEngine{model.EnginePostgreSQL, model.EngineMySQL, model.EngineRedis} {
		for _, published := range []bool{false, true} {
			name := string(engine)
			db := model.Database{ID: "0a1b2c3d", Name: "orders", Engine: engine, Version: engine.DefaultVersion()}
			if published {
				name += "-published"
				db.PublicPort = 15000
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				want, err := os.ReadFile(filepath.Join("testdata", "compose", name+".yml"))
				if err != nil {
					t.Fatal(err)
				}
				if got := mustCompose(t, db); got != unfold(want) {
					t.Errorf("compose text changed:\n%s\nwant:\n%s", got, unfold(want))
				}
			})
		}
	}
}

// unfold joins the lines a golden file folds with a trailing fold mark, so no committed line is over the column limit.
func unfold(golden []byte) string { return strings.ReplaceAll(string(golden), foldMark+"\n", "") }

const foldMark = "\u00ab"

func TestDatabaseComposeMariaDB(t *testing.T) {
	t.Parallel()
	db := model.Database{ID: "0a1b2c3d", Name: "orders", Engine: model.EngineMariaDB, Version: "11.8"}
	want, err := os.ReadFile(filepath.Join("testdata", "compose", "mariadb.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustCompose(t, db); got != unfold(want) {
		t.Errorf("compose text:\n%s\nwant:\n%s", got, unfold(want))
	}
}

func TestDatabaseComposeRefusesAnEngineItDoesNotName(t *testing.T) {
	t.Parallel()
	for _, engine := range []model.DatabaseEngine{"mongodb", ""} {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			text, err := databaseCompose(model.Database{ID: "0a1b2c3d", Name: "orders", Engine: engine})
			if err == nil || text != "" || !strings.Contains(err.Error(), "engine") {
				t.Errorf("databaseCompose = %q, %v, want an error naming the engine", text, err)
			}
		})
	}
}

func TestCreateMariaDBDatabase(t *testing.T) {
	ctx := context.Background()

	t.Run("refuses an engine outside the four and writes no row", func(t *testing.T) {
		f := newDBFixture(t)
		_, _, err := f.CreateDatabase(ctx, f.actor, NewDatabase{
			Project: f.project, Environment: f.env, Host: f.host, Name: "app", Engine: "mongodb",
		})
		if err == nil {
			t.Fatal("accepted mongodb")
		}
		for _, engine := range []string{"postgresql", "mysql", "mariadb", "redis"} {
			if !strings.Contains(err.Error(), engine) {
				t.Errorf("error %q does not list %s", err, engine)
			}
		}
		rows, err := f.org.DatabasesOnHost(ctx, f.host.ID)
		if err != nil || len(rows) != 0 {
			t.Errorf("rows = %+v, %v, want none", rows, err)
		}
	})

	t.Run("a MariaDB database sits at revision 2 and is not a stack to re-apply", func(t *testing.T) {
		f := newDBFixture(t)
		fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
		db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EngineMariaDB, "maria"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		f.settledDatabase(t, db.ID)
		if got := f.revision(t, db.ID); got != model.StackRevisionEnvFile {
			t.Errorf("revision = %d, want %d", got, model.StackRevisionEnvFile)
		}
		rows, err := f.StacksToReapply(ctx, operatorViewer)
		if err != nil || len(rows) != 0 {
			t.Errorf("StacksToReapply = %+v, %v, want none", rows, err)
		}
		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ReapplyDatabaseStack = %v, want not found", err)
		}
	})

	t.Run("an application resolves a mysql-scheme URL, and a hand-set variable wins", func(t *testing.T) {
		f := newDBFixture(t)
		fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
		app, err := f.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindCompose,
		})
		if err != nil {
			t.Fatalf("AddApplication: %v", err)
		}
		db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EngineMariaDB, "maria"))
		if err != nil {
			t.Fatalf("CreateDatabase: %v", err)
		}
		f.settledDatabase(t, db.ID)
		name := model.DatabaseVariable("maria")
		find := func() *model.ResolvedVariable {
			resolved, err := f.ResolvedVariables(ctx, f.actor, app.ID)
			if err != nil {
				t.Fatalf("ResolvedVariables: %v", err)
			}
			for i := range resolved {
				if resolved[i].Name == name {
					return &resolved[i]
				}
			}
			return nil
		}
		got := find()
		if got == nil || !got.Secret || !strings.HasPrefix(got.Value, "mysql://root:") {
			t.Fatalf("variable = %+v, want a secret beginning mysql://root:", got)
		}
		manual := "mariadb://manual@elsewhere/maria"
		if _, err := f.SetVariable(ctx, f.actor, model.Variable{
			Scope: model.ApplicationScope, ScopeID: app.ID, Name: name, Value: manual,
		}); err != nil {
			t.Fatalf("SetVariable: %v", err)
		}
		if got := find(); got == nil || got.Value != manual {
			t.Errorf("variable = %+v, want the hand-set value", got)
		}
	})
}
