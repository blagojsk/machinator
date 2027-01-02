package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
