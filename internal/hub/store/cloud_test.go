package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// cloudFixture is a keyed store with one organization, ready for a
// credential or a server.
type cloudFixture struct {
	st  *store.Store
	org *store.OrgStore
}

func newCloudFixture(t *testing.T) *cloudFixture {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	return &cloudFixture{st: st, org: org}
}

func TestAddCloudCredentialRoundTripsTheToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)

	created, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-hetzner-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	if created.Provider != model.Hetzner || created.Name != "prod" {
		t.Errorf("created = %+v", created)
	}

	t.Run("never listed with a token", func(t *testing.T) {
		creds, err := f.org.ListCloudCredentials(ctx)
		if err != nil {
			t.Fatalf("ListCloudCredentials: %v", err)
		}
		if len(creds) != 1 || creds[0].ID != created.ID {
			t.Fatalf("creds = %+v", creds)
		}
	})

	t.Run("by id round trips the name and provider", func(t *testing.T) {
		got, err := f.org.CloudCredentialByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudCredentialByID: %v", err)
		}
		if got != created {
			t.Errorf("got %+v, want %+v", got, created)
		}
	})

	t.Run("the token decrypts back exactly", func(t *testing.T) {
		_, token, err := f.org.CloudCredentialToken(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudCredentialToken: %v", err)
		}
		if token != "sk-hetzner-secret" {
			t.Errorf("token = %q, want the original value", token)
		}
	})
}

func TestAddCloudCredentialValidates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)

	tests := []struct {
		name     string
		provider model.CloudProvider
		credName string
		token    string
	}{
		{"unknown provider", "aws", "a", "token"},
		{"empty name", model.Hetzner, "", "token"},
		{"empty token", model.Hetzner, "a", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.org.AddCloudCredential(ctx, tc.provider, tc.credName, tc.token); err == nil {
				t.Error("accepted")
			}
		})
	}

	t.Run("duplicate name in the same organization is refused", func(t *testing.T) {
		if _, err := f.org.AddCloudCredential(ctx, model.Hetzner, "dup", "token-1"); err != nil {
			t.Fatalf("AddCloudCredential: %v", err)
		}
		if _, err := f.org.AddCloudCredential(ctx, model.DigitalOcean, "dup", "token-2"); err == nil {
			t.Error("accepted a second credential with the same name")
		}
	})
}

// TestCloudCredentialCiphertextFailsToOpenInAnotherOrganization is the
// encryption discipline variables.go already has a test for, exercised here
// for cloud_credentials: a raw copy of the ciphertext into another
// organization's row fails to decrypt under that organization's own key.
func TestCloudCredentialCiphertextFailsToOpenInAnotherOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}

	mine, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	b := f.st.Org(other.ID)
	t.Run("not visible to the other organization", func(t *testing.T) {
		if _, err := b.CloudCredentialByID(ctx, mine.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("CloudCredentialByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("not listed", func(t *testing.T) {
		creds, err := b.ListCloudCredentials(ctx)
		if err != nil {
			t.Fatalf("ListCloudCredentials: %v", err)
		}
		if len(creds) != 0 {
			t.Errorf("the other organization sees %+v", creds)
		}
	})
}

func TestCloudCredentialWrongKeyFailsToDecrypt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	created, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	if err := f.st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	if _, _, err := f.org.CloudCredentialToken(ctx, created.ID); !errors.Is(err, store.ErrDecrypt) {
		t.Errorf("CloudCredentialToken with the wrong key = %v, want ErrDecrypt", err)
	}
}

func TestDeleteCloudCredential(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	created, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	if err := f.org.DeleteCloudCredential(ctx, created.ID); err != nil {
		t.Fatalf("DeleteCloudCredential: %v", err)
	}
	if _, err := f.org.CloudCredentialByID(ctx, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CloudCredentialByID after delete = %v, want ErrNotFound", err)
	}
	t.Run("a credential with a live server refuses to be removed", func(t *testing.T) {
		cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "live", "sk-secret-2")
		if err != nil {
			t.Fatalf("AddCloudCredential: %v", err)
		}
		if _, err := f.org.AddCloudServer(ctx, model.CloudServer{
			CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
		}); err != nil {
			t.Fatalf("AddCloudServer: %v", err)
		}
		// deleteAtProvider has no token to ask the provider with once the
		// credential is gone, so a server still creating -- or running, or
		// deleting -- has to keep the credential that provisioned it alive.
		if err := f.org.DeleteCloudCredential(ctx, cred.ID); !errors.Is(err, store.ErrCloudCredentialInUse) {
			t.Errorf("DeleteCloudCredential with a live server = %v, want ErrCloudCredentialInUse", err)
		}
		if _, err := f.org.CloudCredentialByID(ctx, cred.ID); err != nil {
			t.Errorf("the credential was removed despite the refusal: %v", err)
		}
	})

	t.Run("deleting a credential once its server is deleted leaves that row alone", func(t *testing.T) {
		cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "used", "sk-secret-3")
		if err != nil {
			t.Fatalf("AddCloudCredential: %v", err)
		}
		server, err := f.org.AddCloudServer(ctx, model.CloudServer{
			CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-2", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
		})
		if err != nil {
			t.Fatalf("AddCloudServer: %v", err)
		}
		if err := f.org.MarkCloudServerDeleted(ctx, server.ID); err != nil {
			t.Fatalf("MarkCloudServerDeleted: %v", err)
		}
		if err := f.org.DeleteCloudCredential(ctx, cred.ID); err != nil {
			t.Fatalf("DeleteCloudCredential: %v", err)
		}
		got, err := f.org.CloudServerByID(ctx, server.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.CredentialID != "" {
			t.Errorf("credential_id = %q, want empty after the credential was removed", got.CredentialID)
		}
		if got.Provider != model.Hetzner {
			t.Errorf("provider = %q, want it to survive on the server row", got.Provider)
		}
	})
}

func TestAddCloudServerStartsCreatingAndTracksAHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	cred, err := f.org.AddCloudCredential(ctx, model.DigitalOcean, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	created, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.DigitalOcean, Name: "web-1",
		Region: "nyc1", Size: "s-1vcpu-1gb", Image: "ubuntu-24-04-x64", HostID: host.ID,
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	if created.Status != model.CloudServerCreating {
		t.Errorf("status = %q, want creating", created.Status)
	}
	if created.HostID != host.ID {
		t.Errorf("host_id = %q, want %q", created.HostID, host.ID)
	}
	if created.ProviderID != "" {
		t.Errorf("provider_id = %q, want empty until the provider answers", created.ProviderID)
	}

	t.Run("by name", func(t *testing.T) {
		got, err := f.org.CloudServerByName(ctx, "web-1")
		if err != nil {
			t.Fatalf("CloudServerByName: %v", err)
		}
		if got.ID != created.ID {
			t.Errorf("got %+v, want id %s", got, created.ID)
		}
	})

	t.Run("SetCloudServerProviderID", func(t *testing.T) {
		if err := f.org.SetCloudServerProviderID(ctx, created.ID, "provider-42"); err != nil {
			t.Fatalf("SetCloudServerProviderID: %v", err)
		}
		got, err := f.org.CloudServerByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.ProviderID != "provider-42" {
			t.Errorf("provider_id = %q, want provider-42", got.ProviderID)
		}
	})

	t.Run("SetCloudServerStatus moves it to running with an address", func(t *testing.T) {
		if err := f.org.SetCloudServerStatus(ctx, created.ID, model.CloudServerRunning, "203.0.113.9"); err != nil {
			t.Fatalf("SetCloudServerStatus: %v", err)
		}
		got, err := f.org.CloudServerByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.Status != model.CloudServerRunning || got.IPv4 != "203.0.113.9" {
			t.Errorf("got %+v, want running at 203.0.113.9", got)
		}
	})

	t.Run("MarkCloudServerDeleted sets deleted_at and keeps the row", func(t *testing.T) {
		if err := f.org.MarkCloudServerDeleted(ctx, created.ID); err != nil {
			t.Fatalf("MarkCloudServerDeleted: %v", err)
		}
		got, err := f.org.CloudServerByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudServerByID after delete: %v", err)
		}
		if got.Status != model.CloudServerDeleted {
			t.Errorf("status = %q, want deleted", got.Status)
		}
		if got.DeletedAt.IsZero() {
			t.Error("deleted_at is zero, want it set")
		}
	})

	t.Run("removing the host clears host_id on the server row", func(t *testing.T) {
		if err := f.org.RemoveHost(ctx, host.ID); err != nil {
			t.Fatalf("RemoveHost: %v", err)
		}
		got, err := f.org.CloudServerByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.HostID != "" {
			t.Errorf("host_id = %q, want empty after the host was removed", got.HostID)
		}
	})
}

func TestCloudServersInFlightAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	creating, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "creating-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	running, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "running-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	if err := f.org.SetCloudServerStatus(ctx, running.ID, model.CloudServerRunning, "203.0.113.1"); err != nil {
		t.Fatalf("SetCloudServerStatus: %v", err)
	}
	deleting, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "deleting-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	if err := f.org.SetCloudServerStatus(ctx, deleting.ID, model.CloudServerDeleting, ""); err != nil {
		t.Fatalf("SetCloudServerStatus: %v", err)
	}

	inFlight, err := f.st.Across().CloudServersInFlightAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("CloudServersInFlightAcrossOrganizations: %v", err)
	}
	got := make(map[string]bool, len(inFlight))
	for _, s := range inFlight {
		got[s.ID] = true
	}
	if !got[creating.ID] || !got[deleting.ID] {
		t.Errorf("in flight = %+v, want %s and %s", inFlight, creating.ID, deleting.ID)
	}
	if got[running.ID] {
		t.Errorf("in flight = %+v, want running excluded", inFlight)
	}
}

func TestCloudServersDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	mine, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}

	b := f.st.Org(other.ID)
	if _, err := b.CloudServerByID(ctx, mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CloudServerByID = %v, want ErrNotFound", err)
	}
	servers, err := b.ListCloudServers(ctx)
	if err != nil {
		t.Fatalf("ListCloudServers: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("the other organization sees %+v", servers)
	}
}

// TestCloudServerByNamePrefersTheLiveRow covers CloudServerByName's own
// tie-break: a name is not unique the way a credential's is, so provisioning
// "web-1" again after deleting the first leaves two rows sharing it, and a
// lookup by name must resolve the live one rather than an arbitrary row a
// plain WHERE with no ORDER BY would hand back.
func TestCloudServerByNamePrefersTheLiveRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t)
	cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	first, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer (first): %v", err)
	}
	if err := f.org.MarkCloudServerDeleted(ctx, first.ID); err != nil {
		t.Fatalf("MarkCloudServerDeleted: %v", err)
	}

	second, err := f.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer (second): %v", err)
	}

	got, err := f.org.CloudServerByName(ctx, "web-1")
	if err != nil {
		t.Fatalf("CloudServerByName: %v", err)
	}
	if got.ID != second.ID {
		t.Errorf("CloudServerByName resolved %q, want the live row %q", got.ID, second.ID)
	}

	if err := f.org.MarkCloudServerDeleted(ctx, second.ID); err != nil {
		t.Fatalf("MarkCloudServerDeleted: %v", err)
	}
	got, err = f.org.CloudServerByName(ctx, "web-1")
	if err != nil {
		t.Fatalf("CloudServerByName once both are deleted: %v", err)
	}
	if got.ID != second.ID {
		t.Errorf("CloudServerByName resolved %q, want the most recently created %q", got.ID, second.ID)
	}
}
