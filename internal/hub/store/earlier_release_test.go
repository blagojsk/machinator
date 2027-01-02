package store_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// earlierStore is a store with an organization that holds the rows of an earlier release, on two hosts of its own.
func earlierStore(t *testing.T) (*store.Store, string, *store.OrgStore, storetest.Earlier) {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	relay, _, err := org.AddHost(ctx, "relay-1")
	if err != nil {
		t.Fatal(err)
	}
	return st, orgID, org, storetest.EarlierRelease(t, st, orgID, host.ID, relay.ID)
}

// actTables is every table of the features that act.
var actTables = []string{"projects", "environments", "applications", "tags", "variables", "git_sources", "registries",
	"deployments", "domains", "application_tasks", "preview_settings", "previews", "databases", "backup_schedules",
	"backups", "storage_targets", "tunnel_credentials", "cloud_credentials", "cloud_servers", "runbooks",
	"runbook_runs", "cleanup_schedules", "engine_targets", "postgresql_samples", "postgresql_samples_5m",
	"postgresql_samples_1h", "nginx_samples", "nginx_samples_5m", "nginx_samples_1h", "alerts", "alert_rules",
	"alert_rule_state"}

func TestEarlierReleaseFillsEveryTable(t *testing.T) {
	t.Parallel()
	st, orgID, _, _ := earlierStore(t)
	rowsOf := func(table string) int {
		return count(t, st, `SELECT count(*) FROM `+table+` WHERE org_id = $1`, orgID)
	}
	for _, table := range actTables {
		if rowsOf(table) == 0 {
			t.Errorf("%s has no row", table)
		}
	}
	t.Run("and every table that hangs off one of them", func(t *testing.T) {
		stays := map[string]string{
			"tokens":          "restricted by a method that stays",
			"project_members": "granted by a method that stays",
			"checks":          "bound by a method that stays",
		}
		var referencing string
		if err := st.QueryText(context.Background(), `SELECT coalesce(string_agg(DISTINCT conrelid::regclass::text, ' '), '')
			FROM pg_constraint WHERE contype = 'f' AND confrelid = ANY (ARRAY['`+strings.Join(actTables, "','")+
			`']::regclass[])`, &referencing); err != nil {
			t.Fatal(err)
		}
		tables := strings.Fields(referencing)
		if len(tables) < 10 {
			t.Fatalf("only %v reference a table of the list", tables)
		}
		for _, table := range tables {
			if stays[table] == "" && rowsOf(table) == 0 {
				t.Errorf("%s has no row", table)
			}
		}
	})
	t.Run("in the states that matter", func(t *testing.T) {
		for _, tc := range []struct{ table, status string }{
			{"deployments", "queued"}, {"deployments", "running"}, {"deployments", "succeeded"}, {"deployments", "failed"},
			{"runbook_runs", "pending_approval"}, {"runbook_runs", "running"}, {"runbook_runs", "succeeded"},
			{"cloud_servers", "creating"}, {"cloud_servers", "running"}, {"cloud_servers", "deleting"},
			{"previews", "active"}, {"previews", "removing"}, {"previews", "dismissed"}, {"backups", "running"},
		} {
			if count(t, st, `SELECT count(*) FROM `+tc.table+` WHERE status = $1`, tc.status) == 0 {
				t.Errorf("%s has no row that is %s", tc.table, tc.status)
			}
		}
		for _, scope := range []string{"organization", "project", "environment", "application"} {
			if count(t, st, `SELECT count(*) FROM variables WHERE scope = $1`, scope) == 0 {
				t.Errorf("no variable of scope %s", scope)
			}
		}
	})
}

func TestEarlierReleaseSealsUnderItsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, orgID, _, _ := earlierStore(t)
	want := map[string][]string{
		"variables.value_ciphertext":           {"EUR", "debug", "eu", "example api token"},
		"cloud_credentials.token_ciphertext":   {"example cloud token"},
		"git_sources.config_ciphertext":        {`{"private_key":"example deploy key"}`},
		"registries.secret_ciphertext":         {"example registry password"},
		"tunnel_credentials.config_ciphertext": {`{"private_key":"example relay key"}`},
		"databases.credentials_ciphertext":     {"example ledger database password", "example shop database password"},
		"storage_targets.secret_ciphertext":    {"example storage secret"},
		"engine_targets.url_ciphertext":        {"http://127.0.0.1/nginx_status", "postgres://monitor@127.0.0.1/app"},
		"applications.hook_secret":             {"example hook secret"},
		"users.totp_secret_ciphertext":         nil,
	}
	opens := func(t *testing.T) {
		t.Helper()
		for _, name := range store.SealedColumns() {
			values, listed := want[name]
			if !listed {
				t.Errorf("%s is a sealed column the rows of an earlier release do not fill", name)
			}
			table, column, _ := strings.Cut(name, ".")
			n := count(t, st, fmt.Sprintf(`SELECT count(%s) FROM %s`, column, table))
			if n < len(values) {
				t.Errorf("%s holds %d values, want at least %d", name, n, len(values))
			}
			var opened []string
			for i := range n {
				sealed, err := st.Bytes(ctx, fmt.Sprintf(`SELECT %[1]s FROM %[2]s WHERE %[1]s IS NOT NULL ORDER BY id OFFSET $1
					LIMIT 1`, column, table), i)
				if err != nil {
					t.Fatal(err)
				}
				value, err := st.OpenSealed(orgID, sealed)
				if err != nil {
					t.Errorf("%s, value %d: %v", name, i, err)
				}
				opened = append(opened, value)
			}
			for _, v := range values {
				if !slices.Contains(opened, v) {
					t.Errorf("%s does not hold %q", name, v)
				}
			}
		}
	}
	opens(t)

	before, err := st.Across().CountSealedAcrossOrganizations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := base64.StdEncoding.EncodeToString([]byte("another key of thirty-two bytes."))
	rotation, err := st.RotateSecretsKey(ctx, next)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	var got store.RotationCount
	for _, c := range rotation.Organizations {
		if c.OrgID == orgID {
			got = c
		}
	}
	held := make(map[string]int, len(before))
	for _, c := range before {
		held[c.Kind] = c.Count
	}
	if all := (store.RotationCount{OrgID: orgID, Variables: held["variables"], CloudCredentials: held["cloud credentials"],
		GitSources: held["git sources"], Registries: held["registries"], TunnelCredentials: held["tunnel credentials"],
		Databases: held["managed databases"], StorageTargets: held["storage targets"],
		EngineTargets: held["engine target URLs"], HookSecrets: held["deploy hook secrets"]}); got != all {
		t.Errorf("rotated %+v, want %+v", got, all)
	}
	opens(t)
}
