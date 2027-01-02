package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// reachRules classify every route of the table by what project access means for it. A route that matches no rule
// fails the test, so a route added without a decision cannot ship; a rule that matches no route is stale and fails
// too. The first matching rule decides.
var reachRules = []struct {
	pattern string // "METHOD /path", with {} segments as the table spells them, as a regular expression
	class   string
}{
	{`^\w+ /(api/)?version$|^\w+ /api/hooks/.*$`, "public"},
	{`^\w+ /api/agent/.*`, "agent"},
	{`^(GET|POST) /api/hosts/\{host\}/containers/\{container\}/(logs|tail)$`, "container-read"},
	{`^GET /api/streams/\{id\}$`, "container-read"},
	{`^GET /api/incidents/summary$`, "container-read"},
	{`^(POST|PUT|DELETE) /api/(git-sources|registries|storage-targets)(/.*)?$`, "every"},
	{`^POST /api/projects$`, "every"},
	{`^(POST|DELETE) /api/projects/\{project\}/members(/.*)?$`, "every"},
	{`^PUT /api/variables$|^POST /api/variables/import$|^DELETE /api/variables/\{id\}$`, "every"},
	{`^GET /api/project-members$`, "read-every"},
	{`^PUT /api/projects/.*/previews/settings$`, "every"},
	{`^\w+ /api/projects(/.*)?$`, "project"},
	{`^\w+ /api/previews(/.*)?$`, "project"},
	{`^\w+ /api/(applications|deployments/\{id\}|backups/.*|variables)$`, "project"},
	{`^\w+ /api/tags(/.*)?$`, "project"},
	{`^(POST|PUT|DELETE) /api/hosts/.*$`, "host"},
	{`^(POST|PUT|DELETE) /api/(alerts|checks|channels|snoozes|routes|status-pages|alert-rules)(/.*)?$`, "alerting"},
	{`^(POST|PUT|DELETE) /api/(runbooks|runbook-runs)(/.*)?$`, "runbook"},
	{`^(POST|PUT|DELETE) /api/(cloud|tunnel-credentials)(/.*)?$`, "cloud"},
	{`^GET /api/.*$`, "org-read"},
}

func TestEveryRouteHasAProjectAccessDecision(t *testing.T) {
	h := newTestHub(t)
	a := &api{svc: h.svc, version: testVersion}
	used := make([]int, len(reachRules))
	for _, ep := range a.table() {
		key := ep.Method + " " + ep.Pattern
		decided := false
		for i, r := range reachRules {
			if regexp.MustCompile(r.pattern).MatchString(key) {
				used[i]++
				decided = true
				if ep.Door == doorAct && r.class == "org-read" {
					t.Errorf("%s is a write classed as a read", key)
				}
				break
			}
		}
		if !decided {
			t.Errorf("route %s is in no class of reach_test.go: decide what project access means for it", key)
		}
	}
	for i, n := range used {
		if n == 0 {
			t.Errorf("rule %q matches no route; it is stale", reachRules[i].pattern)
		}
	}
}

func TestOrganizationWritesRefuseARestrictedToken(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	project, err := h.org.AddProject(ctx, "only", "")
	if err != nil {
		t.Fatal(err)
	}
	_, restricted, err := h.org.CreateToken(ctx, "r", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	const sentence = "forbidden: token is restricted to a project"
	hostsBefore, err := h.org.ListHosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/projects", map[string]any{"name": "new"}},
		{"POST", "/api/projects/only/members", map[string]any{"user": "x", "role": "viewer"}},
		{"DELETE", "/api/projects/only/members/x", nil},
		{"PUT", "/api/variables", map[string]any{"scope": "organization", "name": "A", "value": "1"}},
		{"POST", "/api/git-sources", map[string]any{"name": "g", "kind": "deploy_key"}},
		{"POST", "/api/registries", map[string]any{"name": "r", "server": "s", "username": "u", "password": "p"}},
		{"POST", "/api/storage-targets", map[string]any{"name": "s"}},
		{"POST", "/api/channels", map[string]any{"name": "c", "kind": "webhook"}},
		{"POST", "/api/checks", map[string]any{"name": "c", "url": "http://example.com"}},
		{"POST", "/api/runbooks", map[string]any{"name": "r"}},
		{"POST", "/api/cloud/credentials", map[string]any{"name": "c"}},
		{"POST", "/api/cloud/servers", map[string]any{
			"credential": "c", "name": "web-1", "region": "r", "size": "s", "image": "i", "project": "only",
		}},
		{"POST", "/api/cloud/servers/web-1/reboot", nil},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			resp := h.do(tc.method, tc.path, restricted, tc.body)
			got := body(t, resp)
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(got, sentence) {
				t.Errorf("status %d body %s, want 403 with %q", resp.StatusCode, got, sentence)
			}
		})
	}
	t.Run("a refused provision created no host", func(t *testing.T) {
		hosts, err := h.org.ListHosts(ctx)
		if err != nil || len(hosts) != len(hostsBefore) {
			t.Errorf("hosts = %d, %v, want the %d there were", len(hosts), err, len(hostsBefore))
		}
	})
	t.Run("the restricted token still reads its own project and not another's", func(t *testing.T) {
		other, err := h.org.AddProject(ctx, "other", "")
		if err != nil {
			t.Fatal(err)
		}
		if resp := h.do("GET", "/api/projects/only", restricted, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("own project = %d", resp.StatusCode)
		}
		if resp := h.do("GET", "/api/projects/"+other.Name, restricted, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("another project = %d, want 404", resp.StatusCode)
		}
		listed := body(t, h.do("GET", "/api/projects", restricted, nil))
		if strings.Contains(listed, `"other"`) || !strings.Contains(listed, `"only"`) {
			t.Errorf("the listing = %s", listed)
		}
	})
}

func TestContainerReadsOfAnUnreachedStreamAre404(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	project, err := h.org.AddProject(ctx, "only", "")
	if err != nil {
		t.Fatal(err)
	}
	_, restricted, err := h.org.CreateToken(ctx, "r", []model.Scope{model.ScopeRead}, time.Time{}, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, path string }{
		{"a stream id nobody opened", "/api/streams/no-such-stream"},
		{"a stream id of another shape", "/api/streams/0000"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if resp := h.do("GET", tc.path, restricted, nil); resp.StatusCode != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", tc.path, resp.StatusCode)
			}
		})
	}
}
