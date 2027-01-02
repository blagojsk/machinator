package api

import (
	"context"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

const monitorOnlyBody = `{"error":"refused: machinator only monitors"}`

const inEnv = "/api/projects/{project}/environments/{env}"

// refusedRoutes is every route that would change something outside the hub. TestEveryActRouteIsNamed holds it and
// keptRoutes to the table.
var refusedRoutes = map[string]bool{
	"POST /api/hosts/{host}/units/{unit}/restart": true, "POST /api/hosts/{host}/units/{unit}/start": true,
	"POST /api/hosts/{host}/units/{unit}/stop": true, "POST /api/hosts/{host}/units/{unit}/enable": true,
	"POST /api/hosts/{host}/units/{unit}/disable":           true,
	"POST /api/hosts/{host}/containers/{container}/restart": true,
	"POST /api/hosts/{host}/containers/{container}/start":   true,
	"POST /api/hosts/{host}/containers/{container}/stop":    true,
	"POST /api/hosts/{host}/stacks/{stack}/start":           true, "POST /api/hosts/{host}/stacks/{stack}/stop": true,
	"POST /api/hosts/{host}/stacks/{stack}/restart": true,
	"POST /api/hosts/{host}/engines":                true, "POST /api/hosts/{host}/update": true,
	"POST /api/hosts/{host}/cleanup": true, "POST /api/hosts/{host}/cleanup/run": true,
	"POST /api/hosts/{host}/proxy": true, "POST /api/hosts/{host}/wildcard": true,
	"POST /api/hosts/{host}/tunnel": true, "DELETE /api/hosts/{host}/tunnel": true,
	"POST /api/runbooks": true, "PUT /api/runbooks/{id}": true, "POST /api/runbooks/{id}/run": true,
	"POST " + inEnv + "/applications/{app}/tasks":            true,
	"POST " + inEnv + "/applications/{app}/tasks/{id}/run":   true,
	"POST " + inEnv + "/applications/{app}/deploy":           true,
	"POST " + inEnv + "/applications/{app}/rollback":         true,
	"POST " + inEnv + "/applications/{app}/hook":             true,
	"PUT " + inEnv + "/applications/{app}/previews/settings": true,
	"POST " + inEnv + "/applications/{app}/previews":         true,
	"DELETE /api/previews/{id}":                              true,
	"POST " + inEnv + "/applications/{app}/domains":          true,
	"DELETE " + inEnv + "/applications/{app}/domains/{id}":   true,
	"POST " + inEnv + "/databases":                           true,
	"POST " + inEnv + "/databases/{db}/destroy":              true,
	"POST " + inEnv + "/databases/{db}/backup":               true,
	"POST " + inEnv + "/databases/{db}/schedule":             true,
	"POST /api/backups/{id}/verify":                          true, "POST /api/backups/{id}/restore": true,
	"POST /api/cloud/servers": true, "DELETE /api/cloud/servers/{id}": true,
	"POST /api/cloud/servers/{id}/reboot": true,
}

// keptRoutes is every act route that changes the hub's own rows alone.
var keptRoutes = map[string]bool{
	"DELETE /api/hosts/{host}/engines/{engine}": true, "DELETE /api/hosts/{host}/cleanup/{id}": true,
	"POST /api/checks": true, "DELETE /api/checks/{id}": true,
	"POST /api/channels": true, "DELETE /api/channels/{id}": true, "POST /api/channels/{id}/test": true,
	"POST /api/alerts/{id}/close": true, "POST /api/snoozes": true, "DELETE /api/snoozes/{id}": true,
	"POST /api/routes": true, "DELETE /api/routes/{id}": true,
	"POST /api/status-pages": true, "PUT /api/status-pages/{id}": true, "DELETE /api/status-pages/{id}": true,
	"POST /api/alert-rules": true, "DELETE /api/alert-rules/{id}": true, "DELETE /api/runbooks/{id}": true,
	"POST /api/projects": true, "PUT /api/projects/{project}": true, "DELETE /api/projects/{project}": true,
	"POST /api/projects/{project}/environments": true, "PUT " + inEnv: true, "DELETE " + inEnv: true,
	"POST " + inEnv + "/applications": true, "PUT " + inEnv + "/applications/{app}": true,
	"DELETE " + inEnv + "/applications/{app}":                 true,
	"PUT " + inEnv + "/applications/{app}/settings":           true,
	"DELETE " + inEnv + "/applications/{app}/tasks/{id}":      true,
	"GET " + inEnv + "/applications/{app}/variables/resolved": true,
	"POST /api/git-sources":                                   true, "DELETE /api/git-sources/{id}": true,
	"POST /api/registries": true, "DELETE /api/registries/{id}": true,
	"POST /api/projects/{project}/members": true, "DELETE /api/projects/{project}/members/{user}": true,
	"POST /api/tunnel-credentials": true, "DELETE /api/tunnel-credentials/{id}": true,
	"DELETE " + inEnv + "/databases/{db}":          true,
	"DELETE " + inEnv + "/databases/{db}/schedule": true,
	"POST /api/storage-targets":                    true, "DELETE /api/storage-targets/{id}": true,
	"PUT /api/tags/{kind}/{id}/{tag}": true, "DELETE /api/tags/{kind}/{id}/{tag}": true,
	"PUT /api/variables": true, "DELETE /api/variables/{id}": true, "POST /api/variables/import": true,
	"POST /api/cloud/credentials": true, "DELETE /api/cloud/credentials/{id}": true,
}

func TestEveryActRouteIsNamed(t *testing.T) {
	left := maps.Clone(refusedRoutes)
	maps.Copy(left, keptRoutes)
	for _, ep := range (&api{svc: newTestHub(t).svc}).table() {
		if ep.Door != doorAct {
			continue
		}
		route := ep.Method + " " + ep.Pattern
		if refusedRoutes[route] == keptRoutes[route] {
			t.Errorf("%s: say whether it is refused or only changes the hub's own rows", route)
		}
		delete(left, route)
	}
	for route := range left {
		t.Errorf("%s is named here and is no act route of the table", route)
	}
}

// targetPath fills pattern with the rows of a, so a request finds everything its path names.
func targetPath(pattern string, a storetest.Targets) string {
	id := a.Runbook.ID
	for part, named := range map[string]string{"/tasks/": a.Task.ID, "/domains/": a.Domain.ID, "/previews/": a.Preview.ID,
		"/backups/": a.Backup.ID, "/cloud/servers/": a.Server.ID} {
		if strings.Contains(pattern, part) {
			id = named
		}
	}
	return strings.NewReplacer("{host}", a.Host.ID, "{unit}", "nginx.service", "{container}", "web", "{stack}", "shop",
		"{project}", a.Project.ID, "{env}", a.Env.ID, "{app}", a.App.ID, "{db}", a.Database.ID, "{id}", id).Replace(pattern)
}

func TestEveryActingRouteIsRefused(t *testing.T) {
	h := newRefusalHub(t)
	ctx := context.Background()
	h.report(t)
	relay, _, err := h.org.AddHost(ctx, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	a := storetest.ActTargets(t, h.st, h.org, h.host, relay)
	elsewhere, err := h.org.AddProject(ctx, "elsewhere", "")
	if err != nil {
		t.Fatal(err)
	}
	_, restricted, err := h.org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{},
		elsewhere.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := storetest.Rows(t, h.st)
	for route := range refusedRoutes {
		method, pattern, _ := strings.Cut(route, " ")
		t.Run(route, func(t *testing.T) {
			path := targetPath(pattern, a)
			for name, payload := range map[string]string{"no body": "", "an empty object": "{}", "no JSON": "{",
				"a field it does not know": `{"nobody":1}`} {
				resp := h.doRaw(method, path, h.actToken, payload)
				if got := body(t, resp); resp.StatusCode != http.StatusForbidden ||
					strings.TrimSpace(string(got)) != monitorOnlyBody {
					t.Errorf("with %s: %d %s, want 403 %s", name, resp.StatusCode, got, monitorOnlyBody)
				}
			}
			for _, payload := range []string{"", "{}", "{"} {
				resp := h.doRaw(method, path, restricted, payload)
				if got := body(t, resp); resp.StatusCode/100 != 4 || strings.TrimSpace(string(got)) == monitorOnlyBody {
					t.Errorf("a token of another project with %q: %d %s, want its own refusal", payload, resp.StatusCode, got)
				}
			}
			resp := h.doRaw(method, path, h.readToken, "{}")
			if got := body(t, resp); resp.StatusCode != http.StatusForbidden ||
				strings.TrimSpace(string(got)) == monitorOnlyBody {
				t.Errorf("without the act scope: %d %s, want its own 403", resp.StatusCode, got)
			}
			resp = h.doRaw(method, path, "", "{}")
			if body(t, resp); resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("with no credential: %d, want 401", resp.StatusCode)
			}
		})
	}
	after := storetest.Rows(t, h.st)
	delete(before, "tokens") // last_used moves on a read too
	for table, was := range before {
		if after[table] != was {
			t.Errorf("the refused requests changed %s", table)
		}
	}
	if cmds := h.report(t); len(cmds) != 0 {
		t.Errorf("the host was handed %+v", cmds)
	}
}

func TestApprovingARunIsRefused(t *testing.T) {
	h := newRefusalHub(t)
	a := storetest.ActTargets(t, h.st, h.org, h.host, h.host)
	resp := h.do(http.MethodPost, "/api/runbook-runs/"+a.Run.ID+"/approve", h.actToken, nil)
	if got := body(t, resp); resp.StatusCode != http.StatusForbidden || strings.TrimSpace(string(got)) == monitorOnlyBody {
		t.Errorf("by a token: %d %s, want the 403 that says approving is a person's", resp.StatusCode, got)
	}
}

func TestBothDeployWebhooksAnswerOneRefusal(t *testing.T) {
	h := newRefusalHub(t)
	a := storetest.ActTargets(t, h.st, h.org, h.host, h.host)
	secret, err := h.org.SetHookSecret(context.Background(), a.App.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"ref":"refs/heads/main"}`
	for _, tc := range []struct{ name, path, signature, body string }{
		{"a valid signature", HookPath + a.App.ID, hookSign(secret, []byte(payload)), payload},
		{"a wrong signature", HookPath + a.App.ID, "sha256=00", payload},
		{"no signature", HookPath + a.App.ID, "", payload},
		{"no such application", HookPath + "ffffffff", "", payload},
		{"no such git source", GitHubHookPath + "ffffffff", "sha256=00", payload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, h.server.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(hub.HookSignatureHeader(), tc.signature)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusForbidden || strings.TrimSpace(string(got)) != monitorOnlyBody {
				t.Errorf("%d %s, want 403 %s", resp.StatusCode, got, monitorOnlyBody)
			}
		})
	}
	if rows, err := h.org.ListDeployments(context.Background(), a.App.ID, 10); err != nil || len(rows) != 1 {
		t.Errorf("deployments = %+v, %v; want the one that was there", rows, err)
	}
}
