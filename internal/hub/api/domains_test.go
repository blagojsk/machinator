package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// createDomain drives POST …/domains with h.actToken and returns the decoded
// row, failing the test on anything but 201.
func (h *testHub) createDomain(t *testing.T, app model.Application, req map[string]any) model.Domain {
	t.Helper()
	resp := h.do("POST", appPath(app, "/domains"), h.actToken, req)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create domain: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, raw)
	}
	var d model.Domain
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	return d
}

// TestListDomainsIsEmptyList checks that an application with no domains
// answers [] rather than null.
func TestListDomainsIsEmptyList(t *testing.T) {
	h := newTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	resp := h.do("GET", appPath(app, "/domains"), h.readToken, nil)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	if strings.TrimSpace(raw) != "[]" {
		t.Fatalf("body = %s, want []", raw)
	}
}

// TestCreateDomain checks the 201 contract: the row comes back with the host
// resolved to its id, tls defaulting to true when the caller leaves it out,
// and tls false honoured when a caller sets it explicitly. It also checks
// that the created row shows up in the list right after.
func TestCreateDomain(t *testing.T) {
	h := newTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	created := h.createDomain(t, app, map[string]any{
		"domain": "shop.example.com", "host": h.host.Name, "port": 8080,
	})
	if created.Domain != "shop.example.com" || created.HostID != h.host.ID || created.Port != 8080 {
		t.Fatalf("created = %+v, want the request resolved against %q", created, h.host.ID)
	}
	if !created.TLS {
		t.Error("tls = false, want true: the request left it out")
	}

	listRaw := body(t, h.do("GET", appPath(app, "/domains"), h.readToken, nil))
	var list []model.Domain
	if err := json.Unmarshal([]byte(listRaw), &list); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, listRaw)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want the one domain just created", list)
	}

	t.Run("tls false is honoured", func(t *testing.T) {
		created := h.createDomain(t, app, map[string]any{
			"domain": "internal.shop.example.com", "host": h.host.Name, "port": 9090, "tls": false,
		})
		if created.TLS {
			t.Error("tls = true, want false: the request set it explicitly")
		}
	})
}

// TestCreateDomainForbiddenAndUnauthorized checks the two credential
// refusals every act endpoint shares: a read-only token is 403, and no
// bearer at all is 401.
func TestCreateDomainForbiddenAndUnauthorized(t *testing.T) {
	h := newTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})
	newDomain := map[string]any{"domain": "shop.example.com", "host": h.host.Name, "port": 8080}

	resp := h.do("POST", appPath(app, "/domains"), h.readToken, newDomain)
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read token: status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("message = %q, want %q", msg, "forbidden: act scope required")
	}

	resp2 := h.do("POST", appPath(app, "/domains"), "", newDomain)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Errorf("no bearer: status = %d, want %d", resp2.StatusCode, http.StatusUnauthorized)
	}
}

// TestDeleteDomain checks DELETE …/domains/{id}, both by the row's id and by
// the domain itself, and that the application is left with none afterwards.
func TestDeleteDomain(t *testing.T) {
	h := newTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	byID := h.createDomain(t, app, map[string]any{"domain": "shop.example.com", "host": h.host.Name, "port": 8080})
	resp := h.do("DELETE", appPath(app, "/domains/"+byID.ID), h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete by id: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	byName := h.createDomain(t, app, map[string]any{"domain": "shop2.example.com", "host": h.host.Name, "port": 8080})
	resp2 := h.do("DELETE", appPath(app, "/domains/"+byName.Domain), h.actToken, nil)
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("delete by domain: status = %d, want %d", resp2.StatusCode, http.StatusNoContent)
	}
	resp2.Body.Close()

	listRaw := body(t, h.do("GET", appPath(app, "/domains"), h.readToken, nil))
	if strings.TrimSpace(listRaw) != "[]" {
		t.Fatalf("domains after deleting both = %s, want []", listRaw)
	}
}

// TestDomainsOfAnotherOrganizationAreNotFound checks the tenancy wall: an
// application id from a different organization answers 404 for listing,
// creating and deleting a domain under it, never a peek at whether it
// exists.
func TestDomainsOfAnotherOrganizationAreNotFound(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	otherOrg, err := h.st.AddOrganization(ctx, "other-org")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherStore := h.st.Org(otherOrg.ID)
	otherHost, _, err := otherStore.AddHost(ctx, "web-b")
	if err != nil {
		t.Fatalf("AddHost (other org): %v", err)
	}
	otherProject, err := otherStore.AddProject(ctx, "other-shop", "")
	if err != nil {
		t.Fatalf("AddProject (other org): %v", err)
	}
	otherEnv, err := otherStore.EnvironmentByName(ctx, otherProject.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName (other org): %v", err)
	}
	otherApp, err := otherStore.AddApplication(ctx, model.Application{
		ProjectID: otherProject.ID, EnvironmentID: otherEnv.ID, Name: "other-web",
		Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "github.com/x/y"), Hosts: []string{otherHost.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication (other org): %v", err)
	}

	tests := []struct {
		name         string
		method, path string
		body         any
	}{
		{"list", "GET", appPath(otherApp, "/domains"), nil},
		{"create", "POST", appPath(otherApp, "/domains"),
			map[string]any{"domain": "x.example.com", "host": otherHost.Name, "port": 80}},
		{"delete", "DELETE", appPath(otherApp, "/domains/00000000"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, h.actToken, tt.body)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}

// TestProxyState checks GET /api/hosts/{host}/proxy for a host that has
// never had its proxy touched: off, and its routes encoded as [] rather
// than omitted or null.
func TestProxyState(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/hosts/"+h.host.Name+"/proxy", h.readToken, nil)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var state model.ProxyState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if state.Enabled {
		t.Error("a host with no proxy set up reads enabled")
	}
	if state.Routes == nil || len(state.Routes) != 0 {
		t.Errorf("routes = %v, want an empty, non-nil list", state.Routes)
	}
	if !strings.Contains(raw, `"routes":[]`) {
		t.Errorf("body = %s, want routes encoded as [] rather than omitted or null", raw)
	}
}

// TestSetProxy drives POST /api/hosts/{host}/proxy on and then off, checking
// that each answers 200 with the state as it now reads. The host is never
// brought online: Service configures a proxy on a detached goroutine, so the
// handler answers before that goroutine has run and this never waits on it.
func TestSetProxy(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/proxy", h.actToken, map[string]any{
		"enabled": true, "email": "ops@example.com",
	})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var state model.ProxyState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if !state.Enabled || state.Email != "ops@example.com" {
		t.Fatalf("state = %+v, want it enabled with the email given", state)
	}

	resp2 := h.do("POST", "/api/hosts/"+h.host.Name+"/proxy", h.actToken, map[string]any{"enabled": false})
	raw2 := body(t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("disable: status = %d, want %d, body = %s", resp2.StatusCode, http.StatusOK, raw2)
	}
	var state2 model.ProxyState
	if err := json.Unmarshal([]byte(raw2), &state2); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw2)
	}
	if state2.Enabled {
		t.Error("state.Enabled is true after disabling")
	}
}

// TestSetProxyForbidden checks that a read-only token cannot turn a proxy on.
func TestSetProxyForbidden(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/proxy", h.readToken, map[string]any{"enabled": true})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
}

// TestWildcard checks GET and POST /api/hosts/{host}/wildcard: a host with
// none reads back empty, setting one round-trips through both verbs, and
// clearing it with an empty domain does too.
func TestWildcard(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/hosts/"+h.host.Name+"/wildcard", h.readToken, nil)
	raw := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	if strings.TrimSpace(raw) != `{"domain":""}` {
		t.Fatalf("body = %s, want an empty domain for a host nobody set one on", raw)
	}

	resp = h.do("POST", "/api/hosts/"+h.host.Name+"/wildcard", h.actToken, map[string]any{
		"domain": "apps.web-1.example.com",
	})
	raw = body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
	}
	var got struct {
		Domain string `json:"domain"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if got.Domain != "apps.web-1.example.com" {
		t.Fatalf("domain = %q, want %q", got.Domain, "apps.web-1.example.com")
	}

	getResp := h.do("GET", "/api/hosts/"+h.host.Name+"/wildcard", h.readToken, nil)
	getRaw := body(t, getResp)
	if !strings.Contains(getRaw, "apps.web-1.example.com") {
		t.Fatalf("GET after set = %s, want it to carry the domain just set", getRaw)
	}

	t.Run("clearing it stores empty", func(t *testing.T) {
		resp := h.do("POST", "/api/hosts/"+h.host.Name+"/wildcard", h.actToken, map[string]any{"domain": ""})
		raw := body(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, raw)
		}
		if strings.TrimSpace(raw) != `{"domain":""}` {
			t.Errorf("body = %s, want an empty domain after clearing", raw)
		}
	})

	t.Run("not a hostname is a 400", func(t *testing.T) {
		resp := h.do("POST", "/api/hosts/"+h.host.Name+"/wildcard", h.actToken, map[string]any{
			"domain": "not a hostname",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
		}
	})
}

// TestSetWildcardForbidden checks that a read-only token cannot set a host's
// wildcard domain.
func TestSetWildcardForbidden(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/wildcard", h.readToken, map[string]any{
		"domain": "apps.web-1.example.com",
	})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
}
