package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeCloudProvider is a minimal, in-memory stand-in for a real provider,
// giving this package's tests a create/get/delete/options cycle with no
// network at all.
type fakeCloudProvider struct {
	servers   map[string]cloud.Server
	nextID    int
	createErr error
	rebooted  []string // provider ids RebootServer was called with
	rebootErr error
}

func (f *fakeCloudProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	if f.createErr != nil {
		return cloud.Server{}, f.createErr
	}
	f.nextID++
	s := cloud.Server{ID: "srv-" + strconv.Itoa(f.nextID), Name: req.Name, Status: "running", IPv4: "203.0.113.10"}
	f.servers[s.ID] = s
	return s, nil
}

func (f *fakeCloudProvider) GetServer(_ context.Context, id string) (cloud.Server, error) {
	s, ok := f.servers[id]
	if !ok {
		return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	return s, nil
}

func (f *fakeCloudProvider) DeleteServer(_ context.Context, id string) error {
	delete(f.servers, id)
	return nil
}

// RebootServer records the provider id it was asked to reboot.
func (f *fakeCloudProvider) RebootServer(_ context.Context, id string) error {
	f.rebooted = append(f.rebooted, id)
	return f.rebootErr
}

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}},
		[]cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
}

// cloudTestHub is a running API server configured to provision, over the
// fake provider above: newTestHub's own server has no public URL and would
// refuse every provision call.
type cloudTestHub struct {
	*testHub
	provider *fakeCloudProvider
}

func newCloudTestHub(t *testing.T) *cloudTestHub {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	installSecretsKey(t, st)

	provider := &fakeCloudProvider{servers: map[string]cloud.Server{}}
	svc := hub.New(st, hub.Config{
		CommandTimeout: 300 * time.Millisecond,
		LogsTimeout:    300 * time.Millisecond,
		PublicURL:      "https://hub.example.com",
		InstallerURL:   "https://hub.example.com/install.sh",
		CloudProviders: func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil },
	}, nil)

	ctx := context.Background()
	_, readSecret, err := org.CreateToken(ctx, "reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(reader): %v", err)
	}
	_, actSecret, err := org.CreateToken(ctx, "actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(actor): %v", err)
	}

	server := httptest.NewServer(New(svc, testVersion, nil))
	t.Cleanup(server.Close)

	return &cloudTestHub{
		testHub: &testHub{
			t: t, server: server, st: st, svc: svc, org: org, orgID: orgID,
			readToken: readSecret, actToken: actSecret,
		},
		provider: provider,
	}
}

func TestCloudCredentialLifecycle(t *testing.T) {
	h := newCloudTestHub(t)

	createResp := h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	})
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, body(t, createResp))
	}
	created := decode[model.CloudCredential](t, createResp)
	if created.Provider != model.Hetzner || created.Name != "prod" {
		t.Fatalf("created = %+v", created)
	}

	t.Run("never returns the token", func(t *testing.T) {
		raw := body(t, h.do("GET", "/api/cloud/credentials", h.actToken, nil))
		if strings.Contains(raw, "sk-secret") {
			t.Fatalf("credential list leaked the token: %s", raw)
		}
	})

	t.Run("options reads the fake provider's list", func(t *testing.T) {
		optsResp := h.do("GET", "/api/cloud/credentials/"+created.ID+"/options", h.actToken, nil)
		if optsResp.StatusCode != http.StatusOK {
			t.Fatalf("options: status = %d, body = %s", optsResp.StatusCode, body(t, optsResp))
		}
		opts := decode[cloudOptionsResponse](t, optsResp)
		if len(opts.Regions) != 1 || opts.Regions[0].ID != "fsn1" {
			t.Fatalf("options = %+v", opts)
		}
	})

	delResp := h.do("DELETE", "/api/cloud/credentials/"+created.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	list := decode[[]model.CloudCredential](t, h.do("GET", "/api/cloud/credentials", h.actToken, nil))
	if len(list) != 0 {
		t.Fatalf("list after delete = %+v, want none", list)
	}
}

func (h *cloudTestHub) addServer(t *testing.T, cred model.CloudCredential) model.CloudServer {
	t.Helper()
	server, err := h.org.AddCloudServer(t.Context(), model.CloudServer{
		CredentialID: cred.ID, Provider: cred.Provider, ProviderID: "srv-1", Name: "web-1",
		Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	return server
}

func TestCloudServersAreRead(t *testing.T) {
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))
	server := h.addServer(t, cred)
	if got := decode[model.CloudServer](t, h.do("GET", "/api/cloud/servers/"+server.ID, h.readToken, nil)); got.ID != server.ID {
		t.Errorf("get = %+v, want id %q", got, server.ID)
	}
	list := decode[[]model.CloudServer](t, h.do("GET", "/api/cloud/servers", h.readToken, nil))
	if len(list) != 1 || list[0].ID != server.ID {
		t.Errorf("list = %+v, want the one server", list)
	}
}

// TestCloudRequiresActScope covers every write this file adds: a read-only
// token is refused before anything is created, exactly as every other
// act-scoped endpoint refuses one.
func TestCloudRequiresActScope(t *testing.T) {
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))
	server := h.addServer(t, cred)

	tests := []struct {
		name, method, path string
		body               any
	}{
		{"create credential", "POST", "/api/cloud/credentials", map[string]string{"provider": "hetzner", "name": "x", "token": "y"}},
		{"delete credential", "DELETE", "/api/cloud/credentials/" + cred.ID, nil},
		{"create server", "POST", "/api/cloud/servers", map[string]string{"credential": cred.ID, "name": "x", "region": "r", "size": "s", "image": "i"}},
		{"delete server", "DELETE", "/api/cloud/servers/" + server.ID, nil},
		{"reboot server", "POST", "/api/cloud/servers/" + server.ID + "/reboot", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, h.readToken, tt.body)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusForbidden, body(t, resp))
			}
		})
	}
	if len(h.provider.rebooted) != 0 {
		t.Errorf("a read-only token's reboot reached the provider: %v", h.provider.rebooted)
	}
}

// TestCloudCrossOrganizationIsNotFound is the tenancy wall for the new
// endpoints: a token from another organization gets 404, never 403, for a
// credential or a server it does not hold.
func TestCloudCrossOrganizationIsNotFound(t *testing.T) {
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))
	server := h.addServer(t, cred)

	otherOrg, err := h.st.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	_, otherToken, err := h.st.Org(otherOrg.ID).CreateToken(context.Background(), "b-actor",
		[]model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	tests := []struct {
		name, method, path string
	}{
		{"get credential", "GET", "/api/cloud/credentials/" + cred.ID + "/options"},
		{"delete credential", "DELETE", "/api/cloud/credentials/" + cred.ID},
		{"get server", "GET", "/api/cloud/servers/" + server.ID},
		{"delete server", "DELETE", "/api/cloud/servers/" + server.ID},
		{"reboot server", "POST", "/api/cloud/servers/" + server.ID + "/reboot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, otherToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}

	t.Run("lists are empty, not the other organization's", func(t *testing.T) {
		creds := decode[[]model.CloudCredential](t, h.do("GET", "/api/cloud/credentials", otherToken, nil))
		if len(creds) != 0 {
			t.Fatalf("credentials = %+v, want none visible to the other organization", creds)
		}
		servers := decode[[]model.CloudServer](t, h.do("GET", "/api/cloud/servers", otherToken, nil))
		if len(servers) != 0 {
			t.Fatalf("servers = %+v, want none visible to the other organization", servers)
		}
	})
}

// TestCloudEmptyListsAreNotNull is TestEmptyListsAreNotNull's counterpart
// for the two list endpoints this file adds.
func TestCloudEmptyListsAreNotNull(t *testing.T) {
	h := newCloudTestHub(t)
	for _, path := range []string{"/api/cloud/credentials", "/api/cloud/servers"} {
		t.Run(path, func(t *testing.T) {
			b := body(t, h.do("GET", path, h.readToken, nil))
			if !strings.HasPrefix(strings.TrimSpace(b), "[") {
				t.Fatalf("body = %q, want it to start with [", b)
			}
		})
	}
}
