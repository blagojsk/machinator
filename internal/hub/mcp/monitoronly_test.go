package mcpserver_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func names(list string) map[string]bool {
	out := map[string]bool{}
	for _, name := range strings.Fields(list) {
		out[name] = true
	}
	return out
}

// refusedTools would change something outside the hub; keptTools change the hub's own rows alone.
var (
	refusedTools = names(`restart_unit start_unit stop_unit enable_unit disable_unit
		restart_container start_container stop_container start_stack stop_stack restart_stack
		update_agent set_engine create_cleanup_schedule run_cleanup create_runbook update_runbook start_runbook
		run_application_task deploy_application rollback_application
		set_preview_settings create_preview remove_preview set_domain remove_domain enable_proxy
		attach_tunnel detach_tunnel create_database destroy_database backup_database set_backup_schedule
		verify_backup restore_backup provision_server delete_server reboot_server`)
	keptTools = names(`add_snooze remove_snooze close_alert create_alert_rule delete_alert_rule
		create_channel delete_channel test_channel create_check delete_check create_route delete_route
		create_status_page update_status_page delete_status_page delete_cleanup_schedule remove_engine delete_runbook
		create_project update_project delete_project create_environment update_environment delete_environment
		create_application update_application delete_application set_application_settings resolved_variables
		set_variable import_variables delete_variable set_tag remove_tag grant_project_access revoke_project_access
		create_git_source delete_git_source create_registry delete_registry create_cloud_credential
		delete_cloud_credential create_tunnel_credential delete_tunnel_credential create_storage_target
		delete_storage_target delete_database delete_backup_schedule`)
)

func TestEveryActToolIsNamed(t *testing.T) {
	left := maps.Clone(refusedTools)
	maps.Copy(left, keptTools)
	for name, scope := range mcpserver.ToolScopes {
		if scope != model.ScopeAct {
			continue
		}
		if refusedTools[name] == keptTools[name] {
			t.Errorf("%s: say whether it is refused or only changes the hub's own rows", name)
		}
		delete(left, name)
	}
	for name := range left {
		t.Errorf("%s is named here and is no act tool", name)
	}
}

func TestEveryActingToolIsRefused(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	relay, _, err := f.org.AddHost(context.Background(), "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	a := storetest.ActTargets(t, f.st, f.org, host, relay)
	cs := f.actorServer(t)
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{"remove_preview": a.Preview.ID, "verify_backup": a.Backup.ID, "restore_backup": a.Backup.ID,
		"delete_server": a.Server.ID, "reboot_server": a.Server.ID}
	before := storetest.Rows(t, f.st)
	walked := 0
	for _, tool := range listed.Tools {
		if !refusedTools[tool.Name] {
			continue
		}
		walked++
		t.Run(tool.Name, func(t *testing.T) {
			args := argsFor(t, tool.InputSchema)
			for name, value := range map[string]any{"host": a.Host.Name, "project": a.Project.Name, "environment": a.Env.Name,
				"application": a.App.Name, "database": a.Database.Name, "runbook": a.Runbook.Name, "task": a.Task.ID,
				"domain": a.Domain.Domain, "credential": a.Tunnel.ID, "backup": a.Backup.ID, "server": a.Server.ID,
				"preview": a.Preview.ID, "id": ids[tool.Name]} {
				if _, ok := args[name]; ok {
					args[name] = value
				}
			}
			res := callTool(t, cs, tool.Name, args)
			if got := contentText(t, res); !res.IsError || got != "refused: machinator only monitors" {
				t.Errorf("IsError = %v, content = %q; want the refusal (arguments %v)", res.IsError, got, args)
			}
		})
	}
	for _, way := range []string{"relay", "credential"} {
		res := callTool(t, cs, "attach_tunnel", map[string]any{"host": a.Host.Name, way: "no-such-thing"})
		if got := contentText(t, res); !res.IsError || got != "refused: machinator only monitors" {
			t.Errorf("attach_tunnel with an unknown %s: %q, want the refusal", way, got)
		}
	}
	if walked != len(refusedTools) {
		t.Errorf("walked %d tools, want %d", walked, len(refusedTools))
	}
	after := storetest.Rows(t, f.st)
	for table, was := range before {
		if after[table] != was {
			t.Errorf("the refused calls changed %s", table)
		}
	}
	if cmds, err := f.svc.WaitCommands(context.Background(), host.ID, 0); err != nil || len(cmds) != 0 {
		t.Errorf("queue = %+v, %v; want it empty", cmds, err)
	}
}
