package store_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// randomKey is a master key in the shape MACHINATOR_SECRETS_KEY carries.
func randomKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestUseSecretsKeyRefusesAnythingButThirtyTwoBytes(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)

	tests := []struct {
		name string
		key  string
		want string
	}{
		{"empty", "", "no secrets key"},
		{"not base64", "not base64!", "not base64"},
		{"too short", base64.StdEncoding.EncodeToString([]byte("sixteen bytes...")), "is 16 bytes"},
		{"too long", base64.StdEncoding.EncodeToString(make([]byte, 64)), "is 64 bytes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := st.UseSecretsKey(tc.key)
			if err == nil {
				t.Fatalf("UseSecretsKey(%q) succeeded", tc.key)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
			if st.HasSecretsKey() {
				t.Error("a refused key was installed anyway")
			}
		})
	}
}

// TestSecretsRoundTripAndIsolation is the whole of what the encryption
// promises: a value comes back, a ciphertext does not open for another
// organization, and it does not open under another key.
func TestSecretsRoundTripAndIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	key := randomKey(t)

	st := openWithKey(t, dsn, key)
	a, err := st.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("add organization a: %v", err)
	}
	b, err := st.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("add organization b: %v", err)
	}
	setVariable(t, st, a.ID, "TOKEN", "s3cret")

	t.Run("round trip", func(t *testing.T) {
		vars, err := variables(st, a.ID)
		if err != nil || len(vars) != 1 || vars["TOKEN"] != "s3cret" {
			t.Fatalf("read back %v, %v, want one variable holding s3cret", vars, err)
		}
	})

	// Moving a row between organizations is not something a store method can
	// do -- which is the point -- so the ciphertext is copied on a raw
	// connection, the one way it could ever happen.
	t.Run("wrong organization does not open", func(t *testing.T) {
		conn := connect(t, dsn)
		runSQL(t, conn, `SELECT set_config('app.across', 'on', false)`)
		const copyRow = `INSERT INTO variables
			(id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at)
			SELECT 'ffffffff', $1, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at
			FROM variables WHERE org_id = $2`
		if _, err := conn.Exec(ctx, copyRow, b.ID, a.ID); err != nil {
			t.Fatalf("copy ciphertext into the other organization: %v", err)
		}
		_, err := variables(st, b.ID)
		if !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("another organization's read = %v, want ErrDecrypt", err)
		}
	})

	t.Run("wrong key does not open", func(t *testing.T) {
		other := openWithKey(t, dsn, randomKey(t))
		_, err := variables(other, a.ID)
		if !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("another key's read = %v, want ErrDecrypt", err)
		}
	})

	t.Run("no key at all", func(t *testing.T) {
		none, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = none.Close() })
		if _, err := variables(none, a.ID); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("opening with no key = %v, want ErrNoSecretsKey", err)
		}
		if _, err := none.Seal(a.ID, "y"); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("sealing with no key = %v, want ErrNoSecretsKey", err)
		}
	})
}

// TestSecretsKeyRotation re-encrypts under a new key and checks that the old
// one stops working and the new one starts.
func TestSecretsKeyRotation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	first, second := randomKey(t), randomKey(t)

	st := openWithKey(t, dsn, first)
	a, err := st.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("add organization: %v", err)
	}
	b, err := st.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("add organization: %v", err)
	}
	setVariable(t, st, a.ID, "ONE", "1")
	setVariable(t, st, a.ID, "TWO", "2")
	setVariable(t, st, b.ID, "THREE", "3")

	rotation, err := st.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	if n := ownCount(t, rotation, a.ID).Variables; n != 2 {
		t.Errorf("re-encrypted %d variables of a, want 2", n)
	}
	if n := ownCount(t, rotation, b.ID).Variables; n != 1 {
		t.Errorf("re-encrypted %d variables of b, want 1", n)
	}

	t.Run("new key opens", func(t *testing.T) {
		vars, err := variables(openWithKey(t, dsn, second), a.ID)
		if err != nil || len(vars) != 2 || vars["ONE"] != "1" || vars["TWO"] != "2" {
			t.Errorf("read back %v, %v, want both values unchanged", vars, err)
		}
	})

	t.Run("old key does not", func(t *testing.T) {
		if _, err := variables(openWithKey(t, dsn, first), a.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("the old key's read = %v, want ErrDecrypt", err)
		}
	})
}

// openWithKey opens a store on an existing database with a master key
// installed.
func openWithKey(t *testing.T, dsn, key string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.UseSecretsKey(key); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	return st
}

// setVariable writes a variable of an organization, sealed under the key st seals with, as the releases that had
// variables did. No method writes one.
func setVariable(t *testing.T, st *store.Store, orgID, name, value string) {
	t.Helper()
	sealed, err := st.Seal(orgID, value)
	if err != nil {
		t.Fatalf("seal %s: %v", name, err)
	}
	err = st.Exec(context.Background(), `INSERT INTO variables (id, org_id, scope, scope_id, name, value_ciphertext,
		secret, build_time, created_at, updated_at) VALUES (substr(md5($1 || $2), 1, 8), $1, 'organization', '', $2, $3, false,
		false, now(), now()) ON CONFLICT (org_id, scope, scope_id, name) DO UPDATE SET value_ciphertext = $3`,
		orgID, name, sealed)
	if err != nil {
		t.Fatalf("store %s: %v", name, err)
	}
}

// variables opens every variable of an organization with st's key, by name.
func variables(st *store.Store, orgID string) (map[string]string, error) {
	ctx := context.Background()
	const of = ` FROM variables WHERE org_id = $1`
	n, err := st.Count(ctx, `SELECT count(*)`+of, orgID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, n)
	for i := range n {
		sealed, err := st.Bytes(ctx, `SELECT value_ciphertext`+of+` ORDER BY id OFFSET $2 LIMIT 1`, orgID, i)
		if err != nil {
			return nil, err
		}
		name, err := st.Bytes(ctx, `SELECT convert_to(name, 'UTF8')`+of+` ORDER BY id OFFSET $2 LIMIT 1`, orgID, i)
		if err != nil {
			return nil, err
		}
		if out[string(name)], err = st.OpenSealed(orgID, sealed); err != nil {
			return nil, err
		}
	}
	return out, nil
}
