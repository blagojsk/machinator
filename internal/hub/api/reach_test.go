package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// reachRules classify every route of the table by what project access means for it. A route that matches no rule
// fails the test, so a route added without a decision cannot ship; a rule that matches no route is stale and fails
// too. The first matching rule decides.
var reachRules = []struct {
	pattern string // "METHOD /path", with {} segments as the table spells them, as a regular expression
	class   string
}{
	{`^\w+ /version$`, "public"},
	{`^\w+ /api/agent/.*`, "agent"},
	{`^(GET|POST) /api/hosts/\{host\}/containers/\{container\}/(logs|tail)$`, "container-read"},
	{`^GET /api/streams/\{id\}$`, "container-read"},
	{`^GET /api/incidents/summary$`, "container-read"},
	{`^(POST|DELETE) /api/projects/\{project\}/members(/.*)?$`, "every"},
	{`^GET /api/project-members$`, "read-every"},
	{`^\w+ /api/projects(/.*)?$`, "project"},
	{`^\w+ /api/applications$`, "project"},
	{`^\w+ /api/tags(/.*)?$`, "project"},
	{`^POST /api/hosts/.*$`, "host"},
	{`^(POST|PUT|DELETE) /api/(alerts|checks|channels|snoozes|routes|status-pages|alert-rules)(/.*)?$`, "alerting"},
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
	rows := h.earlier(t)
	_, restricted, err := h.org.CreateToken(ctx, "r", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{},
		rows.One.Project)
	if err != nil {
		t.Fatal(err)
	}
	const sentence = "forbidden: token is restricted to a project"
	tests := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/projects/shop/members", map[string]any{"user": "x", "role": "viewer"}},
		{"DELETE", "/api/projects/shop/members/x", nil},
		{"POST", "/api/channels", map[string]any{"name": "c", "kind": "webhook"}},
		{"POST", "/api/checks", map[string]any{"name": "c", "url": "http://example.com"}},
		{"POST", "/api/snoozes", map[string]any{"level": "org", "for": "1h"}},
		{"POST", "/api/routes", map[string]any{"channel_id": 1, "min_severity": "info"}},
		{"POST", "/api/status-pages", map[string]any{"slug": "s", "title": "S"}},
		{"POST", "/api/alert-rules", map[string]any{"name": "r", "metric": "load1", "op": "gt", "severity": "info"}},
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
	t.Run("the restricted token still reads its own project and not another's", func(t *testing.T) {
		if resp := h.do("GET", "/api/projects/shop", restricted, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("own project = %d", resp.StatusCode)
		}
		resp := h.do("GET", "/api/projects/"+rows.Two.ProjectName, restricted, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("another project = %d, want 404", resp.StatusCode)
		}
		listed := body(t, h.do("GET", "/api/projects", restricted, nil))
		if strings.Contains(listed, `"ledger"`) || !strings.Contains(listed, `"shop"`) {
			t.Errorf("the listing = %s", listed)
		}
	})
}

func TestContainerReadsOfAnUnreachedStreamAre404(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	_, restricted, err := h.org.CreateToken(ctx, "r", []model.Scope{model.ScopeRead}, time.Time{},
		h.earlier(t).One.Project)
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
