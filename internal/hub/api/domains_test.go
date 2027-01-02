package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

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

// TestSetProxyForbidden checks that a read-only token cannot turn a proxy on.
func TestSetProxyForbidden(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/proxy", h.readToken, map[string]any{"enabled": true})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusForbidden, msg)
	}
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
