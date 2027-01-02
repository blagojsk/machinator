package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeTunnelProvider is a minimal, in-memory stand-in for Cloudflare's own
// API, giving this package's tests a create/configure/delete cycle with no
// network at all -- the tunnel package's own counterpart to cloud_test.go's
// fakeCloudProvider.
//
// CreateTunnel, SetIngress and SetDNS are called from the request goroutine,
// inside AttachTunnel, before the handler answers. TunnelToken is called
// again later, from the detached goroutine the attach also starts to send
// the host its connector token; DeleteDNS and DeleteTunnel are called from
// DetachTunnel's own request goroutine. The mutex is what makes reading the
// counts safe no matter which of those has run by the time a test looks.
type fakeTunnelProvider struct {
	mu      sync.Mutex
	nextID  int
	tunnels map[string]tunnel.Tunnel
	calls   tunnelProviderCalls
}

// tunnelProviderCalls is how many times each of fakeTunnelProvider's methods
// has been called, a snapshot at a time of the caller's choosing.
type tunnelProviderCalls struct {
	Created, Ingress, DNS, DeletedDNS, DeletedTunnel int
}

func (f *fakeTunnelProvider) CreateTunnel(_ context.Context, name string) (tunnel.Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.calls.Created++
	id := "tun-" + strconv.Itoa(f.nextID)
	t := tunnel.Tunnel{ID: id, Name: name, Token: "token-" + id}
	if f.tunnels == nil {
		f.tunnels = map[string]tunnel.Tunnel{}
	}
	f.tunnels[id] = t
	return t, nil
}

func (f *fakeTunnelProvider) TunnelToken(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tunnels[id]
	if !ok {
		return "", &tunnel.Error{Provider: "fake", Status: http.StatusNotFound, Message: "unknown tunnel"}
	}
	return t.Token, nil
}

func (f *fakeTunnelProvider) SetIngress(_ context.Context, _ string, _ []tunnel.Ingress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls.Ingress++
	return nil
}

func (f *fakeTunnelProvider) SetDNS(_ context.Context, _ string, _ []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls.DNS++
	return nil
}

func (f *fakeTunnelProvider) DeleteDNS(_ context.Context, _ []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls.DeletedDNS++
	return nil
}

func (f *fakeTunnelProvider) DeleteTunnel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls.DeletedTunnel++
	delete(f.tunnels, id)
	return nil
}

// tunnelsTestHub is a running API server wired to the fake provider above:
// newTestHub's own server has no TunnelProviders configured and would reach
// a real Cloudflare account for every attach.
type tunnelsTestHub struct {
	*testHub
	provider *fakeTunnelProvider
}

// newTunnelsTestHub builds on newTestHub -- the same host, the same second
// organization, the same read and act tokens -- with TunnelProviders wired to
// a fresh fakeTunnelProvider and a secrets key installed, which every
// tunnel credential needs to seal its account token or its relay private key.
func newTunnelsTestHub(t *testing.T) *tunnelsTestHub {
	t.Helper()
	provider := &fakeTunnelProvider{}
	h := newTestHub(t, func(c *hub.Config) {
		c.TunnelProviders = func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
			return provider, nil
		}
	})
	installSecretsKey(t, h.st)
	return &tunnelsTestHub{testHub: h, provider: provider}
}

// cloudflareCredentialBody is the request body every test that adds a
// working Cloudflare credential sends, with the name overridden per call
// since a name is unique inside the organization.
func cloudflareCredentialBody(name string) map[string]string {
	return map[string]string{
		"provider": "cloudflare", "name": name,
		"account_id": "acct-1", "zone_id": "zone-1", "token": "cf-secret-token",
	}
}

// TestTunnelCredentialLifecycle drives create, list and delete for a
// Cloudflare credential: the created record and the list both carry the
// fields a caller may see, never the account id, the zone id or the token,
// and delete works by id and by name.
func TestTunnelCredentialLifecycle(t *testing.T) {
	h := newTunnelsTestHub(t)

	empty := body(t, h.do("GET", "/api/tunnel-credentials", h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("credentials before any = %s, want []", empty)
	}

	createResp := h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-a"))
	raw := body(t, createResp)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, raw)
	}
	if strings.Contains(raw, "acct-1") || strings.Contains(raw, "zone-1") || strings.Contains(raw, "cf-secret-token") {
		t.Fatalf("created credential leaked a sealed field: %s", raw)
	}
	var created model.TunnelCredential
	if err := json.Unmarshal([]byte(raw), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.Provider != model.CloudflareTunnel || created.Name != "cf-a" {
		t.Fatalf("created = %+v", created)
	}

	second := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-b")))

	t.Run("list carries both and leaks neither secret", func(t *testing.T) {
		listRaw := body(t, h.do("GET", "/api/tunnel-credentials", h.readToken, nil))
		if strings.Contains(listRaw, "acct-1") || strings.Contains(listRaw, "cf-secret-token") {
			t.Fatalf("credential list leaked a sealed field: %s", listRaw)
		}
		var list []model.TunnelCredential
		if err := json.Unmarshal([]byte(listRaw), &list); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("list = %+v, want 2", list)
		}
	})

	delByID := h.do("DELETE", "/api/tunnel-credentials/"+created.ID, h.actToken, nil)
	if delByID.StatusCode != http.StatusNoContent {
		t.Fatalf("delete by id: status = %d, want %d, body = %s", delByID.StatusCode, http.StatusNoContent, body(t, delByID))
	}
	delByID.Body.Close()

	delByName := h.do("DELETE", "/api/tunnel-credentials/"+second.Name, h.actToken, nil)
	if delByName.StatusCode != http.StatusNoContent {
		t.Fatalf("delete by name: status = %d, want %d, body = %s",
			delByName.StatusCode, http.StatusNoContent, body(t, delByName))
	}
	delByName.Body.Close()

	list := decode[[]model.TunnelCredential](t, h.do("GET", "/api/tunnel-credentials", h.readToken, nil))
	if len(list) != 0 {
		t.Fatalf("list after deleting both = %+v, want none", list)
	}
}

// TestTunnelCredentialValidation checks that a body missing any required
// field, or naming the relay provider, is refused before anything is
// stored: a relay credential is never added by hand, only generated by
// attaching one.
func TestTunnelCredentialValidation(t *testing.T) {
	h := newTunnelsTestHub(t)

	tests := []struct {
		name string
		body map[string]string
	}{
		{"missing provider", map[string]string{"name": "x", "account_id": "a", "zone_id": "z", "token": "t"}},
		{"missing name", map[string]string{"provider": "cloudflare", "account_id": "a", "zone_id": "z", "token": "t"}},
		{"missing account_id", map[string]string{"provider": "cloudflare", "name": "x", "zone_id": "z", "token": "t"}},
		{"missing zone_id", map[string]string{"provider": "cloudflare", "name": "x", "account_id": "a", "token": "t"}},
		{"missing token", map[string]string{"provider": "cloudflare", "name": "x", "account_id": "a", "zone_id": "z"}},
		{"relay provider", map[string]string{"provider": "relay", "name": "x", "account_id": "a", "zone_id": "z", "token": "t"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/tunnel-credentials", h.actToken, tt.body)
			msg := errorMessage(t, resp)
			if resp.StatusCode < 400 || resp.StatusCode >= 500 {
				t.Fatalf("status = %d, want a 4xx, message = %q", resp.StatusCode, msg)
			}
			if msg == "" {
				t.Error("error message is empty")
			}
		})
	}

	list := decode[[]model.TunnelCredential](t, h.do("GET", "/api/tunnel-credentials", h.readToken, nil))
	if len(list) != 0 {
		t.Fatalf("credentials after every rejected create = %+v, want none stored", list)
	}
}

// TestDeleteTunnelCredentialInUse checks that removing a credential a host
// is still reached through is refused, and that it succeeds once the host
// is detached.
func TestDeleteTunnelCredentialInUse(t *testing.T) {
	h := newTunnelsTestHub(t)
	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-inuse")))

	if err := h.org.SetHostTunnel(t.Context(), h.host.ID, cred.ID, "web-1.example.com", "cf-1"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	blocked := h.do("DELETE", "/api/tunnel-credentials/"+cred.ID, h.actToken, nil)
	msg := errorMessage(t, blocked)
	if blocked.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete while in use: status = %d, want %d, message = %q", blocked.StatusCode, http.StatusBadRequest, msg)
	}

	if err := h.org.SetHostTunnel(t.Context(), h.host.ID, "", "", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	freed := h.do("DELETE", "/api/tunnel-credentials/"+cred.ID, h.actToken, nil)
	if freed.StatusCode != http.StatusNoContent {
		t.Fatalf("delete after detach: status = %d, want %d, body = %s", freed.StatusCode, http.StatusNoContent, body(t, freed))
	}
	freed.Body.Close()
}

// TestGetTunnelNoTunnel checks the resting state of a host nothing has ever
// attached a tunnel to.
func TestGetTunnelNoTunnel(t *testing.T) {
	h := newTunnelsTestHub(t)

	resp := h.do("GET", "/api/hosts/"+h.host.Name+"/tunnel", h.readToken, nil)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var state model.TunnelState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if state.Attached {
		t.Error("a host with no tunnel reads attached")
	}
	if state.Hostnames == nil || len(state.Hostnames) != 0 {
		t.Errorf("hostnames = %v, want an empty, non-nil list", state.Hostnames)
	}
	if !strings.Contains(raw, `"hostnames":[]`) {
		t.Errorf("body = %s, want hostnames encoded as [] rather than omitted or null", raw)
	}
}

// TestTunnelRequiresActScope checks that every act-scoped tunnel endpoint
// refuses a read-only token with the same 403 every other act endpoint
// refuses with, and that the two reads work with one.
func TestTunnelRequiresActScope(t *testing.T) {
	h := newTunnelsTestHub(t)
	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-scope")))

	acts := []struct {
		name, method, path string
		body               any
	}{
		{"create credential", "POST", "/api/tunnel-credentials", cloudflareCredentialBody("cf-scope-2")},
		{"delete credential", "DELETE", "/api/tunnel-credentials/" + cred.ID, nil},
		{"set tunnel", "POST", "/api/hosts/" + h.host.Name + "/tunnel", map[string]string{"credential": cred.ID}},
		{"delete tunnel", "DELETE", "/api/hosts/" + h.host.Name + "/tunnel", nil},
	}
	for _, tt := range acts {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, h.readToken, tt.body)
			msg := errorMessage(t, resp)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
			}
			if msg != "forbidden: act scope required" {
				t.Errorf("error = %q, want %q", msg, "forbidden: act scope required")
			}
		})
	}

	reads := []string{
		"/api/tunnel-credentials",
		"/api/hosts/" + h.host.Name + "/tunnel",
	}
	for _, path := range reads {
		t.Run(path, func(t *testing.T) {
			resp := h.do("GET", path, h.readToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
			}
		})
	}
}

// TestTunnelCrossOrganizationIsNotFound checks that a token from another
// organization gets 404, never 403, for a host or a credential it does not
// hold, and that its own listing never shows this organization's
// credential.
func TestTunnelCrossOrganizationIsNotFound(t *testing.T) {
	h := newTunnelsTestHub(t)
	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-tenancy")))

	otherOrg, err := h.st.AddOrganization(context.Background(), "other-tunnels")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	_, otherAct, err := h.st.Org(otherOrg.ID).CreateToken(context.Background(), "b-actor",
		[]model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	tests := []struct {
		name, method, path string
		body               any
	}{
		{"delete credential", "DELETE", "/api/tunnel-credentials/" + cred.ID, nil},
		{"get tunnel", "GET", "/api/hosts/" + h.host.Name + "/tunnel", nil},
		{"set tunnel", "POST", "/api/hosts/" + h.host.Name + "/tunnel", map[string]string{"credential": cred.ID}},
		{"delete tunnel", "DELETE", "/api/hosts/" + h.host.Name + "/tunnel", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, otherAct, tt.body)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}

	t.Run("list is empty, not this organization's", func(t *testing.T) {
		list := decode[[]model.TunnelCredential](t, h.do("GET", "/api/tunnel-credentials", otherAct, nil))
		if len(list) != 0 {
			t.Fatalf("credentials = %+v, want none visible to the other organization", list)
		}
	})
}
