package store_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// emptiedStepKinds are the three step kinds whose output migration 033 empties.
var emptiedStepKinds = map[string]bool{
	"run_application_task": true, "deploy_application": true, "rollback_application": true,
}

// ownedDatabase creates a login role without SUPERUSER and BYPASSRLS and a database it owns, as production's role
// owns its tables, and returns the DSN that connects as it.
func ownedDatabase(t *testing.T) string {
	t.Helper()
	admin := connect(t, storetest.DSN(t))
	suffix := randomSuffix(t)
	role, database := "mig_role_"+suffix, "mig_db_"+suffix
	runSQL(t, admin, `CREATE ROLE `+role+` LOGIN PASSWORD 'pw'`)
	runSQL(t, admin, `CREATE DATABASE `+database+` OWNER `+role)
	t.Cleanup(func() {
		runSQL(t, admin, `DROP DATABASE IF EXISTS `+database+` WITH (FORCE)`)
		runSQL(t, admin, `DROP OWNED BY `+role)
		runSQL(t, admin, `DROP ROLE `+role)
	})
	u, err := url.Parse(storetest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, "pw")
	u.Path = "/" + database
	return u.String()
}

func resultsOf(t *testing.T, dsn, runID string) []map[string]any {
	t.Helper()
	ctx := context.Background()
	conn := connect(t, dsn)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('app.across', 'on', true)`); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT results FROM runbook_runs WHERE id = $1`, runID).Scan(&raw); err != nil {
		t.Fatalf("read run %s: %v", runID, err)
	}
	var results []map[string]any
	if err := json.Unmarshal(raw, &results); err != nil {
		t.Fatal(err)
	}
	return results
}

func TestProjectAccessMigrationEmptiesApplicationOutput(t *testing.T) {
	ctx := context.Background()
	dsn := ownedDatabase(t)
	st, err := store.OpenThrough(ctx, dsn, "032_engine_metrics.sql")
	if err != nil {
		t.Fatalf("migrations 001 to 032 as an ordinary role: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.CheckRoleSecurity(ctx); err != nil {
		t.Fatalf("the role is not ordinary: %v", err)
	}

	kinds := []string{"run_application_task", "deploy_application", "rollback_application", "restart_unit", "run_cleanup"}
	stamp := "2026-12-14T10:00:00Z"
	results := make([]map[string]any, 0, len(kinds))
	for _, kind := range kinds {
		results = append(results, map[string]any{
			"step":        map[string]any{"kind": kind, "needs_approval": true},
			"ok":          kind != "deploy_application",
			"output":      "printed by " + kind,
			"finished_at": stamp,
		})
	}
	encoded, _ := json.Marshal(results)

	seed := connect(t, dsn)
	for _, name := range []string{"one", "two"} {
		org, err := st.AddOrganization(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := seed.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`SELECT set_config('app.across', 'on', true)`, nil},
			{`INSERT INTO runbooks (id, org_id, name, steps, created_at, updated_at)
				VALUES ($1, $2, 'rb', '[]'::jsonb, now(), now())`, []any{"rb" + name, org.ID}},
			{`INSERT INTO runbook_runs (id, org_id, runbook_id, status, results, created_at, finished_at)
				VALUES ($1, $2, $3, 'failed', $4::jsonb, now(), now())`, []any{"run" + name, org.ID, "rb" + name, string(encoded)}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("seed %s: %v", name, err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}

	across, err := st.ApplyMigration(ctx, "033_project_access.sql")
	if err != nil {
		t.Fatalf("migration 033 as an ordinary role: %v", err)
	}
	if across == "on" {
		t.Errorf("app.across is %q on the migration's connection afterwards", across)
	}

	for _, run := range []string{"runone", "runtwo"} {
		t.Run(run, func(t *testing.T) {
			got := resultsOf(t, dsn, run)
			if len(got) != len(kinds) {
				t.Fatalf("%d results, want %d", len(got), len(kinds))
			}
			for i, kind := range kinds {
				step := got[i]["step"].(map[string]any)
				if step["kind"] != kind || step["needs_approval"] != true {
					t.Errorf("result %d step = %v, want kind %s untouched", i, step, kind)
				}
				wantOK := kind != "deploy_application"
				if got[i]["ok"] != wantOK || got[i]["finished_at"] != stamp {
					t.Errorf("result %d ok/finished_at = %v/%v, want %v/%s", i, got[i]["ok"], got[i]["finished_at"], wantOK, stamp)
				}
				wantOutput := "printed by " + kind
				if emptiedStepKinds[kind] {
					wantOutput = ""
				}
				if got[i]["output"] != wantOutput {
					t.Errorf("result %d (%s) output = %q, want %q", i, kind, got[i]["output"], wantOutput)
				}
			}
		})
	}

	t.Run("a second run of the file changes nothing", func(t *testing.T) {
		before := resultsOf(t, dsn, "runone")
		body, err := store.MigrationBody("033_project_access.sql")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Exec(ctx, body); err != nil {
			t.Fatalf("033 run a second time: %v", err)
		}
		after := resultsOf(t, dsn, "runone")
		b1, _ := json.Marshal(before)
		b2, _ := json.Marshal(after)
		if string(b1) != string(b2) {
			t.Errorf("a second run changed the results:\n%s\n%s", b1, b2)
		}
	})
}

// TestProjectAccessStatementNeedsItsSetting is the control for the test above: the statement with the set_config line
// taken out matches no row as an ordinary role, which is how the test would have caught the line missing.
func TestProjectAccessStatementNeedsItsSetting(t *testing.T) {
	ctx := context.Background()
	dsn := ownedDatabase(t)
	st, err := store.OpenThrough(ctx, dsn, "033_project_access.sql")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.AddOrganization(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	conn := connect(t, dsn)
	results := `[{"step":{"kind":"deploy_application"},"ok":true,"output":"secret","finished_at":"2026-12-14T10:00:00Z"}]`
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT set_config('app.across', 'on', true)`,
		`INSERT INTO runbooks (id, org_id, name, steps, created_at, updated_at) VALUES ('rb', '` + org.ID + `', 'rb', '[]', now(), now())`,
		`INSERT INTO runbook_runs (id, org_id, runbook_id, status, results, created_at)
			VALUES ('run', '` + org.ID + `', 'rb', 'failed', '` + results + `', now())`,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	body, err := store.MigrationBody("033_project_access.sql")
	if err != nil {
		t.Fatal(err)
	}
	var without []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "SELECT set_config(") {
			without = append(without, line)
		}
	}
	if len(without) == strings.Count(body, "\n")+1 {
		t.Fatal("the migration has no set_config line to take out")
	}
	if _, err := conn.Exec(ctx, strings.Join(without, "\n")); err != nil {
		t.Fatal(err)
	}
	if got := resultsOf(t, dsn, "run")[0]["output"]; got != "secret" {
		t.Errorf("without its setting the statement changed a row: output = %q", got)
	}
	if _, err := conn.Exec(ctx, body); err != nil {
		t.Fatal(err)
	}
	if got := resultsOf(t, dsn, "run")[0]["output"]; got != "" {
		t.Errorf("with its setting the output is %q, want empty", got)
	}
}
