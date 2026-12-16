package mcpserver_test

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// addTask creates one task on app through Service -- the same path
// AddApplicationTask backs -- running inside the application's own compose
// service, so a runtime tool test has something real with an argv to read
// back.
func (f *fixture) addTask(t *testing.T, actor model.Principal, app model.Application, name string, argv []string) model.ApplicationTask {
	t.Helper()
	task, err := f.svc.AddApplicationTask(context.Background(), actor, app, model.ApplicationTask{
		Name: name, Service: app.Name, Argv: argv, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	return task
}

// TestApplicationSettingsTools checks that set_application_settings stores
// what it is given and get_application_settings reads the same thing back,
// and that a setting which cannot be rendered -- a port that is not
// "host:container" -- is refused with a message naming what is wrong, rather
// than a protocol-level failure toolErr's default branch would leave a model
// unable to introspect.
func TestApplicationSettingsTools(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, nil)

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	t.Run("set then get round-trips", func(t *testing.T) {
		args := deployArgs(app)
		args["settings"] = map[string]any{
			"services": map[string]any{
				"web": map[string]any{
					"restart": "always",
					"ports":   []string{"8080:80"},
				},
			},
		}
		setRes := callTool(t, cs, "set_application_settings", args)
		if setRes.IsError {
			t.Fatalf("set_application_settings: IsError, content = %v", setRes.Content)
		}
		var stored model.RuntimeSettings
		decode(t, setRes, &stored)
		web := stored.Services["web"]
		if web.Restart != model.RestartAlways {
			t.Errorf("stored restart = %q, want %q", web.Restart, model.RestartAlways)
		}
		if len(web.Ports) != 1 || web.Ports[0] != "8080:80" {
			t.Errorf("stored ports = %+v, want [8080:80]", web.Ports)
		}

		getRes := callTool(t, cs, "get_application_settings", deployArgs(app))
		if getRes.IsError {
			t.Fatalf("get_application_settings: IsError, content = %v", getRes.Content)
		}
		var got model.RuntimeSettings
		decode(t, getRes, &got)
		if got.Services["web"].Restart != model.RestartAlways {
			t.Errorf("get_application_settings = %+v, want what set_application_settings just stored", got)
		}
	})

	t.Run("an invalid port is refused naming the problem", func(t *testing.T) {
		args := deployArgs(app)
		args["settings"] = map[string]any{
			"services": map[string]any{"web": map[string]any{"ports": []string{"nope"}}},
		}
		res := callTool(t, cs, "set_application_settings", args)
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		text := contentText(t, res)
		if !strings.Contains(text, "nope") || !strings.Contains(text, "host:container") {
			t.Errorf("content = %q, want it to name the invalid port", text)
		}
	})
}

// TestListApplicationTasksTool checks that list_application_tasks reports a
// task's argv unchanged, and that an application nothing was ever added to
// lists as [] rather than null.
func TestListApplicationTasksTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)

	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, nil)
	argv := []string{"php", "artisan", "migrate"}
	task := f.addTask(t, actor, app, "migrate", argv)

	emptyProject := f.addProject(t, actor, "empty-shop")
	emptyApp := f.addApplication(t, actor, emptyProject.ID, nil)

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_application_tasks", deployArgs(app))
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got []model.ApplicationTask
	decode(t, res, &got)
	if len(got) != 1 || got[0].ID != task.ID {
		t.Fatalf("list_application_tasks = %+v, want just %+v", got, task)
	}
	if strings.Join(got[0].Argv, " ") != strings.Join(argv, " ") {
		t.Errorf("argv = %+v, want %+v", got[0].Argv, argv)
	}

	none := callTool(t, cs, "list_application_tasks", deployArgs(emptyApp))
	if none.IsError {
		t.Fatalf("IsError, content = %v", none.Content)
	}
	var gotNone []model.ApplicationTask
	decode(t, none, &gotNone)
	if len(gotNone) != 0 {
		t.Errorf("list_application_tasks = %+v, want none for an application with no tasks", gotNone)
	}
}

// TestRunApplicationTaskTool drives run_application_task against a task
// named by id and by name, with a fake agent standing in for the host, and
// checks that a name matching no task comes back as a "not found" tool
// error rather than a protocol failure.
func TestRunApplicationTaskTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host := f.seed(t)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.ID})
	task := f.addTask(t, actor, app, "migrate", []string{"echo", "migrated"})

	fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "migrated", FinishedAt: time.Now()}
	})

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	t.Run("by id", func(t *testing.T) {
		args := deployArgs(app)
		args["task"] = task.ID
		res := callTool(t, cs, "run_application_task", args)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got model.CommandResult
		decode(t, res, &got)
		if !got.OK || got.Output != "migrated" {
			t.Errorf("CommandResult = %+v, want ok with output %q", got, "migrated")
		}
	})

	t.Run("by name", func(t *testing.T) {
		args := deployArgs(app)
		args["task"] = task.Name
		res := callTool(t, cs, "run_application_task", args)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got model.CommandResult
		decode(t, res, &got)
		if !got.OK {
			t.Errorf("CommandResult = %+v, want ok", got)
		}
	})

	t.Run("a name matching no task is not found", func(t *testing.T) {
		args := deployArgs(app)
		args["task"] = "does-not-exist"
		res := callTool(t, cs, "run_application_task", args)
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); !strings.Contains(text, "not found") {
			t.Errorf("content = %q, want it to contain %q", text, "not found")
		}
	})
}

// TestRuntimeActScope checks the runtime tools' half of the act wall: a
// read-only token is refused, with the same text every other act tool
// refuses with, on set_application_settings and run_application_task, while
// get_application_settings and list_application_tasks -- reads, not acts --
// still work for it.
func TestRuntimeActScope(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host := f.seed(t)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.ID})
	task := f.addTask(t, actor, app, "migrate", []string{"echo", "hi"})

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, reader)

	t.Run("set_application_settings forbidden", func(t *testing.T) {
		args := deployArgs(app)
		args["settings"] = map[string]any{}
		res := callTool(t, cs, "set_application_settings", args)
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("run_application_task forbidden", func(t *testing.T) {
		args := deployArgs(app)
		args["task"] = task.ID
		res := callTool(t, cs, "run_application_task", args)
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("get_application_settings still works", func(t *testing.T) {
		res := callTool(t, cs, "get_application_settings", deployArgs(app))
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
	})

	t.Run("list_application_tasks still works", func(t *testing.T) {
		res := callTool(t, cs, "list_application_tasks", deployArgs(app))
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got []model.ApplicationTask
		decode(t, res, &got)
		if len(got) != 1 || got[0].ID != task.ID {
			t.Errorf("list_application_tasks = %+v, want just %+v", got, task)
		}
	})
}

// TestRuntimeToolsAreRegistered checks that all four runtime tools are on
// the server's own list for a read-only token -- the catalogue every
// connecting client sees is the same whatever its scopes, since
// [mcpserver.NewServer] registers every tool regardless and only refuses an
// act tool at call time.
func TestRuntimeToolsAreRegistered(t *testing.T) {
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	got := make(map[string]bool, len(res.Tools))
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		got[tool.Name] = true
		names = append(names, tool.Name)
	}
	sort.Strings(names)

	for _, want := range []string{
		"get_application_settings", "set_application_settings", "list_application_tasks", "run_application_task",
	} {
		if !got[want] {
			t.Errorf("tools = %v, missing %q", names, want)
		}
	}
}

// TestRuntimeToolsRespectOrgBoundary is the tenancy wall from the MCP side
// for the runtime tools: a token of a second organization, naming the first
// organization's project, environment, application and task by id, gets the
// same "not found" any other unresolved name would -- never a peek at what
// those ids belong to.
func TestRuntimeToolsRespectOrgBoundary(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host := f.seed(t)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.ID})
	task := f.addTask(t, actor, app, "migrate", []string{"echo", "hi"})

	otherOrg, err := f.st.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	other := model.Principal{
		OrgID: otherOrg.ID,
		Token: &model.Token{Name: "other", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}

	server := mcpserver.NewServer(f.svc, other, "v-test", nil)
	cs := connect(t, server)

	settingsArgs := deployArgs(app)
	settingsArgs["settings"] = map[string]any{}
	taskArgs := deployArgs(app)
	taskArgs["task"] = task.ID

	tests := []struct {
		tool string
		args map[string]any
	}{
		{"get_application_settings", deployArgs(app)},
		{"set_application_settings", settingsArgs},
		{"list_application_tasks", deployArgs(app)},
		{"run_application_task", taskArgs},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); !strings.Contains(text, "not found") {
				t.Errorf("content = %q, want it to contain %q", text, "not found")
			}
		})
	}
}
