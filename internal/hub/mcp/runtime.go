package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// The runtime tools: an application's settings, and the tasks it has been
// given to run inside its own containers.
//
// There is no tool that defines a task, deliberately. Writing down what may
// run inside an application is authoring part of that application, which a
// person does through the API, the CLI or the dashboard; an AI operator runs
// what is already written down and can see exactly what that is. Both halves
// of that are visible here: list_application_tasks shows every task's argv,
// and run_application_task takes a task, never a command.

// settingsIn is set_application_settings' argument: the three names that
// find an application, and the settings to store on it.
type settingsIn struct {
	applicationIn
	Settings model.RuntimeSettings `json:"settings" jsonschema:"the settings, per compose service; replaces whatever is stored"`
}

// runTaskIn names one of an application's tasks.
type runTaskIn struct {
	applicationIn
	Task string `json:"task" jsonschema:"the task, by id or name, as list_application_tasks returns it"`
}

const descGetApplicationSettings = "Read an application's runtime settings: per compose service, its health " +
	"check, restart policy, CPU and memory limits, published ports, volumes, labels and any extra compose keys. " +
	"These are rendered into a compose override on the host by the next deploy, so what this returns is what " +
	"the application will run under, not necessarily what it is running under now."

// getApplicationSettings returns the settings stored on an application.
func (t *toolset) getApplicationSettings(ctx context.Context, _ *mcp.CallToolRequest,
	in applicationIn) (*mcp.CallToolResult, model.RuntimeSettings, error) {
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, model.RuntimeSettings{}, err
	}
	return nil, app.Settings, nil
}

const descSetApplicationSettings = "Replace an application's runtime settings, whole: whatever is not in the " +
	"call is removed. Requires the act scope and records an action event naming the caller. Nothing is deployed " +
	"by this -- the settings reach the hosts with the next deploy_application, which writes them into a compose " +
	"override beside the application's own compose file. A port, volume or health check that could not be " +
	"rendered is refused with the reason."

// setApplicationSettings checks the act scope and replaces the settings.
func (t *toolset) setApplicationSettings(ctx context.Context, _ *mcp.CallToolRequest,
	in settingsIn) (*mcp.CallToolResult, model.RuntimeSettings, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.RuntimeSettings{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.RuntimeSettings{}, err
	}
	updated, err := t.svc.SetApplicationSettings(ctx, t.caller(ctx), app, in.Settings)
	if err != nil {
		return nil, model.RuntimeSettings{}, t.toolErr(err, fmt.Sprintf("settings of %q", app.Name))
	}
	return nil, updated.Settings, nil
}

const descListApplicationTasks = "List an application's scheduled tasks: the name, the compose service, the " +
	"exact argv, the schedule, and how the last run ended. This is the whole of what run_application_task can " +
	"run -- there is no way to run anything else inside an application, or anything at all on a host."

// listApplicationTasks returns an application's tasks.
func (t *toolset) listApplicationTasks(ctx context.Context, _ *mcp.CallToolRequest,
	in applicationIn) (*mcp.CallToolResult, []model.ApplicationTask, error) {
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	tasks, err := t.svc.ListApplicationTasks(ctx, t.caller(ctx), app.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("tasks of %q", app.Name))
	}
	return nil, tasks, nil
}

const descRunApplicationTask = "Run one of an application's scheduled tasks now, inside the application's own " +
	"container on one of its hosts, and return what it printed. Requires the act scope and records a " +
	"task_succeeded or task_failed event naming the caller. It takes a task, never a command: what runs is the " +
	"argv stored on that task, which list_application_tasks shows. Answers that no host is reporting when the " +
	"application's hosts are all silent."

// runApplicationTask checks the act scope and runs one stored task.
func (t *toolset) runApplicationTask(ctx context.Context, _ *mcp.CallToolRequest,
	in runTaskIn) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.CommandResult{}, err
	}
	task, err := t.resolveTask(ctx, app, in.Task)
	if err != nil {
		return nil, model.CommandResult{}, err
	}
	res, err := t.svc.RunApplicationTask(ctx, t.caller(ctx), app, task)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("task %q", in.Task))
	}
	return nil, res, nil
}

// resolveTask finds one of an application's tasks by id or by name. A name is
// unique per application, which is what makes either usable -- the same rule
// a host, a project or a check follows.
func (t *toolset) resolveTask(ctx context.Context, app model.Application, idOrName string) (model.ApplicationTask, error) {
	task, err := t.svc.ApplicationTask(ctx, t.caller(ctx), app, idOrName)
	if err == nil {
		return task, nil
	}
	tasks, listErr := t.svc.ListApplicationTasks(ctx, t.caller(ctx), app.ID)
	if listErr != nil {
		return model.ApplicationTask{}, t.toolErr(listErr, fmt.Sprintf("tasks of %q", app.Name))
	}
	for _, candidate := range tasks {
		if candidate.Name == idOrName {
			return candidate, nil
		}
	}
	return model.ApplicationTask{}, t.toolErr(err, fmt.Sprintf("task %q", idOrName))
}
