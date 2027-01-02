package web

import (
	"context"
	_ "embed"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// goesFile is every route of the dashboard of 1.0.0 that went with the features that act.
//
//go:embed testdata/goes.txt
var goesFile string

// goneTargets is, for each route of goesFile, the paths that name a stored row of both projects where the route names
// one of a project's. No row was ever stored of a terminal, so its id is made up.
func goneTargets(host, hostID string, rows storetest.Earlier) map[string][]string {
	container, engine, deployment := "/hosts/"+host+"/containers/web", "cache", "/deployments/"
	targets := map[string][]string{
		"POST /hosts/{host}/terminal":                        {"/hosts/" + host + "/terminal"},
		"POST /hosts/{host}/containers/{container}/terminal": {container + "/terminal"},
		"POST /hosts/{host}/engines":                         {"/hosts/" + host + "/engines"},
		"POST /hosts/{host}/engines/{engine}/remove":         {"/hosts/" + host + "/engines/" + engine + "/remove"},
		"GET /cloud":                      {"/cloud"},
		"POST /cloud":                     {"/cloud"},
		"POST /cloud/{id}/delete":         {"/cloud/" + rows.RunningServer + "/delete"},
		"POST /cloud/{id}/reboot":         {"/cloud/" + rows.RunningServer + "/reboot"},
		"GET /runbooks":                   {"/runbooks"},
		"POST /runbooks/{id}/run":         {"/runbooks/" + rows.Runbook + "/run"},
		"POST /runbook-runs/{id}/approve": {"/runbook-runs/" + rows.PendingRun + "/approve"},
		"POST /runbook-runs/{id}/reject":  {"/runbook-runs/" + rows.PendingRun + "/reject"},
		"GET /deployments/{id}": {
			deployment + rows.SucceededDeployment, deployment + rows.QueuedDeployment,
		},
		"POST /backups/{id}/verify":                          {"/backups/" + rows.Backup + "/verify"},
		"POST /backups/{id}/restore":                         {"/backups/" + rows.Backup + "/restore"},
		"POST /previews/{id}/remove":                         {"/previews/" + rows.Preview.ID + "/remove"},
		"GET /admin/stacks":                                  {"/admin/stacks"},
		"POST /admin/stacks/tunnels/{host}/reapply":          {"/admin/stacks/tunnels/" + hostID + "/reapply"},
		"GET /ui/hosts/{host}/engines/{engine}/metrics.json": {"/ui/hosts/" + host + "/engines/" + engine + "/metrics.json"},
		"POST /ui/terminals/{id}/input":                      {"/ui/terminals/beefbeefbeefbeef/input"},
		"POST /ui/terminals/{id}/close":                      {"/ui/terminals/beefbeefbeefbeef/close"},
	}
	for _, p := range []storetest.EarlierProject{rows.One, rows.Two} {
		app := "/applications/" + p.Application
		for route, path := range map[string]string{
			"POST /applications/{id}/deploy":                  app + "/deploy",
			"POST /applications/{id}/rollback":                app + "/rollback",
			"POST /applications/{id}/domains":                 app + "/domains",
			"POST /applications/{id}/domains/{domain}/delete": app + "/domains/" + rows.Domain + "/delete",
			"POST /applications/{id}/previews":                app + "/previews",
			"POST /applications/{id}/previews/settings":       app + "/previews/settings",
			"POST /applications/{id}/settings":                app + "/settings",
			"POST /applications/{id}/tasks/{task}/run":        app + "/tasks/" + rows.Task + "/run",
			"POST /databases/{id}/backup":                     "/databases/" + p.Database + "/backup",
			"POST /admin/stacks/databases/{id}/reapply":       "/admin/stacks/databases/" + p.Database + "/reapply",
		} {
			targets[route] = append(targets[route], path)
		}
	}
	return targets
}

// TestARemovedPageIsAnUnknownPath asks for every page and form that went, by a row an earlier release stored, and
// compares the answer with that of a path the dashboard never had.
func TestARemovedPageIsAnUnknownPath(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rows := f.earlier(t)
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := f.org.HostByName(ctx, "relay-1")
	if err != nil {
		t.Fatal(err)
	}
	manager := f.newAccount(t, "boss@example.com", false, map[string]model.Role{f.orgID: model.RoleAdmin})
	sessions := map[string][]*http.Cookie{"signed out": nil}
	for name, a := range map[string]account{
		"owner": f.owner, "admin": manager, "operator": f.operator, "viewer": f.member, "platform operator": f.admin,
	} {
		sessions[name] = []*http.Cookie{f.signIn(t, a)}
	}
	targets := goneTargets(host.Name, host.ID, rows)
	before := storetest.Rows(t, f.st)

	ask := func(method, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		if method == http.MethodGet {
			return f.get(t, path, cookies...)
		}
		return f.post(t, path, url.Values{}, cookies...)
	}
	for _, route := range strings.Split(strings.TrimSpace(goesFile), "\n") {
		t.Run(route, func(t *testing.T) {
			if len(targets[route]) == 0 {
				t.Fatal("the test names no path of this route")
			}
			method, _, _ := strings.Cut(route, " ")
			for _, path := range targets[route] {
				unknown := "/no-such-page"
				if strings.HasPrefix(path, "/ui/") {
					unknown = "/ui/no-such-page"
				}
				for who, cookies := range sessions {
					got, want := ask(method, path, cookies), ask(method, unknown, cookies)
					if cookies != nil && got.Code != http.StatusNotFound {
						t.Errorf("%s %s as %s = %d, want 404", method, path, who, got.Code)
					}
					if got.Code != want.Code || got.Body.String() != want.Body.String() ||
						got.Header().Get("Location") != want.Header().Get("Location") {
						t.Errorf("%s %s as %s = %d %.80q, want what an unknown path answers: %d %.80q",
							method, path, who, got.Code, got.Body, want.Code, want.Body)
					}
				}
			}
		})
	}
	for table, was := range storetest.Rows(t, f.st) {
		if before[table] != was && table != "sessions" {
			t.Errorf("the removed pages changed %s", table)
		}
	}
	for _, h := range []string{host.ID, relay.ID} {
		if cmds, err := f.svc.WaitCommands(ctx, h, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue of %s = %+v, %v; want it empty", h, cmds, err)
		}
	}
}
