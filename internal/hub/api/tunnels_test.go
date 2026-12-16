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

// snapshot reads every counter under the same lock every method above writes
// under, so a test's assertion is never racing the goroutine that changed
// them last.
func (f *fakeTunnelProvider) snapshot() tunnelProviderCalls {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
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

// addRelay adds a second host in the same organization as h.host, with its
// proxy turned on -- the one precondition AttachRelay checks beyond the pair
// not being the same host. The host is never brought online: enabling a
// proxy configures it on a detached goroutine exactly as attaching a tunnel
// does, so this never waits on one either.
func (h *tunnelsTestHub) addRelay(t *testing.T, name string) model.Host {
	t.Helper()
	relay, _, err := h.org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%s): %v", name, err)
	}
	resp := h.do("POST", "/api/hosts/"+name+"/proxy", h.actToken, map[string]any{"enabled": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable proxy on %s: status = %d, body = %s", name, resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()
	return relay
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

	attachResp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"credential": cred.ID})
	if attachResp.StatusCode != http.StatusOK {
		t.Fatalf("attach: status = %d, want %d, body = %s", attachResp.StatusCode, http.StatusOK, body(t, attachResp))
	}
	attachResp.Body.Close()

	blocked := h.do("DELETE", "/api/tunnel-credentials/"+cred.ID, h.actToken, nil)
	msg := errorMessage(t, blocked)
	if blocked.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete while in use: status = %d, want %d, message = %q", blocked.StatusCode, http.StatusBadRequest, msg)
	}

	detachResp := h.do("DELETE", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, nil)
	if detachResp.StatusCode != http.StatusNoContent {
		t.Fatalf("detach: status = %d, want %d, body = %s", detachResp.StatusCode, http.StatusNoContent, body(t, detachResp))
	}
	detachResp.Body.Close()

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

// TestAttachCloudflareTunnel drives POST /api/hosts/{host}/tunnel with a
// Cloudflare credential: the state comes back attached, and the fake
// provider recorded exactly the calls AttachTunnel makes inside the
// request -- a create, an ingress write and a DNS write -- before the
// handler ever answers.
func TestAttachCloudflareTunnel(t *testing.T) {
	h := newTunnelsTestHub(t)
	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-1")))

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"credential": cred.Name})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var state model.TunnelState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if !state.Attached || state.Provider != model.CloudflareTunnel || state.CredentialName != "cf-1" {
		t.Fatalf("state = %+v, want it attached through cf-1", state)
	}

	if calls := h.provider.snapshot(); calls.Created != 1 || calls.Ingress != 1 || calls.DNS != 1 {
		t.Fatalf("provider calls = %+v, want one create, one ingress write and one DNS write", calls)
	}

	got := decode[model.TunnelState](t, h.do("GET", "/api/hosts/"+h.host.Name+"/tunnel", h.readToken, nil))
	if !got.Attached || got.CredentialID != cred.ID {
		t.Fatalf("get after attach = %+v, want it attached through %q", got, cred.ID)
	}
}

// TestAttachRelayTunnel drives POST /api/hosts/{host}/tunnel naming another
// host as the relay: the state comes back attached through it by name, and
// a relay whose proxy is off is refused rather than reporting success for
// an arrangement that would serve nothing.
func TestAttachRelayTunnel(t *testing.T) {
	h := newTunnelsTestHub(t)

	t.Run("a relay with no proxy is refused", func(t *testing.T) {
		off, _, err := h.org.AddHost(context.Background(), "relay-off")
		if err != nil {
			t.Fatalf("AddHost: %v", err)
		}
		resp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"relay": off.Name})
		msg := errorMessage(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
		}
	})

	relay := h.addRelay(t, "relay-1")

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"relay": relay.Name})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var state model.TunnelState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if !state.Attached || state.Provider != model.RelayTunnel || state.RelayHostName != "relay-1" {
		t.Fatalf("state = %+v, want it attached through relay-1", state)
	}
	if state.RelaySocket != model.RelaySocketPath(h.host.ID) {
		t.Errorf("relay socket = %q, want %q", state.RelaySocket, model.RelaySocketPath(h.host.ID))
	}

	// A relay is a second machinator host, not a provider account: the fake
	// Cloudflare client is never reached for this attach.
	if calls := h.provider.snapshot(); calls.Created != 0 || calls.Ingress != 0 || calls.DNS != 0 {
		t.Errorf("provider calls = %+v, want none for a relay attach", calls)
	}
}

// TestSetTunnelBodyValidation checks that a body naming both a credential
// and a relay, or naming neither, is refused before Service is asked
// anything -- a host is reached one way at a time.
func TestSetTunnelBodyValidation(t *testing.T) {
	h := newTunnelsTestHub(t)
	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-both")))
	relay := h.addRelay(t, "relay-both")

	tests := []struct {
		name string
		body map[string]string
	}{
		{"both", map[string]string{"credential": cred.Name, "relay": relay.Name}},
		{"neither", map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, tt.body)
			msg := errorMessage(t, resp)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
			}
		})
	}
}

// TestDetachTunnel checks that DELETE takes a tunnel down, at the provider
// and on the host, and that GET reflects it afterwards -- and that
// detaching a host with no tunnel to begin with is refused rather than
// answered with a 204 that lied.
func TestDetachTunnel(t *testing.T) {
	h := newTunnelsTestHub(t)

	noTunnel := h.do("DELETE", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, nil)
	if noTunnel.StatusCode != http.StatusBadRequest {
		t.Fatalf("detach with no tunnel: status = %d, want %d, body = %s",
			noTunnel.StatusCode, http.StatusBadRequest, body(t, noTunnel))
	}
	noTunnel.Body.Close()

	cred := decode[model.TunnelCredential](t,
		h.do("POST", "/api/tunnel-credentials", h.actToken, cloudflareCredentialBody("cf-detach")))
	attach := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"credential": cred.ID})
	if attach.StatusCode != http.StatusOK {
		t.Fatalf("attach: status = %d, body = %s", attach.StatusCode, body(t, attach))
	}
	attach.Body.Close()

	detach := h.do("DELETE", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, nil)
	if detach.StatusCode != http.StatusNoContent {
		t.Fatalf("detach: status = %d, want %d, body = %s", detach.StatusCode, http.StatusNoContent, body(t, detach))
	}
	detach.Body.Close()

	if calls := h.provider.snapshot(); calls.DeletedDNS != 1 || calls.DeletedTunnel != 1 {
		t.Errorf("provider calls after detach = %+v, want one DNS delete and one tunnel delete", calls)
	}

	after := decode[model.TunnelState](t, h.do("GET", "/api/hosts/"+h.host.Name+"/tunnel", h.readToken, nil))
	if after.Attached {
		t.Fatalf("after detach = %+v, want it not attached", after)
	}

	again := h.do("DELETE", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, nil)
	if again.StatusCode != http.StatusBadRequest {
		t.Fatalf("detach again: status = %d, want %d, body = %s", again.StatusCode, http.StatusBadRequest, body(t, again))
	}
	again.Body.Close()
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
