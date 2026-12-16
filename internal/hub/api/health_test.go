package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// otherOrgApplication creates an application in the second organization and returns it.
func (h *testHub) otherOrgApplication(t *testing.T) model.Application {
	t.Helper()
	ctx := context.Background()
	p := model.Principal{OrgID: h.bOrgID, Token: &model.Token{Name: "setup"}, Reach: model.ReachAll()}
	project, err := h.svc.AddProject(ctx, p, "theirs", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := h.svc.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := h.svc.AddApplication(ctx, p, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "theirs", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return app
}

func TestCreateCheckBoundToApplication(t *testing.T) {
	h := newTestHub(t)
	project, env, app := h.createApp(t, "shop", nil)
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
			map[string]any{"name": "api", "url": "https://a.example.com", "application": app.ID},
			http.StatusCreated, app.ID},
		{"bound to nothing", h.actToken,
			map[string]any{"name": "plain", "url": "https://b.example.com"}, http.StatusCreated, ""},
		{"another organization's application", h.actToken,
			map[string]any{"name": "stolen", "url": "https://c.example.com", "application": theirs.ID},
			http.StatusNotFound, ""},
		{"an application that does not exist", h.actToken,
			map[string]any{"name": "ghost", "url": "https://d.example.com", "application": "deadbeef"},
			http.StatusNotFound, ""},
		{"a read-only token", h.readToken,
			map[string]any{"name": "ro", "url": "https://e.example.com", "application": app.ID},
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
		if bound["api"] != app.ID || bound["plain"] != "" {
			t.Errorf("application_id by check = %v, want api bound and plain empty", bound)
		}
	})
	t.Run("deleting the application leaves the check, unbound", func(t *testing.T) {
		resp := h.do("DELETE", "/api/projects/"+project.ID+"/environments/"+env.ID+"/applications/"+app.ID,
			h.actToken, nil)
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
	project, env, app := h.createApp(t, "shop", []string{"web-1"})
	appProject := "shop-production-web-" + app.ID
	webC := composeContainer("shop-web", "running", appProject, "web")
	workerC := composeContainer("shop-worker", "running", appProject, "worker")
	workerC.Health = model.HealthUnhealthy
	foreign := composeContainer("foreign-web", "running", "foreign", "web")
	foreign.Health = model.HealthUnhealthy
	h.stackReport(t, webC, workerC, foreign)

	appPath := "/api/projects/" + project.ID + "/environments/" + env.ID + "/applications"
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
		{"one application", appPath + "/" + app.ID, func(t *testing.T, r *http.Response) []string {
			return []string{string(decode[model.Application](t, r).Health)}
		}, []string{"degraded"}},
		{"every application", "/api/applications", func(t *testing.T, r *http.Response) []string {
			var out []string
			for _, a := range decode[[]model.Application](t, r) {
				out = append(out, string(a.Health))
			}
			return out
		}, []string{"degraded"}},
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
		resp := h.do("PUT", appPath+"/"+app.ID, h.actToken, map[string]any{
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
	_, _, app := h.createApp(t, "shop", []string{"web-1"})
	foreign := composeContainer("foreign-web", "running", "foreign", "web")
	foreign.Health = model.HealthUnhealthy
	h.stackReport(t, composeContainer("shop-web", "running", "shop-production-web-"+app.ID, "web"), foreign)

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
			{Name: "foreign", Environment: "", Health: model.ApplicationDegraded},
			{Name: "web", Environment: "production", Health: model.ApplicationHealthy},
		}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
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
