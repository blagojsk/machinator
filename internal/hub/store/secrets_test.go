package store_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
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
	set(t, st.Org(a.ID), model.Variable{Scope: model.OrganizationScope, Name: "TOKEN", Value: "s3cret"})

	t.Run("round trip", func(t *testing.T) {
		vars, err := st.Org(a.ID).ListVariables(ctx, store.VariableFilter{})
		if err != nil {
			t.Fatalf("ListVariables: %v", err)
		}
		if len(vars) != 1 || vars[0].Value != "s3cret" {
			t.Fatalf("read back %+v, want one variable holding s3cret", vars)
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
		_, err := st.Org(b.ID).ListVariables(ctx, store.VariableFilter{})
		if !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("another organization's read = %v, want ErrDecrypt", err)
		}
	})

	t.Run("wrong key does not open", func(t *testing.T) {
		other := openWithKey(t, dsn, randomKey(t))
		_, err := other.Org(a.ID).ListVariables(ctx, store.VariableFilter{})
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
		if _, err := none.Org(a.ID).ListVariables(ctx, store.VariableFilter{}); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("ListVariables with no key = %v, want ErrNoSecretsKey", err)
		}
		set := model.Variable{Scope: model.OrganizationScope, Name: "X", Value: "y"}
		if _, err := none.Org(a.ID).SetVariable(ctx, set); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("SetVariable with no key = %v, want ErrNoSecretsKey", err)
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
	set(t, st.Org(a.ID), model.Variable{Scope: model.OrganizationScope, Name: "ONE", Value: "1"})
	set(t, st.Org(a.ID), model.Variable{Scope: model.OrganizationScope, Name: "TWO", Value: "2", Secret: true})
	set(t, st.Org(b.ID), model.Variable{Scope: model.OrganizationScope, Name: "THREE", Value: "3"})
	if _, err := st.Org(a.ID).AddCloudCredential(ctx, model.Hetzner, "prod", "hetzner-secret-token"); err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	if _, err := st.Org(a.ID).AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA ci"); err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}
	if _, err := st.Org(a.ID).AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{AccountID: "acct-1", ZoneID: "zone-1", APIToken: cloudflareAPIToken},
		"", ""); err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}

	rotation, err := st.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	counts := rotation.Organizations
	byOrgVars, byOrgCreds, byOrgSources, byOrgTunnels := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	for _, c := range counts {
		byOrgVars[c.OrgID] = c.Variables
		byOrgCreds[c.OrgID] = c.CloudCredentials
		byOrgSources[c.OrgID] = c.GitSources
		byOrgTunnels[c.OrgID] = c.TunnelCredentials
	}
	if byOrgVars[a.ID] != 2 || byOrgVars[b.ID] != 1 {
		t.Errorf("variable counts %+v, want 2 for a and 1 for b", byOrgVars)
	}
	if byOrgCreds[a.ID] != 1 || byOrgCreds[b.ID] != 0 {
		t.Errorf("cloud credential counts %+v, want 1 for a and 0 for b", byOrgCreds)
	}
	if byOrgSources[a.ID] != 1 || byOrgSources[b.ID] != 0 {
		t.Errorf("git source counts %+v, want 1 for a and 0 for b", byOrgSources)
	}
	if byOrgTunnels[a.ID] != 1 || byOrgTunnels[b.ID] != 0 {
		t.Errorf("tunnel credential counts %+v, want 1 for a and 0 for b", byOrgTunnels)
	}

	t.Run("new key opens", func(t *testing.T) {
		fresh := openWithKey(t, dsn, second)
		vars, err := fresh.Org(a.ID).ListVariables(ctx, store.VariableFilter{})
		if err != nil {
			t.Fatalf("ListVariables: %v", err)
		}
		if len(vars) != 2 {
			t.Fatalf("read back %d variables, want 2", len(vars))
		}
		// ONE sorts before TWO, and a secret still reads as redacted after a
		// rotation: rotation changes the key, never what may be shown.
		if vars[0].Value != "1" {
			t.Errorf("ONE = %q, want 1", vars[0].Value)
		}
		if vars[1].Value != model.Redacted {
			t.Errorf("TWO = %q, want %q", vars[1].Value, model.Redacted)
		}

		creds, err := fresh.Org(a.ID).ListCloudCredentials(ctx)
		if err != nil {
			t.Fatalf("ListCloudCredentials: %v", err)
		}
		if len(creds) != 1 {
			t.Fatalf("read back %d cloud credentials, want 1", len(creds))
		}
		_, token, err := fresh.Org(a.ID).CloudCredentialToken(ctx, creds[0].ID)
		if err != nil {
			t.Fatalf("CloudCredentialToken under the new key: %v", err)
		}
		if token != "hetzner-secret-token" {
			t.Errorf("token = %q, want the original", token)
		}

		sources, err := fresh.Org(a.ID).ListGitSources(ctx)
		if err != nil {
			t.Fatalf("ListGitSources: %v", err)
		}
		if len(sources) != 1 {
			t.Fatalf("read back %d git sources, want 1", len(sources))
		}
		config, err := fresh.Org(a.ID).GitSourceConfig(ctx, sources[0].ID)
		if err != nil {
			t.Fatalf("GitSourceConfig under the new key: %v", err)
		}
		if config.PrivateKey != fakePrivateKey {
			t.Errorf("private key = %q, want the original", config.PrivateKey)
		}

		tunnels, err := fresh.Org(a.ID).ListTunnelCredentials(ctx)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if len(tunnels) != 1 {
			t.Fatalf("read back %d tunnel credentials, want 1", len(tunnels))
		}
		tunnelConfig, err := fresh.Org(a.ID).TunnelCredentialConfig(ctx, tunnels[0].ID)
		if err != nil {
			t.Fatalf("TunnelCredentialConfig under the new key: %v", err)
		}
		if tunnelConfig.APIToken != cloudflareAPIToken {
			t.Errorf("api token = %q, want the original", tunnelConfig.APIToken)
		}
	})

	t.Run("old key does not", func(t *testing.T) {
		stale := openWithKey(t, dsn, first)
		_, err := stale.Org(a.ID).ListVariables(ctx, store.VariableFilter{})
		if !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("the old key's read = %v, want ErrDecrypt", err)
		}
		creds, err := stale.Org(a.ID).ListCloudCredentials(ctx)
		if err != nil {
			t.Fatalf("ListCloudCredentials: %v", err)
		}
		if _, _, err := stale.Org(a.ID).CloudCredentialToken(ctx, creds[0].ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("the old key's cloud credential read = %v, want ErrDecrypt", err)
		}

		sources, err := stale.Org(a.ID).ListGitSources(ctx)
		if err != nil {
			t.Fatalf("ListGitSources: %v", err)
		}
		if _, err := stale.Org(a.ID).GitSourceConfig(ctx, sources[0].ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("the old key's git source read = %v, want ErrDecrypt", err)
		}

		tunnels, err := stale.Org(a.ID).ListTunnelCredentials(ctx)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if _, err := stale.Org(a.ID).TunnelCredentialConfig(ctx, tunnels[0].ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("the old key's tunnel credential read = %v, want ErrDecrypt", err)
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

// set writes one variable and fails the test if it could not.
func set(t *testing.T, org *store.OrgStore, v model.Variable) model.Variable {
	t.Helper()
	stored, err := org.SetVariable(context.Background(), v)
	if err != nil {
		t.Fatalf("SetVariable(%s): %v", v.Name, err)
	}
	return stored
}
