package store_test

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

// wrappedHub is a hub that has moved to wrapped mode: every sealed column of seedSealedHub, two second factors
// with recovery codes, and a store with an injected clock.
type wrappedHub struct {
	sealedHub
	env, file []byte
	st        *store.Store
	clock     *time.Time
	users     []model.User
}

const (
	codeAnn = "aaaaaaaaaaaaaaaaaaaa"
	codeBo  = "bbbbbbbbbbbbbbbbbbbb"
)

func newWrappedHub(t *testing.T) *wrappedHub {
	t.Helper()
	ctx := context.Background()
	w := &wrappedHub{env: rawKey(t), file: rawKey(t)}
	w.sealedHub = seedSealedHub(t, encode(w.env))
	start := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	w.clock = &start
	direct := openWithKey(t, w.dsn, encode(w.env))
	for i, email := range []string{"ann@example.com", "bo@example.com"} {
		u, _, err := direct.CreateUser(ctx, store.NewUser{Email: email})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		if err := direct.StartTOTPEnrolment(ctx, u.ID, "JBSWY3DPEHPK3PXP", start); err != nil {
			t.Fatalf("StartTOTPEnrolment: %v", err)
		}
		if err := direct.ConfirmTOTP(ctx, u.ID, 1, []string{[]string{codeAnn, codeBo}[i]}, ""); err != nil {
			t.Fatalf("ConfirmTOTP: %v", err)
		}
		w.users = append(w.users, u)
	}
	w.st = w.open(t)
	if adopted, err := w.st.AdoptKeyFile(ctx, w.file, encode(w.env)); err != nil || !adopted {
		t.Fatalf("AdoptKeyFile = %v, %v", adopted, err)
	}
	if err := w.st.UseKeyFiles(ctx, w.file); err != nil {
		t.Fatalf("UseKeyFiles: %v", err)
	}
	return w
}

// open is a store on this hub's database with the clock injected, not yet using any key.
func (w *wrappedHub) open(t *testing.T) *store.Store {
	t.Helper()
	st := openStore(t, w.dsn)
	st.Clock = func() time.Time { return *w.clock }
	return st
}

// another is a second wrapped store, which loads secrets_keys as it stands now.
func (w *wrappedHub) another(t *testing.T) *store.Store {
	t.Helper()
	st := w.open(t)
	if err := st.UseKeyFiles(context.Background(), w.file); err != nil {
		t.Fatalf("UseKeyFiles: %v", err)
	}
	return st
}

// dataKey unwraps one generation of the data key, which must still be live.
func (w *wrappedHub) dataKey(t *testing.T, generation int) []byte {
	t.Helper()
	wrapped, err := w.st.Bytes(context.Background(),
		`SELECT wrapped FROM secrets_keys WHERE purpose = 'data' AND generation = $1`, generation)
	if err != nil {
		t.Fatalf("read generation %d: %v", generation, err)
	}
	key, err := store.UnwrapKey(w.file, "data", generation, wrapped)
	if err != nil {
		t.Fatalf("unwrap generation %d: %v", generation, err)
	}
	return key
}

// readsUnder runs every organization column's reader against a direct store holding only key.
func (w *wrappedHub) readsUnder(t *testing.T, key []byte) map[string]error {
	t.Helper()
	out := map[string]error{}
	for _, r := range w.sealedReads(t, openWithKey(t, w.dsn, encode(key))) {
		out[r.column] = r.read(context.Background())
	}
	return out
}

func (w *wrappedHub) state(t *testing.T, query string) string {
	t.Helper()
	var got string
	err := w.st.QueryText(context.Background(), query, &got)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return got
}

// events collects what a record function was asked to write.
type events struct {
	mu   sync.Mutex
	got  []string
	fail string
}

func (e *events) record(_ context.Context, orgID string, generation int, by string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if orgID == e.fail {
		return errors.New("event refused")
	}
	e.got = append(e.got, orgID+" "+by+" "+string(rune('0'+generation)))
	return nil
}

func TestAdvanceRotationMovesEveryColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	ev := &events{}
	adv, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, ev.record)
	if err != nil {
		t.Fatalf("AdvanceRotation: %v", err)
	}
	if !adv.Started || adv.Generation != 2 || !adv.Passed || !adv.Recorded || adv.Retired {
		t.Fatalf("advance = %+v, want started, generation 2, passed and recorded, not retired", adv)
	}

	t.Run("every organization column opens under the new key and none under the old", func(t *testing.T) {
		for column, err := range w.readsUnder(t, w.dataKey(t, 2)) {
			if err != nil {
				t.Errorf("%s under the new key: %v", column, err)
			}
		}
		for column, err := range w.readsUnder(t, w.env) {
			if !errors.Is(err, store.ErrDecrypt) {
				t.Errorf("%s under the old key = %v, want ErrDecrypt", column, err)
			}
		}
	})

	t.Run("second factors moved and recovery codes still check", func(t *testing.T) {
		fresh := openWithKey(t, w.dsn, encode(w.dataKey(t, 2)))
		for _, u := range w.users {
			if secret, err := fresh.TOTPSecret(ctx, u.ID); err != nil || secret != "JBSWY3DPEHPK3PXP" {
				t.Errorf("TOTP secret under the new key: %v", err)
			}
		}
		for i, code := range []string{codeAnn, codeBo} {
			if ok, err := w.another(t).UseRecoveryCode(ctx, w.users[i].ID, code, *w.clock); err != nil || !ok {
				t.Errorf("a recovery code made before the rotation = %v, %v", ok, err)
			}
		}
	})

	t.Run("a second call starts nothing new while the previous key is there", func(t *testing.T) {
		again, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, ev.record)
		if err != nil || again.Started || again.Generation != 2 {
			t.Errorf("second call = %+v, %v", again, err)
		}
	})
}

func TestAdvanceRotationNeedsTheLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	holder := w.open(t)
	release, err := holder.HoldRotationLock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, nil); !errors.Is(err, store.ErrRotationRunning) {
		t.Fatalf("AdvanceRotation = %v, want ErrRotationRunning", err)
	}
	if n, _ := w.st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys`); n != 2 {
		t.Errorf("secrets_keys holds %d rows, want the 2 it held", n)
	}
}

// TestAdvanceRotationResumes builds the state each stop leaves, as design.md's crash table lists them, and shows
// the next call reads every value there and finishes.
func TestAdvanceRotationResumes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tests := []struct {
		name  string
		build func(t *testing.T, w *wrappedHub)
		// moved is the number of variable rows the finishing call re-encrypts for the one organization.
		wantMoved, wantSkipped int
	}{
		{"after the key is made, before any row", func(t *testing.T, w *wrappedHub) {
			if err := w.st.StartRotationOnly(ctx, store.StartedBySchedule); err != nil {
				t.Fatal(err)
			}
		}, 1, 0},
		{"after every row, before resealed_at", func(t *testing.T, w *wrappedHub) {
			if _, err := w.st.AdvanceRotation(ctx, store.StartedBySchedule, (&events{}).record); err != nil {
				t.Fatal(err)
			}
			if err := w.st.Exec(ctx, `UPDATE secrets_keys SET resealed_at = NULL, recorded_at = NULL
				WHERE purpose = 'data' AND state = 'active'`); err != nil {
				t.Fatal(err)
			}
		}, 0, 1},
		{"inside one table, a row that cannot be opened", func(t *testing.T, w *wrappedHub) {
			if err := w.st.StartRotationOnly(ctx, store.StartedBySchedule); err != nil {
				t.Fatal(err)
			}
			if err := w.st.Exec(ctx, `UPDATE applications SET hook_secret = '\x00112233'::bytea WHERE id = $1`,
				w.appHook); err != nil {
				t.Fatal(err)
			}
			if _, err := w.st.AdvanceRotation(ctx, "", nil); !errors.Is(err, store.ErrDecrypt) {
				t.Fatalf("a pass over a corrupt row = %v, want ErrDecrypt", err)
			}
			text := w.state(t, `SELECT last_error FROM secrets_keys WHERE purpose = 'data' AND state = 'active'`)
			if !strings.Contains(text, "applications in organization "+w.orgID) {
				t.Errorf("last_error = %q, want the table and the organization", text)
			}
			if _, err := w.st.Org(w.orgID).HookSecret(ctx, w.appNone); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("reading beside the corrupt row: %v", err)
			}
			if err := w.st.Exec(ctx, `UPDATE applications SET hook_secret = NULL WHERE id = $1`, w.appHook); err != nil {
				t.Fatal(err)
			}
		}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWrappedHub(t)
			tt.build(t, w)
			other := w.another(t)
			for _, r := range w.sealedReads(t, other) {
				if r.column == "applications" {
					continue
				}
				if err := r.read(ctx); err != nil {
					t.Errorf("%s unreadable at the stop: %v", r.column, err)
				}
			}
			ev := &events{}
			adv, err := w.st.AdvanceRotation(ctx, "", ev.record)
			if err != nil {
				t.Fatalf("the finishing call: %v", err)
			}
			c := ownCount(t, adv.Pass, w.orgID)
			if c.Variables != tt.wantMoved || c.SkippedVariables != tt.wantSkipped {
				t.Errorf("variables re-encrypted %d skipped %d, want %d and %d", c.Variables, c.SkippedVariables,
					tt.wantMoved, tt.wantSkipped)
			}
			if !adv.Passed || !adv.Recorded {
				t.Errorf("advance = %+v, want it passed and recorded", adv)
			}
			if got := w.state(t, `SELECT COALESCE(last_error, '') FROM secrets_keys
				WHERE purpose = 'data' AND state = 'active'`); got != "" {
				t.Errorf("last_error = %q after a clean finish", got)
			}
		})
	}
}

func TestAdvanceRotationKeepsAValueWrittenMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	stale := w.another(t)
	runner := w.st
	runner.OnRotationRead(func(orgID, table string) {
		if orgID != w.orgID || table != "variables" {
			return
		}
		runner.OnRotationRead(nil)
		fresh := w.another(t)
		set(t, fresh.Org(w.orgID), model.Variable{Scope: model.OrganizationScope, Name: "NEW", Value: "new"})
		set(t, stale.Org(w.orgID), model.Variable{Scope: model.OrganizationScope, Name: "STALE", Value: "stale"})
	})
	adv, err := runner.AdvanceRotation(ctx, store.StartedByCLI, (&events{}).record)
	if err != nil {
		t.Fatalf("AdvanceRotation: %v", err)
	}
	if c := ownCount(t, adv.Pass, w.orgID); c.Variables != 1 || c.SkippedVariables != 0 {
		t.Errorf("the pass moved %d variables and skipped %d, want the one it read and none", c.Variables,
			c.SkippedVariables)
	}
	names := func(st *store.Store) map[string]string {
		vars, err := st.Org(w.orgID).ListVariables(ctx, store.VariableFilter{})
		if err != nil {
			t.Fatalf("ListVariables: %v", err)
		}
		out := map[string]string{}
		for _, v := range vars {
			out[v.Name] = v.Value
		}
		return out
	}
	if got := names(w.another(t)); got["NEW"] != "new" || got["STALE"] != "stale" {
		t.Errorf("variables after the pass = %v, want both kept", got)
	}

	*w.clock = w.clock.Add(25 * time.Hour)
	sweep, err := runner.AdvanceRotation(ctx, "", nil)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n := ownCount(t, sweep.Pass, w.orgID).Variables; n != 1 {
		t.Errorf("the sweep moved %d variables, want only the one sealed under the previous key", n)
	}
	if sweep.Retired {
		t.Error("a sweep that moved a row retired the previous key")
	}
}

func TestAdvanceRotationRetiresAfterADrainAndACleanSweep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	stale := w.another(t)
	if _, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, (&events{}).record); err != nil {
		t.Fatal(err)
	}
	live := func() string {
		return w.state(t, `SELECT string_agg(generation || ':' || state, ',' ORDER BY generation) FROM secrets_keys
			WHERE purpose = 'data'`)
	}

	*w.clock = w.clock.Add(23 * time.Hour)
	if adv, err := w.st.AdvanceRotation(ctx, "", nil); err != nil || adv.Retired || live() != "1:previous,2:active" {
		t.Fatalf("at 23 hours: %+v, %v, %s", adv, err, live())
	}

	set(t, stale.Org(w.orgID), model.Variable{Scope: model.OrganizationScope, Name: "LATE", Value: "late"})
	*w.clock = w.clock.Add(time.Hour)
	adv, err := w.st.AdvanceRotation(ctx, "", nil)
	if err != nil || adv.Retired || ownCount(t, adv.Pass, w.orgID).Variables != 1 {
		t.Fatalf("at 24 hours with a late write: %+v, %v", adv, err)
	}
	if got := w.state(t, `SELECT resealed_at::text FROM secrets_keys WHERE purpose = 'data' AND state = 'active'`); got == "" {
		t.Error("resealed_at is empty")
	}
	resealed := w.clock.Format("2006-01-02 15:04:05")
	if got := w.state(t, `SELECT to_char(resealed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') FROM secrets_keys
		WHERE purpose = 'data' AND state = 'active'`); got != resealed {
		t.Errorf("resealed_at = %s, want it moved to %s", got, resealed)
	}

	*w.clock = w.clock.Add(24 * time.Hour)
	adv, err = w.st.AdvanceRotation(ctx, "", nil)
	if err != nil || !adv.Retired {
		t.Fatalf("24 hours later: %+v, %v", adv, err)
	}
	if got := live(); got != "1:retired,2:active" {
		t.Errorf("keys = %s", got)
	}
	if n, _ := w.st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys WHERE state = 'retired' AND wrapped IS NOT NULL`); n != 0 {
		t.Error("a retired key still holds its wrapped value")
	}
	for column, err := range w.readsUnder(t, w.dataKey(t, 2)) {
		if err != nil {
			t.Errorf("%s under the active key after the retirement: %v", column, err)
		}
	}
	for column, err := range w.readsUnder(t, w.env) {
		if !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("%s under the retired key = %v, want ErrDecrypt", column, err)
		}
	}
}

func TestAdvanceRotationRecordsBeforeItRetires(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	orgs := []string{w.orgID}
	for _, name := range []string{"second", "third"} {
		rec, err := w.st.AddOrganization(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		orgs = append(orgs, rec.ID)
	}

	t.Run("the actor is the one who started it", func(t *testing.T) {
		ev := &events{}
		if err := w.st.StartRotationOnly(ctx, store.StartedByCLI); err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.AdvanceRotation(ctx, store.StartedBySchedule, ev.record); err != nil {
			t.Fatal(err)
		}
		if len(ev.got) < 3 {
			t.Fatalf("recorded %d organizations, want at least 3", len(ev.got))
		}
		for _, g := range ev.got {
			if !strings.Contains(g, " cli ") {
				t.Errorf("event %q carries the wrong actor", g)
			}
		}
	})

	t.Run("a failed event leaves recorded_at empty, keeps every value readable and is tried again", func(t *testing.T) {
		w := newWrappedHub(t)
		rec, err := w.st.AddOrganization(ctx, "second")
		if err != nil {
			t.Fatal(err)
		}
		ev := &events{fail: rec.ID}
		if _, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, ev.record); err == nil {
			t.Fatal("a failing record did not fail the call")
		}
		active := `FROM secrets_keys WHERE purpose = 'data' AND state = 'active'`
		if got := w.state(t, `SELECT COALESCE(recorded_at::text, '') `+active); got != "" {
			t.Errorf("recorded_at = %q after a failed event", got)
		}
		if got := w.state(t, `SELECT last_error `+active); got != "recording the rotation in organization "+rec.ID {
			t.Errorf("last_error = %q", got)
		}
		for column, err := range w.readsUnder(t, w.dataKey(t, 2)) {
			if err != nil {
				t.Errorf("%s unreadable after a failed record: %v", column, err)
			}
		}
		*w.clock = w.clock.Add(48 * time.Hour)
		if adv, err := w.st.AdvanceRotation(ctx, "", ev.record); err == nil || adv.Retired {
			t.Fatalf("a second failing call = %+v, %v", adv, err)
		}
		ev.fail = ""
		adv, err := w.st.AdvanceRotation(ctx, "", ev.record)
		if err != nil || !adv.Recorded || adv.Retired {
			t.Fatalf("the call that records = %+v, %v; want it to record and retire nothing", adv, err)
		}
		if got := w.state(t, `SELECT COALESCE(last_error, '') `+active); got != "" {
			t.Errorf("last_error = %q after recording", got)
		}
		orgsNow, _ := w.st.ListOrganizations(ctx)
		if len(ev.got) < len(orgsNow) {
			t.Errorf("%d events for %d organizations", len(ev.got), len(orgsNow))
		}
		if adv, err = w.st.AdvanceRotation(ctx, "", ev.record); err != nil || !adv.Retired {
			t.Errorf("the next call = %+v, %v; want the previous key retired", adv, err)
		}
	})
}

func TestAdvanceRotationDoesNotOverwriteAnEnrolmentMadeDuringThePass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	cy, _, err := w.st.CreateUser(ctx, store.NewUser{Email: "cy@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	const before, during = "JBSWY3DPEHPK3PXP", "KRSXG5CTMVRXEZLU"
	direct := openWithKey(t, w.dsn, encode(w.env))
	if err := direct.StartTOTPEnrolment(ctx, cy.ID, during, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	conn := connect(t, w.dsn)
	var sealedDuring []byte
	if err := conn.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, cy.ID).
		Scan(&sealedDuring); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if err := direct.StartTOTPEnrolment(ctx, cy.ID, before, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}

	hubTx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := hubTx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, cy.ID); err != nil {
		t.Fatalf("lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, (&events{}).record)
		done <- err
	}()
	waitForLockWait(t, w.dsn)
	if _, err := hubTx.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = $2 WHERE id = $1`, cy.ID,
		sealedDuring); err != nil {
		t.Fatalf("replace the secret: %v", err)
	}
	if err := hubTx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("AdvanceRotation: %v", err)
	}
	got, err := w.another(t).TOTPSecret(ctx, cy.ID)
	if err != nil || got != during {
		t.Errorf("the secret after the rotation = %q, %v; want the one made during the pass, %q", got, err, during)
	}
}

func TestAdvanceRotationLetsARecoveryCodeInsertThrough(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	conn := connect(t, w.dsn)
	var victim, blocker string
	if err := conn.QueryRow(ctx, `SELECT MIN(id), MAX(id) FROM users WHERE totp_secret_ciphertext IS NOT NULL`).
		Scan(&victim, &blocker); err != nil || victim == blocker {
		t.Fatalf("pick users: %q %q %v", victim, blocker, err)
	}
	hold, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := hold.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, blocker); err != nil {
		t.Fatalf("lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, (&events{}).record)
		done <- err
	}()
	waitForLockWait(t, w.dsn)
	insert, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := w.another(t).ReplaceRecoveryCodes(insert, victim, []string{"cccccccccccccccc"}); err != nil {
		t.Errorf("a recovery code insert while the pass held the users rows: %v", err)
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("AdvanceRotation: %v", err)
	}
}
