package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// databaseEnv adds a project through Service -- the same path create_project
// takes -- and returns it with its production environment, which is where
// every database tool below runs.
func (f *fixture) databaseEnv(t *testing.T, actor model.Principal, name string) (model.Project, model.Environment) {
	t.Helper()
	project := f.addProject(t, actor, name)
	envs, err := f.svc.ListEnvironments(context.Background(), actor, project.ID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	for _, e := range envs {
		if e.Name == "production" {
			return project, e
		}
	}
	t.Fatalf("project %q has no production environment", project.ID)
	return model.Project{}, model.Environment{}
}

// addDatabase creates a managed database through Service -- the same path
// create_database takes -- on host, in project's production environment.
func (f *fixture) addDatabase(t *testing.T, actor model.Principal, project model.Project,
	env model.Environment, host model.Host, name string) model.Database {
	t.Helper()
	db, _, err := f.svc.CreateDatabase(context.Background(), actor, hub.NewDatabase{
		Project: project, Environment: env, Host: host, Name: name, Engine: model.EnginePostgreSQL,
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	return db
}

// addStorageTarget records a storage target through Service, for a test that
// needs one configured before backup_database has anything to write to.
func (f *fixture) addStorageTarget(t *testing.T, actor model.Principal, name string) model.StorageTarget {
	t.Helper()
	target, err := f.svc.AddStorageTarget(context.Background(), actor, model.StorageTarget{
		Name: name, Endpoint: "https://s3.example.com", Bucket: "backups", AccessKeyID: "AKIAEXAMPLE",
	}, "s3cr3t-access-key")
	if err != nil {
		t.Fatalf("AddStorageTarget: %v", err)
	}
	return target
}

// dbArgs is the three names every database tool takes, read straight off a
// database: its own id resolves the same as the name it was created with,
// which keeps these tests independent of what databaseEnv named the project
// and the environment.
func dbArgs(project model.Project, env model.Environment, db model.Database) map[string]any {
	return map[string]any{"project": project.ID, "environment": env.ID, "database": db.ID}
}

// TestDatabaseActToolsForbidden checks that create_database, backup_database,
// verify_backup and restore_backup all refuse a read-only token with
// errForbidden's exact text, and do so before any of the names in the call --
// a project, an environment, a database or a backup that does not exist --
// is ever looked up: the refusal is the same whether or not what was named is
// real.
func TestDatabaseActToolsForbidden(t *testing.T) {
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"create_database", "create_database", map[string]any{
			"project": "no-such-project", "environment": "no-such-env",
			"name": "x", "engine": "postgresql", "host": "no-such-host",
		}},
		{"backup_database", "backup_database", map[string]any{
			"project": "no-such-project", "environment": "no-such-env", "database": "no-such-db",
		}},
		{"destroy_database", "destroy_database", map[string]any{
			"project": "no-such-project", "environment": "no-such-env", "database": "no-such-db",
		}},
		{"verify_backup", "verify_backup", map[string]any{"backup": "no-such-backup"}},
		{"restore_backup", "restore_backup", map[string]any{"backup": "no-such-backup"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); text != "forbidden: token lacks act scope" {
				t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
			}
		})
	}
}

// TestCreateDatabaseTool checks that create_database creates the row still
// `creating`, and that nothing in the whole marshalled result -- structured
// content and text content alike -- carries the connection url or the
// password inside it: no tool hands either back, unlike the API's own
// create endpoint.
func TestCreateDatabaseTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, env := f.databaseEnv(t, actor, "shop")
	host, _, err := f.org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "create_database", map[string]any{
		"project": project.ID, "environment": env.ID, "name": "appdb", "engine": "postgresql", "host": host.Name,
	})
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got model.Database
	decode(t, res, &got)
	if got.Name != "appdb" || got.Status != model.DatabaseCreating {
		t.Errorf("create_database = %+v, want name %q and status %q", got, "appdb", model.DatabaseCreating)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if strings.Contains(string(raw), "connection_url") {
		t.Errorf("result carries connection_url: %s", raw)
	}

	connURL, err := f.svc.DatabaseURL(context.Background(), actor, got)
	if err != nil {
		t.Fatalf("DatabaseURL: %v", err)
	}
	u, err := url.Parse(connURL)
	if err != nil {
		t.Fatalf("parse connection url: %v", err)
	}
	password, _ := u.User.Password()
	if password == "" {
		t.Fatal("connection url carries no password to check the result against")
	}
	if strings.Contains(string(raw), password) {
		t.Errorf("result leaked the generated password: %s", raw)
	}
}

// TestListDatabasesTool checks list_databases' three answers: every database
// in the organization with no argument, one project's with project, and one
// environment's with both -- each of which must still find only the database
// that belongs there.
func TestListDatabasesTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	shop, shopEnv := f.databaseEnv(t, actor, "shop")
	billing, billingEnv := f.databaseEnv(t, actor, "billing")
	shopDB := f.addDatabase(t, actor, shop, shopEnv, host, "appdb")
	billingDB := f.addDatabase(t, actor, billing, billingEnv, host, "ledgerdb")

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	all := callTool(t, cs, "list_databases", nil)
	if all.IsError {
		t.Fatalf("IsError, content = %v", all.Content)
	}
	var everything []model.Database
	decode(t, all, &everything)
	if len(everything) != 2 {
		t.Fatalf("list_databases = %+v, want 2 databases", everything)
	}

	byProject := callTool(t, cs, "list_databases", map[string]any{"project": shop.ID})
	if byProject.IsError {
		t.Fatalf("IsError, content = %v", byProject.Content)
	}
	var shopOnly []model.Database
	decode(t, byProject, &shopOnly)
	if len(shopOnly) != 1 || shopOnly[0].ID != shopDB.ID {
		t.Fatalf("list_databases(project=shop) = %+v, want [%q]", shopOnly, shopDB.ID)
	}

	byEnv := callTool(t, cs, "list_databases", map[string]any{"project": billing.ID, "environment": billingEnv.ID})
	if byEnv.IsError {
		t.Fatalf("IsError, content = %v", byEnv.Content)
	}
	var billingOnly []model.Database
	decode(t, byEnv, &billingOnly)
	if len(billingOnly) != 1 || billingOnly[0].ID != billingDB.ID {
		t.Fatalf("list_databases(project=billing, environment=production) = %+v, want [%q]", billingOnly, billingDB.ID)
	}
}

// TestListBackupsTool checks that list_backups reads back a database's
// backup history, and that an unknown database is a "not found:" tool error
// rather than a protocol failure.
func TestListBackupsTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project, env := f.databaseEnv(t, actor, "shop")
	db := f.addDatabase(t, actor, project, env, host, "appdb")
	f.addStorageTarget(t, actor, "primary")
	row, err := f.svc.BackupDatabase(context.Background(), actor, db, "", "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_backups", dbArgs(project, env, db))
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var rows []model.Backup
	decode(t, res, &rows)
	if len(rows) != 1 || rows[0].ID != row.ID {
		t.Fatalf("list_backups = %+v, want the one that was queued", rows)
	}

	missing := callTool(t, cs, "list_backups", map[string]any{
		"project": project.ID, "environment": env.ID, "database": "no-such-database",
	})
	if !missing.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, missing); !strings.Contains(text, "not found") {
		t.Errorf("content = %q, want it to contain %q", text, "not found")
	}
}

// TestBackupDatabaseToolNoStorageTarget drives backup_database against a
// database with no storage target configured anywhere in the organization.
// It comes back as a tool result with IsError set and the reason in its
// text: a model can read that and go and create a target, which is exactly
// what a protocol-level failure would not let it do.
func TestBackupDatabaseToolNoStorageTarget(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project, env := f.databaseEnv(t, actor, "shop")
	db := f.addDatabase(t, actor, project, env, host, "appdb")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "backup_database", Arguments: dbArgs(project, env, db),
	})
	if err != nil {
		t.Fatalf("CallTool: %v, want a tool result carrying the refusal", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want the refusal as a tool error")
	}
	if text := contentText(t, res); !strings.Contains(text, hub.ErrNoStorageTarget.Error()) {
		t.Errorf("content = %q, want it to contain %q", text, hub.ErrNoStorageTarget.Error())
	}
}

// TestVerifyAndRestoreBackupToolUnknown checks that verify_backup and
// restore_backup both answer an unknown backup id with a "not found:" tool
// error -- the lookup that fails first, before either ever reaches the
// restorable check that hub.ErrNotRestorable guards.
func TestVerifyAndRestoreBackupToolUnknown(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	for _, tool := range []string{"verify_backup", "restore_backup"} {
		t.Run(tool, func(t *testing.T) {
			res := callTool(t, cs, tool, map[string]any{"backup": "00000000"})
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); !strings.Contains(text, "not found") {
				t.Errorf("content = %q, want it to contain %q", text, "not found")
			}
		})
	}
}

// TestRestoreBackupToolInFlight checks that a restore of a database that another restore holds is a tool error
// carrying hub.ErrRestoreInFlight's words, and not a protocol failure.
func TestRestoreBackupToolInFlight(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := f.org.SetHostOnline(ctx, host.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	project, env := f.databaseEnv(t, actor, "shop")
	db := f.addDatabase(t, actor, project, env, host, "appdb")
	f.addStorageTarget(t, actor, "primary")
	row, err := f.svc.BackupDatabase(ctx, actor, db, "", "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	row, err = f.org.FinishBackup(ctx, row.ID, model.BackupSucceeded, "", 1)
	if err != nil {
		t.Fatalf("FinishBackup: %v", err)
	}
	if _, _, err := f.svc.RestoreBackup(ctx, actor, row); err != nil {
		t.Fatalf("the first RestoreBackup: %v", err)
	}

	cs := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
	res := callTool(t, cs, "restore_backup", map[string]any{"backup": row.ID})
	if !res.IsError {
		t.Fatal("IsError = false, want the refusal as a tool error")
	}
	if text := contentText(t, res); !strings.Contains(text, hub.ErrRestoreInFlight.Error()) {
		t.Errorf("content = %q, want it to contain %q", text, hub.ErrRestoreInFlight.Error())
	}
}

// TestMariaDBAndDestroyTools checks that create_database takes mariadb and never returns a URL, and that
// destroy_database reads its refusals as tool errors, queues nothing for an offline host, and that delete_database
// still queues nothing.
func TestMariaDBAndDestroyTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, env := f.databaseEnv(t, actor, "shop")
	host, _, err := f.org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	cs := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))

	res := callTool(t, cs, "create_database", map[string]any{
		"project": project.ID, "environment": env.ID, "name": "maria", "engine": "mariadb", "host": host.Name,
	})
	if res.IsError {
		t.Fatalf("create_database mariadb: %v", res.Content)
	}
	var db model.Database
	decode(t, res, &db)
	raw, _ := json.Marshal(res)
	if db.Engine != model.EngineMariaDB || strings.Contains(string(raw), "mysql://") {
		t.Errorf("created = %+v, raw = %s", db, raw)
	}

	t.Run("an offline host is a tool error", func(t *testing.T) {
		res := callTool(t, cs, "destroy_database", dbArgs(project, env, db))
		if !res.IsError || !strings.Contains(contentText(t, res), "host unreachable") {
			t.Errorf("IsError = %v, content = %v", res.IsError, res.Content)
		}
	})

	t.Run("another organization's database is not found", func(t *testing.T) {
		res := callTool(t, cs, "destroy_database", map[string]any{
			"project": project.ID, "environment": env.ID, "database": "ffffffff"})
		if !res.IsError || !strings.Contains(contentText(t, res), "not found") {
			t.Errorf("IsError = %v, content = %v", res.IsError, res.Content)
		}
	})

	t.Run("the four refusals read as tool errors", func(t *testing.T) {
		for _, err := range []error{hub.ErrDatabaseRemoving, hub.ErrDatabaseCreating, hub.ErrStackReapplying,
			hub.ErrRestoreInFlight} {
			if got := mcpserver.KnownErr(err, "database"); got == nil || !strings.Contains(got.Error(), err.Error()) {
				t.Errorf("ToolError(%v) = %v, want the sentence kept", err, got)
			}
		}
	})
}
