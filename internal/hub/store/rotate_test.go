package store_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// sealedHub is one organization holding a value in every sealed column of the rotation inventory that hangs off
// an organization: the rows of an earlier release, under [storetest.EarlierSecretsKey].
type sealedHub struct {
	dsn     string
	orgID   string
	appHook string
	// held is the number of sealed values by table.
	held map[string]int
}

// seedSealedHub stores the rows of an earlier release in a database of its own.
func seedSealedHub(t *testing.T) sealedHub {
	t.Helper()
	ctx := context.Background()
	h := sealedHub{dsn: storetest.DSN(t), held: map[string]int{}}
	st := openWithKey(t, h.dsn, storetest.EarlierSecretsKey)
	rec, err := st.AddOrganization(ctx, "sealed")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	h.orgID = rec.ID
	host, relay := addHost(t, st.Org(rec.ID), "db-1"), addHost(t, st.Org(rec.ID), "relay-1")
	h.appHook = storetest.EarlierReleaseAt(t, h.dsn, rec.ID, host, relay).One.Application
	for _, c := range orgColumns() {
		if h.held[c.table] = len(c.values(t, st, rec.ID)); h.held[c.table] == 0 {
			t.Fatalf("the rows of an earlier release hold no sealed value in %s", c.table)
		}
	}
	return h
}

// orgColumn is one sealed column of the inventory that hangs off an organization.
type orgColumn struct{ table, column string }

func orgColumns() []orgColumn {
	var out []orgColumn
	for _, name := range store.SealedColumns() {
		if table, column, _ := strings.Cut(name, "."); table != "users" {
			out = append(out, orgColumn{table, column})
		}
	}
	return out
}

// values is the column's ciphertexts, by the id of their row.
func (c orgColumn) values(t *testing.T, st *store.Store, orgID string) [][]byte {
	t.Helper()
	ctx := context.Background()
	of := fmt.Sprintf(` FROM %s WHERE org_id = $1 AND %s IS NOT NULL`, c.table, c.column)
	out := make([][]byte, count(t, st, `SELECT count(*)`+of, orgID))
	for i := range out {
		sealed, err := st.Bytes(ctx, `SELECT `+c.column+of+` ORDER BY id OFFSET $2 LIMIT 1`, orgID, i)
		if err != nil {
			t.Fatalf("read %s: %v", c.table, err)
		}
		out[i] = sealed
	}
	return out
}

// opened opens every value of every organization column with st's keys: the plaintexts by table, and the first error
// of each table that has one.
func (h sealedHub) opened(t *testing.T, st *store.Store) (values map[string][]string, failed map[string]error) {
	t.Helper()
	values, failed = map[string][]string{}, map[string]error{}
	for _, c := range orgColumns() {
		for _, sealed := range c.values(t, st, h.orgID) {
			value, err := st.OpenSealed(h.orgID, sealed)
			if err != nil && failed[c.table] == nil {
				failed[c.table] = err
			}
			values[c.table] = append(values[c.table], value)
		}
	}
	return values, failed
}

func ownCount(t *testing.T, r store.Rotation, orgID string) store.RotationCount {
	t.Helper()
	for _, c := range r.Organizations {
		if c.OrgID == orgID {
			return c
		}
	}
	t.Fatalf("the rotation has no count for organization %s", orgID)
	return store.RotationCount{}
}

// TestRotationCoversEverySealedColumn is the defect behind issue 199: a rotation re-encrypted five of the nine
// organization columns and left the rest under a key nothing holds afterwards.
func TestRotationCoversEverySealedColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := storetest.EarlierSecretsKey, randomKey(t)
	h := seedSealedHub(t)
	st := openWithKey(t, h.dsn, first)
	before, _ := h.opened(t, st)

	rotation, err := st.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	c := ownCount(t, rotation, h.orgID)
	counts := []struct {
		table string
		got   int
	}{
		{"variables", c.Variables}, {"cloud_credentials", c.CloudCredentials}, {"git_sources", c.GitSources},
		{"registries", c.Registries}, {"tunnel_credentials", c.TunnelCredentials}, {"databases", c.Databases},
		{"storage_targets", c.StorageTargets}, {"engine_targets", c.EngineTargets}, {"applications", c.HookSecrets},
	}
	if len(counts) != len(h.held) {
		t.Fatalf("the inventory has %d organization columns, want %d", len(h.held), len(counts))
	}
	for _, tt := range counts {
		t.Run("counts "+tt.table, func(t *testing.T) {
			if tt.got != h.held[tt.table] {
				t.Errorf("re-encrypted %d values of %s, want %d", tt.got, tt.table, h.held[tt.table])
			}
		})
	}

	after, unreadable := h.opened(t, openWithKey(t, h.dsn, second))
	_, stale := h.opened(t, openWithKey(t, h.dsn, first))
	for _, tt := range counts {
		t.Run("new key opens "+tt.table, func(t *testing.T) {
			if err := unreadable[tt.table]; err != nil {
				t.Errorf("read under the new key: %v", err)
			}
			if !slices.Equal(after[tt.table], before[tt.table]) {
				t.Error("a value changed")
			}
		})
		t.Run("old key does not open "+tt.table, func(t *testing.T) {
			if err := stale[tt.table]; !errors.Is(err, store.ErrDecrypt) {
				t.Errorf("read under the old key = %v, want ErrDecrypt", err)
			}
		})
	}

	t.Run("a second run changes nothing", func(t *testing.T) {
		rows := storetest.RowsAt(t, h.dsn)
		again, err := openWithKey(t, h.dsn, first).RotateSecretsKey(ctx, second)
		if err != nil {
			t.Fatalf("second RotateSecretsKey: %v", err)
		}
		if got, want := ownCount(t, again, h.orgID), (store.RotationCount{
			OrgID: h.orgID, SkippedVariables: h.held["variables"], SkippedCloudCredentials: h.held["cloud_credentials"],
			SkippedGitSources: h.held["git_sources"], SkippedRegistries: h.held["registries"],
			SkippedTunnelCredentials: h.held["tunnel_credentials"], SkippedDatabases: h.held["databases"],
			SkippedStorageTargets: h.held["storage_targets"], SkippedEngineTargets: h.held["engine_targets"],
			SkippedHookSecrets: h.held["applications"],
		}); got != want {
			t.Errorf("second run = %+v, want every value skipped and none re-encrypted", got)
		}
		if !maps.Equal(storetest.RowsAt(t, h.dsn), rows) {
			t.Error("the second run wrote a row")
		}
	})
}

// TestRotationDoesNotPutAnOlderValueBack is the lost update of issue 199: a value the hub writes between the
// rotation's read of a table and its update must be kept.
func TestRotationDoesNotPutAnOlderValueBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := storetest.EarlierSecretsKey, randomKey(t)
	h := seedSealedHub(t)
	runner := openWithKey(t, h.dsn, first)
	writer := openWithKey(t, h.dsn, first)

	var fired int
	runner.OnRotationRead(func(orgID, table string) {
		if orgID != h.orgID || table != "variables" {
			return
		}
		fired++
		setVariable(t, writer, h.orgID, "REGION", "written-meanwhile")
	})
	rotation, err := runner.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	if fired == 0 {
		t.Fatal("the hook never ran")
	}
	c := ownCount(t, rotation, h.orgID)
	if c.Variables != h.held["variables"]-1 || c.SkippedVariables != 1 {
		t.Errorf("variables re-encrypted %d, skipped %d, want %d and 1", c.Variables, c.SkippedVariables,
			h.held["variables"]-1)
	}

	value := func(key string) (string, error) {
		sealed, err := runner.Bytes(ctx, `SELECT value_ciphertext FROM variables WHERE org_id = $1 AND name = 'REGION'`,
			h.orgID)
		if err != nil {
			return "", err
		}
		return openWithKey(t, h.dsn, key).OpenSealed(h.orgID, sealed)
	}
	if got, err := value(first); err != nil || got != "written-meanwhile" {
		t.Fatalf("after the run the variable holds %q, %v; want the value written meanwhile", got, err)
	}

	runner.OnRotationRead(nil)
	again, err := openWithKey(t, h.dsn, first).RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("second RotateSecretsKey: %v", err)
	}
	if n := ownCount(t, again, h.orgID).Variables; n != 1 {
		t.Errorf("the second run moved %d variables, want 1", n)
	}
	if got, err := value(second); err != nil || got != "written-meanwhile" {
		t.Errorf("after the second run the variable holds %q, %v", got, err)
	}
}
