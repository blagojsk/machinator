package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// The runbook tools: a plan of the fleet's own act operations, written down
// once and carried out in order.
//
// There is no approve tool, deliberately. A run whose plan asks for approval
// waits for a person, exactly as StartRunbook documents, and the gate stays a
// gate only if nothing here can open it: create_runbook and start_runbook are
// the whole of what this file offers, and reading a run back is
// get_runbook_run's job, not a side effect of asking for one.

// createRunbookIn is create_runbook's argument: a plan of act operations to
// carry out in order.
type createRunbookIn struct {
	Name        string              `json:"name" jsonschema:"the runbook's name, unique inside the organization"`
	Description string              `json:"description,omitempty" jsonschema:"what the runbook is for, for whoever reads the list next"`
	Steps       []model.RunbookStep `json:"steps" jsonschema:"the plan's steps, carried out in order: each is {kind, its targets, needs_approval}, kind one of restart_unit, start_unit, stop_unit, enable_unit, disable_unit, restart_container, start_container, stop_container, run_cleanup, deploy_application, rollback_application, run_application_task, update_agent"`
}

const descCreateRunbook = "Create a runbook: a plan of act operations somebody wrote down, carried out in order " +
	"and stopping at the first failure once a run of it starts. Requires the act scope and records an action " +
	"event naming the caller. Nothing runs by this -- start_runbook is what carries out the plan."

// createRunbook checks the act scope and stores the plan.
func (t *toolset) createRunbook(ctx context.Context, _ *mcp.CallToolRequest, in createRunbookIn) (*mcp.CallToolResult, model.Runbook, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Runbook{}, err
	}
	created, err := t.svc.CreateRunbook(ctx, t.caller(ctx), model.Runbook{
		Name:        in.Name,
		Description: in.Description,
		Steps:       in.Steps,
	})
	if err != nil {
		return nil, model.Runbook{}, t.toolErr(err, fmt.Sprintf("runbook %q", in.Name))
	}
	return nil, created, nil
}

const descListRunbooks = "List the organization's runbooks: a runbook is a plan of act operations somebody wrote " +
	"down, and every step of it is visible here, exactly as it was written. Nothing here runs one -- " +
	"start_runbook is what does."

// listRunbooks returns the organization's runbooks.
func (t *toolset) listRunbooks(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Runbook, error) {
	runbooks, err := t.svc.ListRunbooks(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "runbooks")
	}
	return nil, runbooks, nil
}

// startRunbookIn is start_runbook's argument: which runbook to run.
type startRunbookIn struct {
	Runbook string `json:"runbook" jsonschema:"the runbook's id or the name it was created with, as returned by list_runbooks"`
}

const descStartRunbook = "Start one run of a runbook, by id or name. Requires the act scope. This answers with a " +
	"run that is usually waiting for a person to approve it -- a step is approved by a person through the " +
	"dashboard or the command line, never by a tool, and there is deliberately no approve tool. Read the run back " +
	"with get_runbook_run to see whether it was allowed and how it went. A call with a progress token follows a " +
	"run of a runbook none of whose steps needs approval as the work moves, and answers when it ends or after " +
	"10 minutes; a run that waits for a person is answered at once."

// startRunbook checks the act scope and asks for one run of the runbook.
func (t *toolset) startRunbook(ctx context.Context, req *mcp.CallToolRequest, in startRunbookIn) (*mcp.CallToolResult, model.RunbookRun, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.RunbookRun{}, err
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	steps := 0
	if progress.active() {
		// Decided on the runbook and never on the run's status, which is
		// pending_approval for every run at insertion.
		runbook, err := t.svc.ResolveRunbook(ctx, t.caller(ctx), in.Runbook)
		if err != nil {
			return nil, model.RunbookRun{}, t.toolErr(err, fmt.Sprintf("runbook %q", in.Runbook))
		}
		if runbook.NeedsApproval() {
			progress.close()
			progress = nil
		}
		steps = len(runbook.Steps)
	}
	run, err := t.svc.StartRunbook(ctx, t.caller(ctx), in.Runbook)
	if err != nil {
		return nil, model.RunbookRun{}, t.toolErr(err, fmt.Sprintf("runbook %q", in.Runbook))
	}
	if !progress.active() {
		return nil, run, nil
	}
	return nil, t.followRun(ctx, progress, run, steps), nil
}

// getRunbookRunIn is get_runbook_run's argument: which run to read.
type getRunbookRunIn struct {
	Run string `json:"run" jsonschema:"the run's id, as start_runbook returns it"`
}

const descGetRunbookRun = "Read back one run of a runbook: its status, who requested it and who approved it, and " +
	"each executed step's own output, in order -- so it carries how far the run got as well as what happened " +
	"along the way."

// getRunbookRun returns one run with its results.
func (t *toolset) getRunbookRun(ctx context.Context, _ *mcp.CallToolRequest, in getRunbookRunIn) (*mcp.CallToolResult, model.RunbookRun, error) {
	run, err := t.svc.RunbookRun(ctx, t.caller(ctx), in.Run)
	if err != nil {
		return nil, model.RunbookRun{}, t.toolErr(err, fmt.Sprintf("run %q", in.Run))
	}
	return nil, run, nil
}

// runbookIn names one runbook.
type runbookIn struct {
	Runbook string `json:"runbook" jsonschema:"the runbook's id or the name it was created with, as list_runbooks returns it"`
}

const descGetRunbook = "Return one runbook by id or name, every step of it exactly as it was written."

// getRunbook resolves one runbook.
func (t *toolset) getRunbook(ctx context.Context, _ *mcp.CallToolRequest, in runbookIn) (*mcp.CallToolResult, model.Runbook, error) {
	runbook, err := t.svc.ResolveRunbook(ctx, t.caller(ctx), in.Runbook)
	if err != nil {
		return nil, model.Runbook{}, t.toolErr(err, fmt.Sprintf("runbook %q", in.Runbook))
	}
	return nil, runbook, nil
}

// updateRunbookIn is update_runbook's argument: which runbook, and then
// create_runbook's own fields.
type updateRunbookIn struct {
	Runbook string `json:"runbook" jsonschema:"the runbook to replace, by id or name"`
	createRunbookIn
}

const descUpdateRunbook = "Replace a runbook whole with the name, description and steps given. Requires the act " +
	"scope and records an action event naming the caller. It is refused while a run of it is outstanding: decide " +
	"the run first. Nothing runs by this."

// updateRunbook checks the act scope and rewrites one runbook.
func (t *toolset) updateRunbook(ctx context.Context, _ *mcp.CallToolRequest, in updateRunbookIn) (*mcp.CallToolResult, model.Runbook, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Runbook{}, err
	}
	updated, err := t.svc.UpdateRunbook(ctx, t.caller(ctx), in.Runbook, model.Runbook{
		Name: in.Name, Description: in.Description, Steps: in.Steps,
	})
	if err != nil {
		return nil, model.Runbook{}, t.requestErr(err, fmt.Sprintf("runbook %q", in.Runbook))
	}
	return nil, updated, nil
}

const descDeleteRunbook = "Delete a runbook; its runs go with it. Requires the act scope and records an action " +
	"event naming the caller. It is refused while one of its runs is outstanding."

// deleteRunbook checks the act scope and removes one runbook.
func (t *toolset) deleteRunbook(ctx context.Context, _ *mcp.CallToolRequest, in runbookIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteRunbook(ctx, t.caller(ctx), in.Runbook); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("runbook %q", in.Runbook))
	}
	return nil, struct{}{}, nil
}

// listRunbookRunsIn is list_runbook_runs' argument.
type listRunbookRunsIn struct {
	Runbook string `json:"runbook,omitempty" jsonschema:"only this runbook's runs, by id or name; omit for every run"`
	Limit   int    `json:"limit,omitempty" jsonschema:"how many to return, newest first; default 100"`
}

const descListRunbookRuns = "List runs of the organization's runbooks, newest first, optionally of one runbook. " +
	"get_runbook_run is where a run's own output is."

// listRunbookRuns returns runs, newest first.
func (t *toolset) listRunbookRuns(ctx context.Context, _ *mcp.CallToolRequest, in listRunbookRunsIn) (*mcp.CallToolResult, []model.RunbookRun, error) {
	runs, err := t.svc.RunbookRuns(ctx, t.caller(ctx), in.Runbook, in.Limit)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("runs of runbook %q", in.Runbook))
	}
	return nil, orEmpty(runs), nil
}
