package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestEveryActingFormShowsTheRefusal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	relay, _, err := f.org.AddHost(ctx, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	a := storetest.ActTargets(t, f.st, f.org, host, relay)
	owner, member, admin := f.signIn(t, f.owner), f.signIn(t, f.member), f.signIn(t, f.admin)
	nonsense := url.Values{"port": {"x"}, "cpus": {"x"}, "pull_request": {"x"}, "max_count": {"x"}}
	before := storetest.Rows(t, f.st)
	forms := []string{
		"/hosts/" + host.Name + "/terminal", "/hosts/" + host.Name + "/containers/web/terminal",
		"/hosts/" + host.Name + "/engines", "/cloud", "/cloud/" + a.Server.ID + "/delete",
		"/cloud/" + a.Server.ID + "/reboot", "/runbooks/" + a.Runbook.ID + "/run",
		"/runbook-runs/" + a.Run.ID + "/approve", "/applications/" + a.App.ID + "/deploy",
		"/applications/" + a.App.ID + "/rollback", "/applications/" + a.App.ID + "/domains",
		"/applications/" + a.App.ID + "/domains/" + a.Domain.ID + "/delete",
		"/databases/" + a.Database.ID + "/backup", "/backups/" + a.Backup.ID + "/verify",
		"/backups/" + a.Backup.ID + "/restore", "/applications/" + a.App.ID + "/previews",
		"/applications/" + a.App.ID + "/previews/settings", "/previews/" + a.Preview.ID + "/remove",
		"/applications/" + a.App.ID + "/tasks/" + a.Task.ID + "/run",
	}
	for _, path := range forms {
		t.Run(path, func(t *testing.T) {
			for name, form := range map[string]url.Values{"an empty form": nil, "a form that makes no sense": nonsense} {
				rec := f.post(t, path, form, owner)
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "refused: machinator only monitors") {
					t.Errorf("%s: %d %.200s, want 403 and the refusal", name, rec.Code, rec.Body)
				}
			}
			for _, form := range []url.Values{nil, nonsense} {
				rec := f.post(t, path, form, member)
				if rec.Code/100 != 4 || strings.Contains(rec.Body.String(), "machinator only monitors") {
					t.Errorf("a viewer with %v: %d %.200s, want the refusal of the role", form, rec.Code, rec.Body)
				}
			}
		})
	}
	for _, path := range []string{"/admin/stacks/databases/" + a.Database.ID + "/reapply",
		"/admin/stacks/tunnels/" + host.ID + "/reapply"} {
		t.Run(path, func(t *testing.T) {
			rec := f.post(t, path, nil, admin)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "refused: machinator only monitors") {
				t.Errorf("the platform operator: %d %.200s, want 403 and the refusal", rec.Code, rec.Body)
			}
			if rec := f.post(t, path, nil, owner); rec.Code != http.StatusNotFound {
				t.Errorf("an owner: %d, want 404", rec.Code)
			}
		})
	}
	for table, was := range storetest.Rows(t, f.st) {
		if before[table] != was && table != "sessions" {
			t.Errorf("the refused forms changed %s", table)
		}
	}
	if cmds, err := f.svc.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
		t.Errorf("queue = %+v, %v; want it empty", cmds, err)
	}
	if page := f.get(t, "/hosts/"+host.Name, owner).Body.String(); !strings.Contains(page, "Engines are no longer sampled") {
		t.Error("the host page does not say that engines are no longer sampled")
	}
}
