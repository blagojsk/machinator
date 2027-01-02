package api

import (
	"net/http"
	"sort"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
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
	h.report(t)
	empty := decode[[]model.Stack](t, h.do("GET", "/api/hosts/web-1/stacks", h.readToken, nil))
	if empty == nil || len(empty) != 0 {
		t.Fatalf("stacks of a host with no compose containers = %+v, want []", empty)
	}

	shop := h.earlier(t).One
	h.stackReport(t,
		composeContainer("app-web", "running", shop.ApplicationStack, "web"),
		composeContainer("app-db", "exited", shop.ApplicationStack, "db"),
		composeContainer("owndb", "running", shop.DatabaseStack, "db"),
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
		shop.ApplicationStack: {model.StackOwnerApplication, model.StackPartial},
		shop.DatabaseStack:    {model.StackOwnerDatabase, model.StackRunning},
		"foreign":             {model.StackOwnerDiscovered, model.StackRunning},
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
