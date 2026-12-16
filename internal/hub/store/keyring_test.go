package store_test

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func rawKey(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return b
}

func encode(key []byte) string { return base64.StdEncoding.EncodeToString(key) }

func TestKeyWrapping(t *testing.T) {
	t.Parallel()
	file, other, data := rawKey(t), rawKey(t), rawKey(t)
	wrapped, err := store.WrapKey(file, "data", 1, data)
	if err != nil {
		t.Fatalf("WrapKey: %v", err)
	}

	tests := []struct {
		name       string
		fileKey    []byte
		purpose    string
		generation int
		wantOpen   bool
	}{
		{"the same row and file key", file, "data", 1, true},
		{"another generation", file, "data", 2, false},
		{"another purpose", file, "recovery", 1, false},
		{"another file key", other, "data", 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := store.UnwrapKey(tt.fileKey, tt.purpose, tt.generation, wrapped)
			if tt.wantOpen {
				if err != nil || !bytes.Equal(got, data) {
					t.Errorf("unwrap failed: %v", err)
				}
				return
			}
			if err == nil {
				t.Error("the wrapped key opened")
			}
		})
	}

	t.Run("one value as file key and data key derives three different keys", func(t *testing.T) {
		same := rawKey(t)
		wrapping, err := hkdf.Key(sha256.New, same, []byte("machinator/key-wrap/v1"), "data 1", 32)
		if err != nil {
			t.Fatal(err)
		}
		org, err := store.DeriveOrgKey(same, "00000000")
		if err != nil {
			t.Fatal(err)
		}
		user, err := hkdf.Key(sha256.New, same, []byte("machinator/two-factor/v1"), "user 00000000", 32)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(wrapping, org) || bytes.Equal(wrapping, user) || bytes.Equal(org, user) {
			t.Error("two derivations of one key are equal")
		}
	})

	t.Run("with a next file a key wrapped by this store opens under next and not current", func(t *testing.T) {
		ctx := context.Background()
		dsn := storetest.DSN(t)
		st := openStore(t, dsn)
		current, next := rawKey(t), rawKey(t)
		insertKey(t, st, "data", 1, "active", current, rawKey(t))
		insertKey(t, st, "recovery", 1, "active", current, rawKey(t))
		if err := st.UseKeyFiles(ctx, current, next); err != nil {
			t.Fatalf("UseKeyFiles: %v", err)
		}
		made := rawKey(t)
		w, err := st.WrapNew("data", 9, made)
		if err != nil {
			t.Fatalf("WrapNew: %v", err)
		}
		if got, err := store.UnwrapKey(next, "data", 9, w); err != nil || !bytes.Equal(got, made) {
			t.Errorf("under next: %v", err)
		}
		if _, err := store.UnwrapKey(current, "data", 9, w); err == nil {
			t.Error("a key wrapped for next opened under current")
		}
	})
}

func openStore(t *testing.T, dsn string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// insertKey writes one row of secrets_keys directly, wrapped under fileKey.
func insertKey(t *testing.T, st *store.Store, purpose string, generation int, state string, fileKey, key []byte) {
	t.Helper()
	wrapped, err := store.WrapKey(fileKey, purpose, generation, key)
	if err != nil {
		t.Fatalf("WrapKey: %v", err)
	}
	err = st.Exec(context.Background(), `INSERT INTO secrets_keys (purpose, generation, state, wrapped, created_at)
		VALUES ($1, $2, $3, $4, now())`, purpose, generation, state, wrapped)
	if err != nil {
		t.Fatalf("insert key: %v", err)
	}
}

func TestRingOpensWithActiveThenPreviousThenReloads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	file, k1, k2, k3 := rawKey(t), rawKey(t), rawKey(t), rawKey(t)
	rec, err := openStore(t, dsn).AddOrganization(ctx, "ring")
	if err != nil {
		t.Fatal(err)
	}
	setUnder := func(t *testing.T, key []byte, name, value string) {
		t.Helper()
		set(t, openWithKey(t, dsn, encode(key)).Org(rec.ID), model.Variable{
			Scope: model.OrganizationScope, Name: name, Value: value})
	}
	setUnder(t, k1, "OLD", "old")
	admin := openStore(t, dsn)
	insertKey(t, admin, "data", 1, "previous", file, k1)
	insertKey(t, admin, "data", 2, "active", file, k2)
	insertKey(t, admin, "recovery", 1, "active", file, rawKey(t))

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st := openStore(t, dsn)
	st.Clock = func() time.Time { return now }
	if err := st.UseKeyFiles(ctx, file); err != nil {
		t.Fatalf("UseKeyFiles: %v", err)
	}
	read := func(name string) (string, error) {
		vars, err := st.Org(rec.ID).ListVariables(ctx, store.VariableFilter{})
		if err != nil {
			return "", err
		}
		for _, v := range vars {
			if v.Name == name {
				return v.Value, nil
			}
		}
		return "", store.ErrNotFound
	}

	t.Run("a value sealed under what is now previous opens", func(t *testing.T) {
		if got, err := read("OLD"); err != nil || got != "old" {
			t.Errorf("read = %q, %v", got, err)
		}
		if n := st.RingReloads(); n != 0 {
			t.Errorf("%d reloads for a read that opened", n)
		}
	})

	t.Run("a key made active by another process opens after the reload", func(t *testing.T) {
		if err := admin.Exec(ctx, `DELETE FROM variables WHERE name = 'OLD'`); err != nil {
			t.Fatal(err)
		}
		if err := admin.Exec(ctx, `UPDATE secrets_keys SET state = 'retired', wrapped = NULL, retired_at = now()
			WHERE purpose = 'data' AND generation = 1`); err != nil {
			t.Fatal(err)
		}
		if err := admin.Exec(ctx, `UPDATE secrets_keys SET state = 'previous' WHERE purpose = 'data' AND generation = 2`); err != nil {
			t.Fatal(err)
		}
		insertKey(t, admin, "data", 3, "active", file, k3)
		setUnder(t, k3, "NEW", "new")
		if got, err := read("NEW"); err != nil || got != "new" {
			t.Errorf("read after another process rotated = %q, %v", got, err)
		}
		if n := st.RingReloads(); n != 1 {
			t.Errorf("reloads = %d, want 1", n)
		}
	})

	t.Run("a value under neither key is ErrDecrypt and two failures in five seconds reload once", func(t *testing.T) {
		setUnder(t, rawKey(t), "STRANGE", "x")
		before := st.RingReloads()
		now = now.Add(10 * time.Second)
		for range 2 {
			if _, err := read("STRANGE"); !errors.Is(err, store.ErrDecrypt) {
				t.Errorf("read = %v, want ErrDecrypt", err)
			}
		}
		if n := st.RingReloads() - before; n != 1 {
			t.Errorf("two failing reads caused %d reloads, want 1", n)
		}
		now = now.Add(6 * time.Second)
		_, _ = read("STRANGE")
		if n := st.RingReloads() - before; n != 2 {
			t.Errorf("a failing read after the interval: %d reloads, want 2", n)
		}
	})
}

func TestLoadKeysRefusesAWrongKeyFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openStore(t, storetest.DSN(t))
	insertKey(t, st, "data", 1, "active", rawKey(t), rawKey(t))
	if err := st.UseKeyFiles(ctx, rawKey(t)); !errors.Is(err, store.ErrKeyFile) {
		t.Errorf("UseKeyFiles with the wrong file = %v, want ErrKeyFile", err)
	}
	if err := st.UseKeyFiles(ctx); !errors.Is(err, store.ErrKeyFile) {
		t.Errorf("UseKeyFiles with none = %v, want ErrKeyFile", err)
	}
}

// sealedBytes digests every ciphertext of the variables table, to show a step rewrote none.
func sealedBytes(t *testing.T, st *store.Store) string {
	t.Helper()
	sum, err := st.Bytes(context.Background(), `SELECT decode(md5(COALESCE(string_agg(
		encode(value_ciphertext, 'hex'), ',' ORDER BY id), '')), 'hex') FROM variables`)
	if err != nil {
		t.Fatal(err)
	}
	return string(sum)
}

func addDatabaseUnder(t *testing.T, dsn string, key []byte, orgID string) {
	t.Helper()
	ctx := context.Background()
	org := openWithKey(t, dsn, encode(key)).Org(orgID)
	project, env := projectWithProduction(t, org, "shop")
	host, _, err := org.AddHost(ctx, "db-1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = org.AddDatabase(ctx, model.Database{ProjectID: project.ID, EnvironmentID: env.ID, HostID: host.ID,
		Name: "orders", Engine: model.EnginePostgreSQL, Version: "18-alpine"}, "pw")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
}

func TestAdoptKeyFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	type prepared struct {
		dsn      string
		env      string
		fileKey  []byte
		wantData []byte
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T) prepared
		wantErr string
	}{
		{"a key file and the variable's key", func(t *testing.T) prepared {
			dsn, envKey, file := storetest.DSN(t), rawKey(t), rawKey(t)
			rec, _ := openStore(t, dsn).AddOrganization(ctx, "a")
			set(t, openWithKey(t, dsn, encode(envKey)).Org(rec.ID), model.Variable{
				Scope: model.OrganizationScope, Name: "V", Value: "v"})
			return prepared{dsn, encode(envKey), file, envKey}
		}, ""},
		{"a key file only on a hub holding nothing", func(t *testing.T) prepared {
			return prepared{dsn: storetest.DSN(t), fileKey: rawKey(t)}
		}, ""},
		{"a key file only whose key opens the values", func(t *testing.T) prepared {
			dsn, file := storetest.DSN(t), rawKey(t)
			rec, _ := openStore(t, dsn).AddOrganization(ctx, "a")
			set(t, openWithKey(t, dsn, encode(file)).Org(rec.ID), model.Variable{
				Scope: model.OrganizationScope, Name: "V", Value: "v"})
			return prepared{dsn, "", file, file}
		}, ""},
		{"a key file only that opens nothing", func(t *testing.T) prepared {
			dsn := storetest.DSN(t)
			rec, _ := openStore(t, dsn).AddOrganization(ctx, "a")
			set(t, openWithKey(t, dsn, randomKey(t)).Org(rec.ID), model.Variable{
				Scope: model.OrganizationScope, Name: "V", Value: "v"})
			return prepared{dsn: dsn, fileKey: rawKey(t)}
		}, "the database holds values in variables sealed under a key this hub was not given; " +
			"start it once with MACHINATOR_SECRETS_KEY set as well"},
		{"the wrong variable key", func(t *testing.T) prepared {
			dsn := storetest.DSN(t)
			rec, _ := openStore(t, dsn).AddOrganization(ctx, "a")
			set(t, openWithKey(t, dsn, randomKey(t)).Org(rec.ID), model.Variable{
				Scope: model.OrganizationScope, Name: "V", Value: "v"})
			return prepared{dsn: dsn, env: randomKey(t), fileKey: rawKey(t)}
		}, "MACHINATOR_SECRETS_KEY does not open this database's values in variables"},
		{"a database left under two keys", func(t *testing.T) prepared {
			dsn, envKey := storetest.DSN(t), rawKey(t)
			rec, _ := openStore(t, dsn).AddOrganization(ctx, "a")
			set(t, openWithKey(t, dsn, encode(envKey)).Org(rec.ID), model.Variable{
				Scope: model.OrganizationScope, Name: "V", Value: "v"})
			addDatabaseUnder(t, dsn, rawKey(t), rec.ID)
			return prepared{dsn: dsn, env: encode(envKey), fileKey: rawKey(t)}
		}, "MACHINATOR_SECRETS_KEY does not open this database's values in databases"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.prepare(t)
			st := openStore(t, p.dsn)
			before := sealedBytes(t, st)
			adopted, err := st.AdoptKeyFile(ctx, p.fileKey, p.env)
			rows, _ := st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys`)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr || adopted || rows != 0 {
					t.Fatalf("AdoptKeyFile = %v, %v with %d rows, want the refusal %q and no rows", adopted, err,
						rows, tt.wantErr)
				}
				return
			}
			if err != nil || !adopted || rows != 2 {
				t.Fatalf("AdoptKeyFile = %v, %v with %d rows, want true and 2 rows", adopted, err, rows)
			}
			if after := sealedBytes(t, st); after != before {
				t.Error("a sealed row changed")
			}
			keys := unwrapAll(t, st, p.fileKey)
			if p.wantData != nil && !bytes.Equal(keys["data"], p.wantData) {
				t.Error("data generation 1 is not the key that was in use")
			}
			recovery := keys["recovery"]
			if p.wantData != nil {
				want, _ := store.DeriveRecoveryKey(p.wantData)
				if !bytes.Equal(recovery, want) || bytes.Equal(recovery, p.wantData) {
					t.Error("the recovery key is not the derivation of the key in use, or is the key itself")
				}
			}
			again, err := st.AdoptKeyFile(ctx, p.fileKey, p.env)
			if err != nil || again {
				t.Errorf("a second call = %v, %v, want false and no error", again, err)
			}
		})
	}
}

// unwrapAll unwraps both generation 1 rows under fileKey, by purpose.
func unwrapAll(t *testing.T, st *store.Store, fileKey []byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, purpose := range []string{"data", "recovery"} {
		wrapped, err := st.Bytes(context.Background(),
			`SELECT wrapped FROM secrets_keys WHERE purpose = $1 AND generation = 1`, purpose)
		if err != nil {
			t.Fatalf("read %s: %v", purpose, err)
		}
		key, err := store.UnwrapKey(fileKey, purpose, 1, wrapped)
		if err != nil {
			t.Fatalf("unwrap %s: %v", purpose, err)
		}
		out[purpose] = key
	}
	return out
}

func TestAdoptKeyFileOnceUnderContention(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn, file := storetest.DSN(t), rawKey(t)
	var wrote atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		st := openStore(t, dsn)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if adopted, err := st.AdoptKeyFile(ctx, file, ""); err != nil {
				t.Errorf("AdoptKeyFile: %v", err)
			} else if adopted {
				wrote.Add(1)
			}
		}()
	}
	wg.Wait()
	st := openStore(t, dsn)
	if n, _ := st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys WHERE purpose = 'data' AND generation = 1`); n != 1 ||
		wrote.Load() != 1 {
		t.Errorf("%d data generation 1 rows and %d writers, want 1 and 1", n, wrote.Load())
	}
}

func TestAdoptKeyFileWaitsForTheRotationLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("released in time", func(t *testing.T) {
		dsn := storetest.DSN(t)
		holder, st := openStore(t, dsn), openStore(t, dsn)
		release, err := holder.HoldRotationLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, release)
		st.LockWait = 10 * time.Second
		adopted, err := st.AdoptKeyFile(ctx, rawKey(t), "")
		if err != nil || !adopted {
			t.Errorf("AdoptKeyFile = %v, %v, want it to wait and write", adopted, err)
		}
	})
	t.Run("held past the wait", func(t *testing.T) {
		dsn := storetest.DSN(t)
		holder, st := openStore(t, dsn), openStore(t, dsn)
		release, err := holder.HoldRotationLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		st.LockWait = 200 * time.Millisecond
		if _, err := st.AdoptKeyFile(ctx, rawKey(t), ""); !errors.Is(err, store.ErrLockHeld) {
			t.Errorf("AdoptKeyFile = %v, want ErrLockHeld", err)
		}
		if n, _ := st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys`); n != 0 {
			t.Errorf("%d rows written without the lock", n)
		}
	})
	t.Run("the context ends first", func(t *testing.T) {
		dsn := storetest.DSN(t)
		holder, st := openStore(t, dsn), openStore(t, dsn)
		release, err := holder.HoldRotationLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		short, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		if _, err := st.AdoptKeyFile(short, rawKey(t), ""); !errors.Is(err, store.ErrLockHeld) {
			t.Errorf("AdoptKeyFile = %v, want ErrLockHeld", err)
		}
	})
}

// TestAMovedHubStillOpensForTheReleaseBefore is the property the rollback rests on: after the move, a store that
// knows nothing of secrets_keys and holds the variable's key reads every sealed kind and checks a recovery code, and
// so does a wrapped store.
func TestAMovedHubStillOpensForTheReleaseBefore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	f.enrol(t, f.ann, "JBSWY3DPEHPK3PXP", 1, "aaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbb")
	f.enrol(t, f.bo, "JBSWY3DPEHPK3PXP", 1, "cccccccccccccccccccc", "dddddddddddddddddddd")
	rec, err := f.st.AddOrganization(ctx, "moved")
	if err != nil {
		t.Fatal(err)
	}
	set(t, f.st.Org(rec.ID), model.Variable{Scope: model.OrganizationScope, Name: "V", Value: "v"})

	file := rawKey(t)
	if adopted, err := f.st.AdoptKeyFile(ctx, file, f.key); err != nil || !adopted {
		t.Fatalf("AdoptKeyFile = %v, %v", adopted, err)
	}

	releaseBefore := openWithKey(t, f.dsn, f.key)
	wrapped := openStore(t, f.dsn)
	if err := wrapped.UseKeyFiles(ctx, file); err != nil {
		t.Fatalf("UseKeyFiles: %v", err)
	}
	tests := []struct {
		name string
		st   *store.Store
		user model.User
		code string
	}{
		{"the release before", releaseBefore, f.ann, "aaaaaaaaaaaaaaaaaaaa"},
		{"a wrapped store", wrapped, f.bo, "cccccccccccccccccccc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if vars, err := tt.st.Org(rec.ID).ListVariables(ctx, store.VariableFilter{}); err != nil || len(vars) != 1 {
				t.Errorf("variables: %v (%d)", err, len(vars))
			}
			if secret, err := tt.st.TOTPSecret(ctx, tt.user.ID); err != nil || secret != "JBSWY3DPEHPK3PXP" {
				t.Errorf("TOTP secret: %v", err)
			}
			if ok, err := tt.st.UseRecoveryCode(ctx, tt.user.ID, tt.code, time.Now()); err != nil || !ok {
				t.Errorf("a recovery code made before the move = %v, %v", ok, err)
			}
		})
	}
}

func TestRewrapKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWrappedHub(t)
	next := rawKey(t)
	if _, err := w.st.AdvanceRotation(ctx, store.StartedByCLI, (&events{}).record); err != nil {
		t.Fatal(err)
	}
	digest := func() string {
		sum, err := w.st.Bytes(ctx, `SELECT decode(md5(string_agg(encode(wrapped, 'hex'), ',' ORDER BY purpose, generation)),
			'hex') FROM secrets_keys WHERE state <> 'retired'`)
		if err != nil {
			t.Fatal(err)
		}
		return string(sum)
	}
	unwrapsUnder := func(t *testing.T, file []byte) (ok, bad int) {
		t.Helper()
		rows, err := w.st.WrappedRows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if _, err := store.UnwrapKey(file, r.Purpose, r.Generation, r.Wrapped); err == nil {
				ok++
			} else {
				bad++
			}
		}
		return ok, bad
	}

	t.Run("a transaction that cannot finish leaves every row under the first file", func(t *testing.T) {
		conn := connect(t, w.dsn)
		hold, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = hold.Rollback(ctx) }()
		if _, err := hold.Exec(ctx, `SELECT 1 FROM secrets_keys WHERE purpose = 'recovery' FOR UPDATE`); err != nil {
			t.Fatal(err)
		}
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if err := w.open(t).RewrapKeys(short, w.file, next); err == nil {
			t.Fatal("RewrapKeys finished under a row lock held past its context")
		}
		if ok, bad := unwrapsUnder(t, w.file); bad != 0 || ok != 3 {
			t.Errorf("%d rows open under the first file and %d do not, want 3 and 0", ok, bad)
		}
	})

	t.Run("a rewrap moves every live row and a second run changes nothing", func(t *testing.T) {
		if err := w.open(t).RewrapKeys(ctx, w.file, next); err != nil {
			t.Fatalf("RewrapKeys: %v", err)
		}
		if ok, bad := unwrapsUnder(t, next); bad != 0 || ok != 3 {
			t.Errorf("%d rows open under the next file and %d do not, want 3 and 0", ok, bad)
		}
		if ok, _ := unwrapsUnder(t, w.file); ok != 0 {
			t.Errorf("%d rows still open under the first file", ok)
		}
		before := digest()
		if err := w.open(t).RewrapKeys(ctx, w.file, next); err != nil {
			t.Fatalf("second RewrapKeys: %v", err)
		}
		if digest() != before {
			t.Error("a second run rewrote a row")
		}
	})

	t.Run("who opens what afterwards", func(t *testing.T) {
		st := w.open(t)
		if err := st.UseKeyFiles(ctx, next); err != nil {
			t.Errorf("the next file alone: %v", err)
		}
		if err := w.open(t).UseKeyFiles(ctx, w.file); !errors.Is(err, store.ErrKeyFile) {
			t.Errorf("the first file after the rewrap = %v, want ErrKeyFile", err)
		}
		if err := w.open(t).UseKeyFiles(ctx, rawKey(t)); !errors.Is(err, store.ErrKeyFile) {
			t.Errorf("a third key = %v, want ErrKeyFile", err)
		}
		if err := w.open(t).UseKeyFiles(ctx, w.file, next); err != nil {
			t.Errorf("both files: %v", err)
		}
	})

	t.Run("a rotation started holding both files is wrapped under next", func(t *testing.T) {
		both := w.open(t)
		if err := both.UseKeyFiles(ctx, w.file, next); err != nil {
			t.Fatal(err)
		}
		*w.clock = w.clock.Add(48 * time.Hour)
		if _, err := both.AdvanceRotation(ctx, "", nil); err != nil {
			t.Fatalf("retiring generation 1: %v", err)
		}
		if _, err := both.AdvanceRotation(ctx, store.StartedBySchedule, (&events{}).record); err != nil {
			t.Fatalf("AdvanceRotation: %v", err)
		}
		only := w.open(t)
		if err := only.UseKeyFiles(ctx, next); err != nil {
			t.Fatalf("a hub started with next alone: %v", err)
		}
		for _, r := range w.sealedReads(t, only) {
			if err := r.read(ctx); err != nil {
				t.Errorf("%s unreadable under the next file alone: %v", r.column, err)
			}
		}
	})

	t.Run("the lock is waited for", func(t *testing.T) {
		w := newWrappedHub(t)
		holder := w.open(t)
		release, err := holder.HoldRotationLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, release)
		st := w.open(t)
		st.LockWait = 10 * time.Second
		if err := st.RewrapKeys(ctx, w.file, rawKey(t)); err != nil {
			t.Errorf("RewrapKeys while the lock was held for a moment: %v", err)
		}
	})
}
