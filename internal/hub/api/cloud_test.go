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

func TestCloudServerLifecycle(t *testing.T) {
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))

	createResp := h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	})
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, body(t, createResp))
	}
	created := decode[model.CloudServer](t, createResp)
	if created.Status != model.CloudServerCreating {
		t.Fatalf("created = %+v, want status creating", created)
	}

	getResp := h.do("GET", "/api/cloud/servers/"+created.ID, h.actToken, nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d, body = %s", getResp.StatusCode, body(t, getResp))
	}
	if got := decode[model.CloudServer](t, getResp); got.ID != created.ID {
		t.Fatalf("get = %+v, want id %q", got, created.ID)
	}

	list := decode[[]model.CloudServer](t, h.do("GET", "/api/cloud/servers", h.actToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}

	delResp := h.do("DELETE", "/api/cloud/servers/"+created.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", delResp.StatusCode, http.StatusNoContent, body(t, delResp))
	}
	delResp.Body.Close()

	after := decode[model.CloudServer](t, h.do("GET", "/api/cloud/servers/"+created.ID, h.actToken, nil))
	if after.Status != model.CloudServerDeleted {
		t.Fatalf("after delete = %+v, want status deleted", after)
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
	server := decode[model.CloudServer](t, h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	}))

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

// TestProvisionRefusedWithoutPublicURL drives a plain newTestHub, which
// builds its Service with no PublicURL configured, and checks that
// provisioning answers a clear error rather than creating anything.
func TestProvisionRefusedWithoutPublicURL(t *testing.T) {
	h := newTestHub(t)
	resp := h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": "does-not-matter", "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	})
	defer resp.Body.Close()
	msg := errorMessage(t, resp)
	if !strings.Contains(msg, "MACHINATOR_HUB_PUBLIC_URL") && !strings.Contains(msg, "public-url") {
		t.Fatalf("error = %q, want it to name the missing public URL", msg)
	}
}

// TestProvisionServerAnswers502ForAProviderOutage covers writeMappedError's
// own case for a cloud.Error the provider answered with a rate limit or a
// server failure: the caller's input was fine, so this must never be told
// as the 400 every other rejected provision call gets.
func TestProvisionServerAnswers502ForAProviderOutage(t *testing.T) {
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))
	h.provider.createErr = &cloud.Error{Provider: "hetzner", Status: http.StatusServiceUnavailable, Message: "server unavailable"}

	resp := h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadGateway, body(t, resp))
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
	server := decode[model.CloudServer](t, h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	}))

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

// placedHub is a cloud hub with a credential and two projects, shop and billing.
func placedHub(t *testing.T) (*cloudTestHub, model.CloudCredential, model.Project, model.Project) {
	t.Helper()
	h := newCloudTestHub(t)
	cred := decode[model.CloudCredential](t, h.do("POST", "/api/cloud/credentials", h.actToken, map[string]string{
		"provider": "hetzner", "name": "prod", "token": "sk-secret",
	}))
	shop, err := h.org.AddProject(context.Background(), "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	billing, err := h.org.AddProject(context.Background(), "billing", "")
	if err != nil {
		t.Fatal(err)
	}
	return h, cred, shop, billing
}

func environmentOf(t *testing.T, h *cloudTestHub, project model.Project, name string) model.Environment {
	t.Helper()
	envs, err := h.org.ListEnvironments(context.Background(), project.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no environment %q in %s", name, project.Name)
	return model.Environment{}
}

func TestProvisionServerPlacement(t *testing.T) {
	h, cred, shop, billing := placedHub(t)
	prod := environmentOf(t, h, shop, "production")
	billingProd := environmentOf(t, h, billing, "production")
	other, err := h.st.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := h.st.Org(other.ID).AddProject(context.Background(), "theirs", "")
	if err != nil {
		t.Fatal(err)
	}
	provision := func(name string, extra map[string]string) *http.Response {
		req := map[string]string{
			"credential": cred.ID, "name": name, "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
		}
		for k, v := range extra {
			req[k] = v
		}
		return h.do("POST", "/api/cloud/servers", h.actToken, req)
	}

	tests := []struct {
		name       string
		extra      map[string]string
		status     int
		wantError  string
		project    string
		wantEnvIDs string
	}{
		{"unplaced", nil, http.StatusCreated, "", "", ""},
		{"a project and an environment, by name", map[string]string{"project": "shop", "environment": "production"},
			http.StatusCreated, "", shop.ID, prod.ID},
		{"a project alone, by id", map[string]string{"project": shop.ID}, http.StatusCreated, "", shop.ID, ""},
		{"an environment alone", map[string]string{"environment": "production"},
			http.StatusBadRequest, "an environment needs its project", "", ""},
		{"another organization's project", map[string]string{"project": foreign.ID},
			http.StatusNotFound, "not found", "", ""},
		{"an environment of another project", map[string]string{"project": "shop", "environment": billingProd.ID},
			http.StatusNotFound, "not found", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hostsBefore, _ := h.org.ListHosts(context.Background())
			resp := provision("web-"+strings.ReplaceAll(tt.name, " ", "-"), tt.extra)
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tt.status, body(t, resp))
			}
			if tt.wantError != "" {
				if msg := errorMessage(t, resp); msg != tt.wantError {
					t.Errorf("error = %q, want %q", msg, tt.wantError)
				}
				hostsAfter, _ := h.org.ListHosts(context.Background())
				if len(hostsAfter) != len(hostsBefore) {
					t.Error("a refused provision created a host")
				}
				return
			}
			created := decode[model.CloudServer](t, resp)
			if created.ProjectID != tt.project || created.EnvironmentID != tt.wantEnvIDs {
				t.Errorf("answered %q/%q, want %q/%q", created.ProjectID, created.EnvironmentID, tt.project, tt.wantEnvIDs)
			}
			got := decode[model.CloudServer](t, h.do("GET", "/api/cloud/servers/"+created.ID, h.actToken, nil))
			if got.ProjectID != tt.project || got.EnvironmentID != tt.wantEnvIDs {
				t.Errorf("GET answered %q/%q, want %q/%q", got.ProjectID, got.EnvironmentID, tt.project, tt.wantEnvIDs)
			}
		})
	}

	t.Run("every read carries both keys, empty for an unplaced server", func(t *testing.T) {
		raw := body(t, h.do("GET", "/api/cloud/servers", h.actToken, nil))
		for _, key := range []string{`"project_id":""`, `"environment_id":""`} {
			if !strings.Contains(raw, key) {
				t.Errorf("list %s lacks %s", raw, key)
			}
		}
	})
}

func TestRebootCloudServer(t *testing.T) {
	h, cred, _, _ := placedHub(t)
	ctx := context.Background()
	server := decode[model.CloudServer](t, h.do("POST", "/api/cloud/servers", h.actToken, map[string]string{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	}))

	t.Run("a server that is still creating answers 409 with its status", func(t *testing.T) {
		resp := h.do("POST", "/api/cloud/servers/"+server.ID+"/reboot", h.actToken, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		if msg := errorMessage(t, resp); msg != "cloud server web-1 is creating, not running" {
			t.Errorf("error = %q", msg)
		}
		if len(h.provider.rebooted) != 0 {
			t.Error("the provider was asked")
		}
	})

	if err := h.org.SetCloudServerStatus(ctx, server.ID, model.CloudServerRunning, "203.0.113.9"); err != nil {
		t.Fatal(err)
	}

	t.Run("a running server answers 202 with the server", func(t *testing.T) {
		resp := h.do("POST", "/api/cloud/servers/"+server.ID+"/reboot", h.actToken, nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		got := decode[model.CloudServer](t, resp)
		if got.ID != server.ID || got.Status != model.CloudServerRunning {
			t.Errorf("answered %+v", got)
		}
		if len(h.provider.rebooted) != 1 || h.provider.rebooted[0] != server.ProviderID {
			t.Errorf("provider reboots = %v, want [%s]", h.provider.rebooted, server.ProviderID)
		}
	})

	t.Run("a server found by name", func(t *testing.T) {
		resp := h.do("POST", "/api/cloud/servers/web-1/reboot", h.actToken, nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		resp.Body.Close()
	})

	t.Run("a provider outage answers 502", func(t *testing.T) {
		h.provider.rebootErr = &cloud.Error{Provider: "hetzner", Status: http.StatusServiceUnavailable, Message: "busy"}
		defer func() { h.provider.rebootErr = nil }()
		resp := h.do("POST", "/api/cloud/servers/"+server.ID+"/reboot", h.actToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", resp.StatusCode)
		}
	})

	t.Run("a server that does not exist answers 404", func(t *testing.T) {
		resp := h.do("POST", "/api/cloud/servers/nothing/reboot", h.actToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", resp.StatusCode)
		}
	})
}
