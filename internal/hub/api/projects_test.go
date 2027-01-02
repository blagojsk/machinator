package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestProjectLifecycle reads a project by id and by name, then removes it
// and checks that it is gone.
func TestProjectLifecycle(t *testing.T) {
	h := newTestHub(t)
	rows := h.earlier(t)
	shop := rows.One

	list := decode[[]model.Project](t, h.do("GET", "/api/projects", h.actToken, nil))
	if len(list) != 2 || list[0].Name != rows.Two.ProjectName || list[1].Name != shop.ProjectName {
		t.Fatalf("list = %+v, want %s and %s", list, rows.Two.ProjectName, shop.ProjectName)
	}
	for _, name := range []string{shop.Project, shop.ProjectName} {
		if got := decode[model.Project](t, h.do("GET", "/api/projects/"+name, h.actToken, nil)); got.ID != shop.Project {
			t.Fatalf("get %q = %+v, want id %q", name, got, shop.Project)
		}
	}

	var names []string
	for _, e := range decode[[]model.Environment](t, h.do("GET", "/api/projects/shop/environments", h.actToken, nil)) {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	if want := []string{"preview", "production", "staging"}; !slices.Equal(names, want) {
		t.Fatalf("environments = %v, want %v", names, want)
	}

	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		resp := h.do("DELETE", "/api/projects/"+shop.Project, h.actToken, nil)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("delete: status = %d, want %d", resp.StatusCode, want)
		}
	}
}

// TestEnvironmentsAndApplications reads an environment and an application
// through every path that answers them, then removes both.
func TestEnvironmentsAndApplications(t *testing.T) {
	h := newTestHub(t)
	rows := h.earlier(t)
	const envs = "/api/projects/shop/environments"
	const app = envs + "/production/applications/storefront"

	env := decode[model.Environment](t, h.do("GET", envs+"/production", h.actToken, nil))
	if env.ID != rows.One.Environment {
		t.Fatalf("environment = %+v, want id %q", env, rows.One.Environment)
	}
	resp := h.do("GET", app, h.actToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
	}
	if got := decode[model.Application](t, resp); got.ID != rows.One.Application {
		t.Fatalf("get = %+v, want id %q", got, rows.One.Application)
	}

	var byHost []string
	for _, a := range decode[[]model.Application](t, h.do("GET", "/api/applications?host=web-1", h.actToken, nil)) {
		byHost = append(byHost, a.ID)
	}
	slices.Sort(byHost)
	if want := []string{rows.One.Application, rows.Two.Application}; !slices.Equal(byHost, want) {
		t.Fatalf("list by host = %v, want %v", byHost, want)
	}

	for _, path := range []string{app, envs + "/staging"} {
		resp := h.do("DELETE", path, h.actToken, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("DELETE %s: status = %d, want %d", path, resp.StatusCode, http.StatusNoContent)
		}
		gone := h.do("GET", path, h.actToken, nil)
		gone.Body.Close()
		if gone.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s after delete: status = %d, want %d", path, gone.StatusCode, http.StatusNotFound)
		}
	}
}

// TestScopeRequiresAct sends every write but a host's own and a tail without
// the act scope and without a credential: neither gets past the door, and
// neither changes a row.
func TestScopeRequiresAct(t *testing.T) {
	h := newTestHub(t)
	h.earlier(t)
	before := storetest.Rows(t, h.st)
	for _, ep := range (&api{svc: h.svc}).table() {
		if ep.Method == http.MethodGet || ep.Door == doorAgent || strings.HasSuffix(ep.Pattern, "/tail") {
			continue
		}
		t.Run(ep.Method+" "+ep.Pattern, func(t *testing.T) {
			path := concretePath(ep.Pattern)
			resp := h.do(ep.Method, path, h.readToken, struct{}{})
			status := resp.StatusCode
			if msg := errorMessage(t, resp); status != http.StatusForbidden || msg != "forbidden: act scope required" {
				t.Errorf("read token: %d %q, want 403 %q", status, msg, "forbidden: act scope required")
			}
			resp = h.do(ep.Method, path, "", struct{}{})
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("no credential: %d, want 401", resp.StatusCode)
			}
		})
	}
	after := storetest.Rows(t, h.st)
	delete(before, "tokens") // last_used moves on a refused request too
	for table, was := range before {
		if after[table] != was {
			t.Errorf("the refused requests changed %s", table)
		}
	}
}

// TestTags drives one tag through PUT, a filtered GET and DELETE, and checks
// the two failures particular to it: deleting what is no longer there, and
// naming a kind that is not one of the four.
func TestTags(t *testing.T) {
	h := newTestHub(t)
	project := h.earlier(t).One.Project

	setResp := h.do("PUT", "/api/tags/project/"+project+"/billing", h.actToken, nil)
	if setResp.StatusCode != http.StatusNoContent {
		t.Fatalf("set tag: status = %d, want %d, body = %s", setResp.StatusCode, http.StatusNoContent, body(t, setResp))
	}
	setResp.Body.Close()

	tags := decode[[]model.Tag](t, h.do("GET", "/api/tags?tag=billing", h.actToken, nil))
	if len(tags) != 1 || tags[0].TargetID != project || tags[0].Kind != model.TagProject {
		t.Fatalf("tags = %+v, want one project tag on %q", tags, project)
	}

	delResp := h.do("DELETE", "/api/tags/project/"+project+"/billing", h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete tag: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	delAgain := h.do("DELETE", "/api/tags/project/"+project+"/billing", h.actToken, nil)
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("delete tag again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
	delAgain.Body.Close()

	badKind := h.do("PUT", "/api/tags/bogus/"+project+"/billing", h.actToken, nil)
	if badKind.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown kind: status = %d, want %d", badKind.StatusCode, http.StatusBadRequest)
	}
	badKind.Body.Close()
}

// TestCrossOrganizationIsNotFound is the tenancy wall for projects, their
// environments and applications: a token of the other organization gets 404
// for anything naming this organization's -- never 403, which would confirm
// the resource exists, and never 200. The listing endpoints answer the other
// half of the same wall: they come back empty rather than mentioning this
// organization's rows.
func TestCrossOrganizationIsNotFound(t *testing.T) {
	h := newTestHub(t)
	shop := h.earlier(t).One

	// bReadToken carries only the read scope; the endpoints below that
	// require act need the other organization's own act token instead.
	_, bActSecret, err := h.st.Org(h.bOrgID).CreateToken(context.Background(), "b-actor",
		[]model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}

	project := "/api/projects/" + shop.Project
	tests := []struct {
		name         string
		method, path string
		bearer       string
	}{
		{"get project", "GET", project, h.bReadToken},
		{"get environment", "GET", project + "/environments/" + shop.Environment, h.bReadToken},
		{"get application", "GET", applicationPath(shop), h.bReadToken},
		{"delete project", "DELETE", project, bActSecret},
		{"delete environment", "DELETE", project + "/environments/" + shop.Environment, bActSecret},
		{"delete application", "DELETE", applicationPath(shop), bActSecret},
		{"delete tag", "DELETE", "/api/tags/project/" + shop.Project + "/payments", bActSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}

	for _, path := range []string{"/api/projects", "/api/applications", "/api/tags?tag=payments"} {
		t.Run(path+" is empty, not the other organization's", func(t *testing.T) {
			if got := strings.TrimSpace(body(t, h.do("GET", path, h.bReadToken, nil))); got != "[]" {
				t.Fatalf("body = %s, want none visible to the other organization", got)
			}
			if got := strings.TrimSpace(body(t, h.do("GET", path, h.readToken, nil))); got == "[]" {
				t.Fatal("this organization's own list is empty too")
			}
		})
	}
}

// TestProjectsEmptyListsAreNotNull is TestEmptyListsAreNotNull's counterpart
// for projects and what is listed under them.
func TestProjectsEmptyListsAreNotNull(t *testing.T) {
	h := newTestHub(t)
	empty := func(path string) {
		t.Run(path, func(t *testing.T) {
			if got := strings.TrimSpace(body(t, h.do("GET", path, h.readToken, nil))); got != "[]" {
				t.Fatalf("body = %q, want []", got)
			}
		})
	}
	for _, path := range []string{"/api/projects", "/api/applications", "/api/tags"} {
		empty(path)
	}
	h.earlier(t)
	empty("/api/projects/shop/environments/staging/applications")
}
