package api

import (
	"context"
	"net/http"
	"sort"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// stackReport posts a report whose containers are the given ones, as the test host's agent.
func (h *testHub) stackReport(t *testing.T, containers ...model.Container) {
	t.Helper()
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true, Containers: containers,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()
}

func composeContainer(name, state, project, service string) model.Container {
	return model.Container{ID: name + "-id", Name: name, State: state, Labels: map[string]string{
		"com.docker.compose.project": project, "com.docker.compose.service": service,
	}}
}

// TestHostStacks reads the host's stacks: [] for a host with none, the three owners for a host whose snapshot holds
// an application's project, a managed database's and a foreign one, one stack by name, and 404 for a project that
// is not there or a host of another organization.
func TestHostStacks(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	ctx := context.Background()
	p := model.Principal{OrgID: h.orgID, Token: &model.Token{Name: "setup"}, Reach: model.ReachAll()}

	h.report(t)
	empty := decode[[]model.Stack](t, h.do("GET", "/api/hosts/web-1/stacks", h.readToken, nil))
	if empty == nil || len(empty) != 0 {
		t.Fatalf("stacks of a host with no compose containers = %+v, want []", empty)
	}

	project, err := h.svc.AddProject(ctx, p, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := h.svc.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := h.svc.AddApplication(ctx, p, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
		Hosts: []string{h.host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	db, err := h.org.AddDatabase(ctx, model.Database{
		ProjectID: project.ID, EnvironmentID: env.ID, HostID: h.host.ID,
		Name: "cache", Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	dbProject, err := model.ComposeProject(project.Name, env.Name, "db", db.ID)
	if err != nil {
		t.Fatalf("ComposeProject: %v", err)
	}
	appProject := "shop-production-storefront-" + app.ID
	h.stackReport(t,
		composeContainer("app-web", "running", appProject, "web"),
		composeContainer("app-db", "exited", appProject, "db"),
		composeContainer("owndb", "running", dbProject, "db"),
		composeContainer("foreign-web", "running", "foreign", "web"),
		model.Container{ID: "bare-id", Name: "bare", State: "running"},
	)

	stacks := decode[[]model.Stack](t, h.do("GET", "/api/hosts/web-1/stacks", h.readToken, nil))
	got := map[string]model.Stack{}
	var projects []string
	for _, s := range stacks {
		got[s.Project] = s
		projects = append(projects, s.Project)
	}
	if !sort.StringsAreSorted(projects) || len(stacks) != 3 {
		t.Fatalf("stacks = %v, want three sorted by project", projects)
	}
	for project, want := range map[string]struct {
		owner model.StackOwner
		state model.StackState
	}{
		appProject: {model.StackOwnerApplication, model.StackPartial},
		dbProject:  {model.StackOwnerDatabase, model.StackRunning},
		"foreign":  {model.StackOwnerDiscovered, model.StackRunning},
	} {
		s := got[project]
		if s.Owner != want.owner || s.State != want.state || s.HostID != h.host.ID {
			t.Errorf("%s = %+v, want owner %s, state %s", project, s, want.owner, want.state)
		}
	}

	t.Run("one stack", func(t *testing.T) {
		s := decode[model.Stack](t, h.do("GET", "/api/hosts/web-1/stacks/foreign", h.readToken, nil))
		if s.Project != "foreign" || len(s.Containers) != 1 || s.Services[0] != "web" {
			t.Errorf("stack = %+v, want foreign with its web container", s)
		}
	})
	for _, tt := range []struct {
		name, token, path string
	}{
		{"a project that is not on the host", h.readToken, "/api/hosts/web-1/stacks/nothing"},
		{"another organization's host", h.readToken, "/api/hosts/" + h.bHost.Name + "/stacks"},
		{"another organization's host, one stack", h.readToken, "/api/hosts/" + h.bHost.Name + "/stacks/foreign"},
		{"another organization's token", h.bReadToken, "/api/hosts/web-1/stacks"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("GET", tt.path, tt.token, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("status = %d, want 404, body = %s", resp.StatusCode, body(t, resp))
			}
		})
	}
}

func TestStackVerbRoutes(t *testing.T) {
	verbs := []model.CommandKind{model.StartStack, model.StopStack, model.RestartStack}
	path := func(host string, kind model.CommandKind, project string) string {
		verb := string(kind)[:len(kind)-len("_stack")]
		return "/api/hosts/" + host + "/stacks/" + project + "/" + verb
	}
	reported := func(t *testing.T) *testHub {
		h := newTestHub(t)
		h.stackReport(t,
			composeContainer("shop-web-1", "running", "shop", "web"),
			composeContainer("app-1", "running", "my_app", "web"))
		return h
	}
	answer := func(t *testing.T, h *testHub, kind model.CommandKind, project string, result model.CommandResult) func() {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			out := decode[struct {
				Commands []model.Command `json:"commands"`
			}](t, h.do("GET", "/api/agent/commands?wait=5", h.hostSecret, nil))
			if len(out.Commands) != 1 || out.Commands[0].Kind != kind || out.Commands[0].Target != project {
				t.Errorf("polled commands = %+v, want one %s of %s", out.Commands, kind, project)
				return
			}
			result.ID = out.Commands[0].ID
			h.do("POST", "/api/agent/results", h.hostSecret, result).Body.Close()
		}()
		return func() { <-done }
	}
	for _, kind := range verbs {
		for _, project := range []string{"shop", "my_app"} {
			t.Run(string(kind)+" ok "+project, func(t *testing.T) {
				h := reported(t)
				wait := answer(t, h, kind, project, model.CommandResult{OK: true, Output: "done"})
				resp := h.do("POST", path("web-1", kind, project), h.actToken, nil)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
				}
				result := decode[model.CommandResult](t, resp)
				wait()
				if !result.OK || result.Output != "done" {
					t.Errorf("result = %+v, want ok with the host's output", result)
				}
				events := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
				if len(events) != 1 || events[0].Actor != "actor" || events[0].Subject != project {
					t.Errorf("action events = %+v, want one by the token on %s", events, project)
				}
			})
		}
		t.Run(string(kind)+" tool failed", func(t *testing.T) {
			h := reported(t)
			wait := answer(t, h, kind, "shop", model.CommandResult{Output: "no answer: shop-web-1", Error: "1 of 1 containers failed"})
			resp := h.do("POST", path("web-1", kind, "shop"), h.actToken, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
			}
			result := decode[model.CommandResult](t, resp)
			wait()
			if result.OK || result.Error == "" || result.Output != "no answer: shop-web-1" {
				t.Errorf("result = %+v, want ok false with the error and the output kept", result)
			}
		})
		t.Run(string(kind)+" read-only token", func(t *testing.T) {
			h := newTestHub(t)
			resp := h.do("POST", path("does-not-exist", kind, "shop"), h.readToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			if msg := errorMessage(t, resp); msg != "forbidden: act scope required" {
				t.Errorf("error = %q, want the act scope refusal", msg)
			}
		})
		for _, tt := range []struct {
			name, host, project string
			want                int
		}{
			{"another organization's host", "web-2", "shop", http.StatusNotFound},
			{"a project not on the host", "web-1", "blog", http.StatusNotFound},
			{"a flag", "web-1", "--force", http.StatusBadRequest},
		} {
			t.Run(string(kind)+" "+tt.name, func(t *testing.T) {
				h := reported(t)
				resp := h.do("POST", path(tt.host, kind, tt.project), h.actToken, nil)
				defer resp.Body.Close()
				if resp.StatusCode != tt.want {
					t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tt.want, body(t, resp))
				}
				if tt.want == http.StatusNotFound {
					events := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
					if len(events) != 0 {
						t.Errorf("action events = %+v, want none", events)
					}
				}
			})
		}
		t.Run(string(kind)+" host not reporting", func(t *testing.T) {
			h := reported(t)
			if err := h.org.SetHostOnline(context.Background(), h.host.ID, false); err != nil {
				t.Fatalf("SetHostOnline: %v", err)
			}
			resp := h.do("POST", path("web-1", kind, "shop"), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503, body = %s", resp.StatusCode, body(t, resp))
			}
		})
		t.Run(string(kind)+" no answer", func(t *testing.T) {
			h := reported(t)
			resp := h.do("POST", path("web-1", kind, "shop"), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusGatewayTimeout {
				t.Fatalf("status = %d, want 504, body = %s", resp.StatusCode, body(t, resp))
			}
		})
	}
}
