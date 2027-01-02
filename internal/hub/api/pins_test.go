package api

import (
	"context"
	_ "embed"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// stays.txt is every route of a hosted hub's API. goes.txt is every route of 1.0.0 that went with the features that
// act.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func routesOf(file string) []string { return strings.Split(strings.TrimSpace(file), "\n") }

func TestTheRoutesServedAreTheOnesThatStay(t *testing.T) {
	a := &api{svc: newHostedHub(t, true).svc, version: testVersion}
	var served []string
	for _, ep := range a.table() {
		served = append(served, ep.Method+" "+ep.Pattern)
	}
	stays := routesOf(staysFile)
	for _, route := range stays {
		if !slices.Contains(served, route) {
			t.Errorf("%s stays and is not served", route)
		}
	}
	for _, route := range served {
		if !slices.Contains(stays, route) {
			t.Errorf("%s is served and is not in stays.txt", route)
		}
	}
}

// gonePath fills the pattern of a route of goes.txt with rows of an earlier release, so that everything it names
// exists.
func gonePath(pattern string, rows storetest.Earlier) string {
	id := ""
	for part, named := range map[string]string{
		"/agent/terminals/": "5f372007", "/cleanup/": "1", "/runbooks/": rows.Runbook, "/runbook-runs/": rows.PendingRun,
		"/tasks/": rows.Task, "/deployments/": rows.SucceededDeployment, "/previews/": rows.Preview.ID,
		"/git-sources/": rows.GitSource, "/registries/": rows.Registry, "/domains/": rows.Domain,
		"/tunnel-credentials/": rows.TunnelCredential, "/backups/": rows.Backup,
		"/storage-targets/": rows.StorageTarget, "/variables/": "b6994222",
		"/cloud/credentials/": rows.CloudCredential, "/cloud/servers/": rows.RunningServer,
	} {
		if strings.Contains(pattern, part) {
			id = named
		}
	}
	return strings.NewReplacer(
		"{host}", "web-1", "{unit}", "nginx.service", "{container}", "app", "{stack}", rows.One.ApplicationStack,
		"{engine}", "cache", "{project}", rows.One.Project, "{env}", rows.One.Environment,
		"{app}", rows.One.Application, "{db}", rows.One.Database, "{application_id}", rows.One.Application,
		"{source}", "4d13281c", "{version}", "v1.0.0", "{arch}", "amd64", "{id}", id,
	).Replace(pattern)
}

func TestARouteThatWentAnswersLikeAnUnknownOne(t *testing.T) {
	h := newTestHub(t)
	rows := h.earlier(t)
	h.report(t)
	ctx := context.Background()
	_, restricted, err := h.org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{},
		rows.One.Project)
	if err != nil {
		t.Fatal(err)
	}
	callers := []struct{ name, secret string }{
		{"a token that acts", h.actToken}, {"a token that reads", h.readToken}, {"a token of one project", restricted},
		{"a member's token", h.memberToken(t, rows.One.Project)}, {"a host", h.hostSecret}, {"nobody", ""},
	}
	stays := routesOf(staysFile)
	answer := func(t *testing.T, method, path, secret string) (int, string, string) {
		t.Helper()
		var payload any
		if method != http.MethodGet {
			payload = struct{}{}
		}
		resp := h.do(method, path, secret, payload)
		return resp.StatusCode, resp.Header.Get("Allow"), body(t, resp)
	}
	before := storetest.Rows(t, h.st)
	for _, route := range routesOf(goesFile) {
		t.Run(route, func(t *testing.T) {
			method, pattern, _ := strings.Cut(route, " ")
			path := gonePath(pattern, rows)
			if strings.ContainsAny(path, "{}") || strings.Contains(path, "//") || strings.HasSuffix(path, "/") {
				t.Fatalf("%s is not filled", path)
			}
			// What the router says to a method that no path has, and to a path that is none.
			unknownMethod, unknownPath, want := http.MethodPatch, path, http.StatusMethodNotAllowed
			if !slices.ContainsFunc(stays, func(s string) bool { return strings.HasSuffix(s, " "+pattern) }) {
				unknownMethod, unknownPath, want = method, "/api/no-such-path", http.StatusNotFound
			}
			for _, caller := range callers {
				status, allow, got := answer(t, method, path, caller.secret)
				wantStatus, wantAllow, wantBody := answer(t, unknownMethod, unknownPath, caller.secret)
				if status != want || status != wantStatus || allow != wantAllow || got != wantBody {
					t.Errorf("%s: %d %q %s, want what the router says: %d %q %s", caller.name, status, allow, got,
						wantStatus, wantAllow, wantBody)
				}
			}
		})
	}
	after := storetest.Rows(t, h.st)
	for table, was := range before {
		if after[table] != was {
			t.Errorf("the requests changed %s", table)
		}
	}
	if commands := h.report(t); len(commands) != 0 {
		t.Errorf("the host was handed %+v", commands)
	}
}
