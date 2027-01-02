package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// otherOrgApplication stores an application in the second organization and returns its id.
func (h *testHub) otherOrgApplication(t *testing.T) string {
	t.Helper()
	const project, env, app = "b0b0b0b0", "b1b1b1b1", "b2b2b2b2"
	storetest.Exec(t, h.st, `INSERT INTO projects (id, org_id, name, created_at) VALUES ($1, $2, 'theirs', now())`,
		project, h.bOrgID)
	storetest.Exec(t, h.st, `INSERT INTO environments (id, org_id, project_id, name, created_at)
		VALUES ($1, $2, $3, 'production', now())`, env, h.bOrgID, project)
	storetest.Exec(t, h.st, `INSERT INTO applications (id, org_id, project_id, environment_id, name, kind, source, hosts,
		created_at, updated_at) VALUES ($1, $2, $3, $4, 'theirs', 'compose', '{}', '{}', now(), now())`,
		app, h.bOrgID, project, env)
	return app
}

func TestCreateCheckBoundToApplication(t *testing.T) {
	h := newTestHub(t)
	shop := h.earlier(t).One
	theirs := h.otherOrgApplication(t)
	listed := func() []map[string]any {
		return decode[[]map[string]any](t, h.do("GET", "/api/checks", h.actToken, nil))
	}
	before := len(listed())

	tests := []struct {
		name        string
		token       string
		body        map[string]any
		wantStatus  int
		wantBinding string
	}{
		{"bound to an application of the organization", h.actToken,
			map[string]any{"name": "api", "url": "https://a.example.com", "application": shop.Application},
			http.StatusCreated, shop.Application},
		{"bound to nothing", h.actToken,
			map[string]any{"name": "plain", "url": "https://b.example.com"}, http.StatusCreated, ""},
		{"another organization's application", h.actToken,
			map[string]any{"name": "stolen", "url": "https://c.example.com", "application": theirs},
			http.StatusNotFound, ""},
		{"an application that does not exist", h.actToken,
			map[string]any{"name": "ghost", "url": "https://d.example.com", "application": "deadbeef"},
			http.StatusNotFound, ""},
		{"a read-only token", h.readToken,
			map[string]any{"name": "ro", "url": "https://e.example.com", "application": shop.Application},
			http.StatusForbidden, ""},
	}
	created := 0
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/checks", tt.token, tt.body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tt.wantStatus, body(t, resp))
			}
			if tt.wantStatus != http.StatusCreated {
				resp.Body.Close()
				return
			}
			created++
			if got := decode[model.Check](t, resp); got.ApplicationID != tt.wantBinding {
				t.Errorf("application_id = %q, want %q", got.ApplicationID, tt.wantBinding)
			}
		})
	}

	if got := len(listed()); got != before+created {
		t.Errorf("checks after the refusals = %d, want %d: a refused request creates nothing", got, before+created)
	}
	t.Run("the list carries application_id for both checks", func(t *testing.T) {
		bound := map[string]string{}
		for _, c := range listed() {
			id, ok := c["application_id"].(string)
			if !ok {
				t.Fatalf("check %v has no application_id string", c["name"])
			}
			bound[c["name"].(string)] = id
		}
		if bound["api"] != shop.Application || bound["plain"] != "" {
			t.Errorf("application_id by check = %v, want api bound and plain empty", bound)
		}
	})
	t.Run("deleting the application leaves the check, unbound", func(t *testing.T) {
		resp := h.do("DELETE", applicationPath(shop), h.actToken, nil)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete: status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		resp.Body.Close()
		for _, c := range listed() {
			if c["name"] == "api" && c["application_id"] != "" {
				t.Errorf("api check application_id = %v, want empty", c["application_id"])
			}
		}
	})
}

// TestApplicationHealthReads drives every API read of an application, a discovered application and a container
// over a host with one unhealthy container in each.
func TestApplicationHealthReads(t *testing.T) {
	h := newTestHub(t)
	shop := h.earlier(t).One
	appProject := shop.ApplicationStack
	webC := composeContainer("shop-web", "running", appProject, "web")
	workerC := composeContainer("shop-worker", "running", appProject, "worker")
	workerC.Health = model.HealthUnhealthy
	foreign := composeContainer("foreign-web", "running", "foreign", "web")
	foreign.Health = model.HealthUnhealthy
	h.stackReport(t, webC, workerC, foreign)

	appPath := strings.TrimSuffix(applicationPath(shop), "/"+shop.Application)
	tests := []struct {
		name string
		path string
		read func(*testing.T, *http.Response) []string
		want []string
	}{
		{"an environment's applications", appPath, func(t *testing.T, r *http.Response) []string {
			var out []string
			for _, a := range decode[[]model.Application](t, r) {
				out = append(out, string(a.Health))
			}
			return out
		}, []string{"degraded"}},
		{"one application", applicationPath(shop), func(t *testing.T, r *http.Response) []string {
			return []string{string(decode[model.Application](t, r).Health)}
		}, []string{"degraded"}},
		{"every application", "/api/applications", func(t *testing.T, r *http.Response) []string {
			var out []string
			for _, a := range decode[[]model.Application](t, r) {
				out = append(out, a.Name+" "+string(a.Health))
			}
			return out
		}, []string{"api unknown", "storefront degraded", "storefront-next unknown", "storefront-pr-7 unknown"}},
		{"discovered applications", "/api/hosts/web-1/discovered", func(t *testing.T, r *http.Response) []string {
			var out []string
			for _, d := range decode[[]model.DiscoveredApplication](t, r) {
				out = append(out, d.Name+" "+string(d.Health))
			}
			return out
		}, []string{"foreign degraded"}},
		{"containers", "/api/hosts/web-1/containers", func(t *testing.T, r *http.Response) []string {
			var out []string
			for _, c := range decode[[]model.Container](t, r) {
				out = append(out, c.Name+" "+c.Health)
			}
			return out
		}, []string{"foreign-web unhealthy", "shop-web ", "shop-worker unhealthy"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("GET", tt.path, h.readToken, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
			}
			got := tt.read(t, resp)
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("got %v, want %v", got, tt.want)
				}
			}
		})
	}

	t.Run("a health sent in a PUT is ignored", func(t *testing.T) {
		resp := h.do("PUT", applicationPath(shop), h.actToken, map[string]any{
			"name": "web", "kind": "compose", "source": map[string]string{"kind": "compose", "ref": "github.com/x/y"},
			"hosts": []string{"web-1"}, "health": "healthy",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		if got := decode[model.Application](t, resp).Health; got != model.ApplicationDegraded {
			t.Errorf("health = %q, want degraded", got)
		}
	})
}

func TestIncidentSummaryApplicationsOverAPI(t *testing.T) {
	h := newTestHub(t)
	shop := h.earlier(t).One
	foreign := composeContainer("foreign-web", "running", "foreign", "web")
	foreign.Health = model.HealthUnhealthy
	h.stackReport(t, composeContainer("shop-web", "running", shop.ApplicationStack, "web"), foreign)

	read := func(path string) map[string]json.RawMessage {
		t.Helper()
		resp := h.do("GET", path, h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, body = %s", path, resp.StatusCode, body(t, resp))
		}
		return decode[map[string]json.RawMessage](t, resp)
	}
	t.Run("a host answers its applications with their health", func(t *testing.T) {
		var got []hub.IncidentApplication
		if err := json.Unmarshal(read("/api/incidents/summary?host=web-1")["applications"], &got); err != nil {
			t.Fatalf("decode applications: %v", err)
		}
		want := []hub.IncidentApplication{
			{Name: "api", Environment: "production", Health: model.ApplicationUnknown},
			{Name: "foreign", Environment: "", Health: model.ApplicationDegraded},
			{Name: "storefront", Environment: "production", Health: model.ApplicationHealthy},
		}
		if !slices.Equal(got, want) {
			t.Errorf("applications = %+v, want %+v", got, want)
		}
	})
	t.Run("a check's summary has no applications key", func(t *testing.T) {
		resp := h.do("POST", "/api/checks", h.actToken, map[string]any{"name": "site", "url": "http://example.com"})
		resp.Body.Close()
		if _, ok := read("/api/incidents/summary?check=site")["applications"]; ok {
			t.Error("a check's summary carries applications")
		}
	})
}
