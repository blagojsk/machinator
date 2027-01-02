package store_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// retiring is a hub that an earlier release left with secrets in two organizations. st connects as a role that
// row-level security binds, as a hub's does; admin is a superuser's way into the same database.
type retiring struct {
	st         *store.Store
	dsn, admin string
	conn       *pgx.Conn // as the superuser; every count goes through it, since the tests share the server's sessions
	first, two string    // organization ids
	values     int       // sealed values of the first; the second has one
}

func seedRetiring(t *testing.T) retiring {
	t.Helper()
	ctx := context.Background()
	h := retiring{dsn: ownedDatabase(t)}
	u, err := url.Parse(storetest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	owned, err := url.Parse(h.dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = owned.Path
	h.admin = u.String()
	h.conn = connect(t, h.admin)

	h.st = openWithKey(t, h.dsn, storetest.EarlierSecretsKey)
	for name, id := range map[string]*string{"first": &h.first, "second": &h.two} {
		org, err := h.st.AddOrganization(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		*id = org.ID
	}
	host, relay := addHost(t, h.st.Org(h.first), "db-1"), addHost(t, h.st.Org(h.first), "relay-1")
	storetest.EarlierReleaseAt(t, h.admin, h.first, host, relay)
	runSQL(t, h.conn, `INSERT INTO registries SELECT (r).* FROM (SELECT jsonb_populate_record(r,
		jsonb_build_object('id', 'second', 'org_id', '`+h.two+`')) AS r FROM registries r LIMIT 1) AS copied`)
	for _, c := range orgColumns() {
		h.values += h.count(t, `SELECT COUNT(*) FROM `+c.table+` WHERE octet_length(`+c.column+`) > 0`)
	}
	h.values--
	return h
}

func (h retiring) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := h.conn.QueryRow(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// tableRows is the number of rows of every table a retirement leaves alone.
func (h retiring) tableRows(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, c := range orgColumns() {
		out[c.table] = h.count(t, `SELECT COUNT(*) FROM `+c.table)
	}
	out["users"] = h.count(t, `SELECT COUNT(*) FROM users`)
	return out
}

func addPerson(t *testing.T, st *store.Store, email string) string {
	t.Helper()
	u, _, err := st.CreateUser(context.Background(), store.NewUser{Email: email})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u.ID
}

func keyEvents(t *testing.T, st *store.Store, orgID string) []model.Event {
	t.Helper()
	events, err := st.Org(orgID).Events(context.Background(), store.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(events, func(e model.Event) bool { return e.Subject != "secrets key" })
}

func TestRetireSecretsKeyEmptiesEveryValueAndKeepsEveryRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, wrapped := range []bool{false, true} {
		name := map[bool]string{false: "direct mode", true: "wrapped mode"}[wrapped]
		t.Run(name, func(t *testing.T) {
			h := seedRetiring(t)
			dataKeys := 0
			if wrapped {
				if _, err := h.st.AdoptKeyFile(ctx, rawKey(t), storetest.EarlierSecretsKey); err != nil {
					t.Fatal(err)
				}
				dataKeys = 2
			}
			user := addPerson(t, h.st, "ann@example.com")
			if err := h.st.StartTOTPEnrolment(ctx, user, "JBSWY3DPEHPK3PXP", h.st.Clock()); err != nil {
				t.Fatal(err)
			}
			runSQL(t, h.conn, `INSERT INTO recovery_codes (user_id, code_hash) VALUES ('`+user+`', 'x')`)
			rows, before := h.tableRows(t), storetest.RowsAt(t, h.admin)

			use, err := h.st.KeyUse(ctx)
			if err != nil {
				t.Fatalf("KeyUse: %v", err)
			}
			total := 0
			for _, c := range use.Values {
				if c.Count == 0 {
					t.Errorf("KeyUse counts no %s", c.Kind)
				}
				total += c.Count
			}
			if total != h.values+1 || use.Unconfirmed != 1 || use.RecoveryCodes != 1 || use.DataKeys != dataKeys {
				t.Errorf("KeyUse = %+v, want %d values, 1 unconfirmed, 1 code and %d data keys", use, h.values+1, dataKeys)
			}
			if after := storetest.RowsAt(t, h.admin); !maps.Equal(before, after) {
				t.Error("KeyUse changed a row")
			}

			if _, err := h.st.RetireSecretsKey(ctx, "someone"); err != nil {
				t.Fatalf("RetireSecretsKey: %v", err)
			}
			for _, c := range orgColumns() {
				if n := h.count(t, `SELECT COUNT(*) FROM `+c.table+` WHERE octet_length(`+c.column+`) > 0`); n != 0 {
					t.Errorf("%s still holds %d values", c.table, n)
				}
			}
			for table, n := range h.tableRows(t) {
				if n != rows[table] {
					t.Errorf("%s has %d rows, had %d", table, n, rows[table])
				}
			}
			if n := h.count(t, `SELECT (SELECT COUNT(*) FROM secrets_keys) + (SELECT COUNT(*) FROM recovery_codes) +
				(SELECT COUNT(*) FROM users WHERE totp_secret_ciphertext IS NOT NULL)`); n != 0 {
				t.Errorf("%d data keys, recovery codes and unconfirmed second factors are left", n)
			}
			for orgID, values := range map[string]int{h.first: h.values, h.two: 1} {
				want := fmt.Sprintf("secrets key retired; discarded %d values, removed %d data keys", values, dataKeys)
				if got := keyEvents(t, h.st, orgID); len(got) != 1 || got[0].Message != want || got[0].Actor != "someone" ||
					got[0].Kind != model.EventAction {
					t.Errorf("events of %s = %+v, want one action of someone: %s", orgID, got, want)
				}
			}

			again := storetest.RowsAt(t, h.admin)
			if use, err := h.st.RetireSecretsKey(ctx, "someone"); err != nil || !use.Empty() {
				t.Errorf("a second run = %+v, %v; want nothing found", use, err)
			}
			if !maps.Equal(again, storetest.RowsAt(t, h.admin)) {
				t.Error("a second run changed a row")
			}
		})
	}
}

func TestRetireSecretsKeyOfAHubThatHoldsDataKeysAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	org, err := st.AddOrganization(ctx, "plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptKeyFile(ctx, rawKey(t), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RetireSecretsKey(ctx, "someone"); err != nil {
		t.Fatalf("RetireSecretsKey: %v", err)
	}
	if wrapped, err := st.Wrapped(ctx); err != nil || wrapped {
		t.Errorf("Wrapped = %v, %v after the retirement", wrapped, err)
	}
	if got := keyEvents(t, st, org.ID); len(got) != 1 {
		t.Errorf("events = %+v, want one", got)
	}
}

func TestRetireSecretsKeyRefusesAndChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, h retiring)
		want    string
	}{
		{"a second factor is on", func(t *testing.T, h retiring) {
			user := addPerson(t, h.st, "ann@example.com")
			if err := h.st.StartTOTPEnrolment(ctx, user, "JBSWY3DPEHPK3PXP", h.st.Clock()); err != nil {
				t.Fatal(err)
			}
			if err := h.st.ConfirmTOTP(ctx, user, 7, []string{"aaaaaaaaaaaaaaaa"}, ""); err != nil {
				t.Fatal(err)
			}
		}, `run "machinator user reset-two-factor" for: ann@example.com`},
		{"a rotation holds the lock", func(t *testing.T, h retiring) {
			release, err := openStore(t, h.dsn).HoldRotationLock(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, store.ErrRotationRunning.Error()},
		{"a value stays", func(t *testing.T, h retiring) {
			runSQL(t, h.conn, `CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS
				'BEGIN RETURN OLD; END'`)
			runSQL(t, h.conn, `CREATE TRIGGER keep BEFORE UPDATE ON databases FOR EACH ROW
				EXECUTE FUNCTION keep()`)
		}, "are still there"},
		{"a row is not reached", func(t *testing.T, h retiring) {
			runSQL(t, h.conn, `CREATE FUNCTION skip() RETURNS trigger LANGUAGE plpgsql AS
				'BEGIN RETURN NULL; END'`)
			runSQL(t, h.conn, `CREATE TRIGGER skip BEFORE UPDATE ON databases FOR EACH ROW
				EXECUTE FUNCTION skip()`)
		}, "and changed 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := seedRetiring(t)
			if _, err := h.st.AdoptKeyFile(ctx, rawKey(t), storetest.EarlierSecretsKey); err != nil {
				t.Fatal(err)
			}
			tc.prepare(t, h)
			before := storetest.RowsAt(t, h.admin)
			_, err := h.st.RetireSecretsKey(ctx, "someone")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("RetireSecretsKey = %v, want %q", err, tc.want)
			}
			if !maps.Equal(before, storetest.RowsAt(t, h.admin)) {
				t.Error("a refused retirement changed a row")
			}
		})
	}
}

// TestAnEmptiedValueIsNoSealedValue takes a key again after one was retired: every reader of the inventory passes over
// what was emptied.
func TestAnEmptiedValueIsNoSealedValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := seedRetiring(t)
	if _, err := h.st.RetireSecretsKey(ctx, "someone"); err != nil {
		t.Fatal(err)
	}
	counts, err := h.st.Across().CountSealedAcrossOrganizations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Count != 0 {
			t.Errorf("%d %s are counted as sealed", c.Count, c.Kind)
		}
	}
	direct := openWithKey(t, h.dsn, encode(rawKey(t)))
	if _, err := direct.RotateSecretsKey(ctx, encode(rawKey(t))); err != nil {
		t.Errorf("RotateSecretsKey: %v", err)
	}
	fileKey := rawKey(t)
	if wrote, err := h.st.AdoptKeyFile(ctx, fileKey, ""); err != nil || !wrote {
		t.Fatalf("AdoptKeyFile = %v, %v", wrote, err)
	}
	if err := h.st.UseKeyFiles(ctx, fileKey); err != nil {
		t.Fatal(err)
	}
	user := addPerson(t, h.st, "ann@example.com")
	if err := h.st.StartTOTPEnrolment(ctx, user, "JBSWY3DPEHPK3PXP", h.st.Clock()); err != nil {
		t.Errorf("StartTOTPEnrolment under the new key: %v", err)
	}
	if err := h.st.ConfirmTOTP(ctx, user, 7, []string{"aaaaaaaaaaaaaaaa"}, ""); err != nil {
		t.Errorf("ConfirmTOTP under the new key: %v", err)
	}
}

// runningWrapped is a store that read its data keys before anything was retired, as a running hub's has.
func (h retiring) runningWrapped(t *testing.T) *store.Store {
	t.Helper()
	ctx, fileKey := context.Background(), rawKey(t)
	if _, err := h.st.AdoptKeyFile(ctx, fileKey, storetest.EarlierSecretsKey); err != nil {
		t.Fatal(err)
	}
	running := openStore(t, h.dsn)
	if err := running.UseKeyFiles(ctx, fileKey); err != nil {
		t.Fatal(err)
	}
	return running
}

func TestARunningHubSealsNoSecondFactorOnceTheKeyIsGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const secret = "JBSWY3DPEHPK3PXP"

	t.Run("none is begun", func(t *testing.T) {
		h := seedRetiring(t)
		running, user := h.runningWrapped(t), addPerson(t, h.st, "ann@example.com")
		if _, err := h.st.RetireSecretsKey(ctx, "someone"); err != nil {
			t.Fatal(err)
		}
		if err := running.StartTOTPEnrolment(ctx, user, secret, running.Clock()); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("StartTOTPEnrolment = %v, want ErrNoSecretsKey", err)
		}
		if n := h.count(t, `SELECT COUNT(*) FROM users WHERE totp_secret_ciphertext IS NOT NULL`); n != 0 {
			t.Error("a secret is stored under a key that is gone")
		}
	})

	t.Run("none is confirmed", func(t *testing.T) {
		h := seedRetiring(t)
		running, user := h.runningWrapped(t), addPerson(t, h.st, "ann@example.com")
		if err := running.StartTOTPEnrolment(ctx, user, secret, running.Clock()); err != nil {
			t.Fatal(err)
		}
		runSQL(t, h.conn, `DELETE FROM secrets_keys`)
		codes := []string{"aaaaaaaaaaaaaaaa"}
		if err := running.ConfirmTOTP(ctx, user, 7, codes, ""); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("ConfirmTOTP = %v, want ErrNoSecretsKey", err)
		}
		if n := h.count(t, `SELECT COUNT(*) FROM users WHERE totp_enabled`); n != 0 {
			t.Error("a second factor is on under a key that is gone")
		}
	})

	for _, created := range []string{"before", "during"} {
		t.Run("one begun during the retirement, by a user created "+created+" it, waits and is refused", func(t *testing.T) {
			testBegunDuringRetirement(t, secret, created == "before")
		})
	}
}

func testBegunDuringRetirement(t *testing.T, secret string, before bool) {
	ctx := context.Background()
	h := seedRetiring(t)
	running := h.runningWrapped(t)
	var user string
	if before {
		user = addPerson(t, h.st, "ann@example.com")
	}
	// The retirement stops at its first event, past its counts, until gate lets go.
	gate := connect(t, h.admin)
	runSQL(t, gate, `CREATE FUNCTION wait() RETURNS trigger LANGUAGE plpgsql AS
			'BEGIN PERFORM pg_advisory_xact_lock(1); RETURN NEW; END'`)
	runSQL(t, gate, `CREATE TRIGGER wait BEFORE INSERT ON events FOR EACH ROW EXECUTE FUNCTION wait()`)
	runSQL(t, gate, `SELECT pg_advisory_lock(1)`)
	retired, begun := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := h.st.RetireSecretsKey(ctx, "someone")
		retired <- err
	}()
	h.waitForBlocked(t, 1)
	if !before {
		user = addPerson(t, h.st, "ann@example.com")
	}
	go func() { begun <- running.StartTOTPEnrolment(ctx, user, secret, running.Clock()) }()
	h.waitForBlocked(t, 2)
	runSQL(t, gate, `SELECT pg_advisory_unlock(1)`)
	if err := <-retired; err != nil {
		t.Errorf("RetireSecretsKey: %v", err)
	}
	if err := <-begun; !errors.Is(err, store.ErrNoSecretsKey) {
		t.Errorf("StartTOTPEnrolment = %v, want ErrNoSecretsKey", err)
	}
}

// TestARetirementThatMissedASecondFactorSaysSo begins one between the retirement's count and its removal of the keys.
func TestARetirementThatMissedASecondFactorSaysSo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := seedRetiring(t)
	running := h.runningWrapped(t)
	gate := connect(t, h.admin)
	runSQL(t, gate, `CREATE FUNCTION wait() RETURNS trigger LANGUAGE plpgsql AS
		'BEGIN PERFORM pg_advisory_xact_lock(1); RETURN NULL; END'`)
	runSQL(t, gate, `CREATE TRIGGER wait BEFORE DELETE ON recovery_codes FOR EACH STATEMENT EXECUTE FUNCTION wait()`)
	runSQL(t, gate, `SELECT pg_advisory_lock(1)`)
	retired := make(chan error, 1)
	go func() {
		_, err := h.st.RetireSecretsKey(ctx, "someone")
		retired <- err
	}()
	h.waitForBlocked(t, 1)
	user := addPerson(t, h.st, "ann@example.com")
	if err := running.StartTOTPEnrolment(ctx, user, "JBSWY3DPEHPK3PXP", running.Clock()); err != nil {
		t.Fatal(err)
	}
	runSQL(t, gate, `SELECT pg_advisory_unlock(1)`)
	if err := <-retired; err == nil || !strings.Contains(err.Error(), "1 second factors") {
		t.Errorf("RetireSecretsKey = %v, want it to name the second factor", err)
	}
	if n := h.count(t, `SELECT COUNT(*) FROM secrets_keys`); n == 0 {
		t.Error("a retirement that failed removed the data keys")
	}
}

// waitForBlocked returns once n of the database's sessions wait for a lock.
func (h retiring) waitForBlocked(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if h.count(t, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`) >= n {
			return
		}
	}
	t.Fatalf("never %d sessions waiting for a lock", n)
}
