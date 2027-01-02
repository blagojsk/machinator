package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Runbooks: a plan written down once, and carried out step by step behind a
// person's approval.
//
// Nothing here is a new capability. Every step is one of the act operations
// Service already offers, called through exactly the method the API and the
// tool for it call, so a runbook can do what its caller could have done one
// call at a time and nothing more. What it adds is order, a record of each
// step, and the gate below.
//
// **Approval is a person's act.** ApproveRun and RejectRun refuse a token
// outright, whatever scopes it carries: an AI operator proposes a plan and a
// person allows it, and a model that could approve its own plan would make the
// gate a formality. A person approves through the dashboard or the management
// CLI; POST /api/runbook-runs/{id}/approve exists so that a token asking is
// told 403 rather than left to guess.

// The errors a caller of this file distinguishes. Both wrap ErrForbidden, so
// the API answers 403 for either without a second list to keep in step.
var (
	// ErrApprovalIsAPersons is returned when a token asks to approve or
	// reject a run. It is not a missing scope: there is no scope that would
	// grant it.
	ErrApprovalIsAPersons = fmt.Errorf(
		"%w: approving a runbook run is a person's act — sign in to the dashboard or use the command line", ErrForbidden)
	// ErrApprovalNeedsOperator is returned when the signed-in person may
	// only read: the same role the dashboard's other writes need.
	ErrApprovalNeedsOperator = fmt.Errorf("%w: approving a runbook run needs the operator role or above", ErrForbidden)
)

// runbookStepGrace is how much longer than a step's own wait the run's context
// lives, so a step that times out records that it did rather than being
// cancelled underneath and recording nothing. It is deployGrace's twin.
const runbookStepGrace = 30 * time.Second

// runbookDeployPoll is how often a deploy step asks whether the deployment it
// queued has finished. A deploy answers before the work is done -- minutes of
// it -- and a runbook's next step must not start against a half-deployed
// application, so this is the one step that waits on a row rather than on a
// command.
const runbookDeployPoll = 2 * time.Second

// maxRunbookOutput bounds what one step's result keeps of a host's output.
// The whole of a deploy's build log is still on its own deployment row; a
// run is a record of what happened, not a second copy of every log.
const maxRunbookOutput = 4000

// ListRunbooks returns the organization's runbooks.
func (s *Service) ListRunbooks(ctx context.Context, p model.Principal) ([]model.Runbook, error) {
	return s.org(p).ListRunbooks(ctx)
}

// ResolveRunbook finds one runbook by id or by the name it was created with,
// which is unique inside one organization -- the same rule a host, a project
// or a check follows.
func (s *Service) ResolveRunbook(ctx context.Context, p model.Principal, idOrName string) (model.Runbook, error) {
	runbook, err := s.org(p).RunbookByID(ctx, idOrName)
	if err == nil {
		return runbook, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Runbook{}, err
	}
	return s.org(p).RunbookByName(ctx, idOrName)
}

// CreateRunbook stores a plan and records who wrote it down, with its steps
// in the event: what a runbook may do is the thing worth having written down,
// and it is written down when it is defined rather than when it runs.
func (s *Service) CreateRunbook(ctx context.Context, p model.Principal, r model.Runbook) (model.Runbook, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Runbook{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Runbook{}, err
	}
	r.CreatedBy = p.Actor()
	created, err := s.org(p).AddRunbook(ctx, r)
	if err != nil {
		return model.Runbook{}, err
	}
	s.action(ctx, p, created.Name, fmt.Sprintf("runbook %s added by %s: %s",
		created.Name, p.Actor(), describeSteps(created.Steps)))
	return created, nil
}

// UpdateRunbook replaces a runbook's name, description and steps whole. A
// plan with a run still waiting or in flight is refused with
// store.ErrRunbookInFlight: what a person approved is what runs, and a run
// names its plan rather than carrying a copy of it.
func (s *Service) UpdateRunbook(ctx context.Context, p model.Principal, idOrName string, r model.Runbook) (model.Runbook, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Runbook{}, err
	}
	existing, err := s.ResolveRunbook(ctx, p, idOrName)
	if err != nil {
		return model.Runbook{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Runbook{}, err
	}
	r.ID = existing.ID
	updated, err := s.org(p).UpdateRunbook(ctx, r)
	if err != nil {
		return model.Runbook{}, err
	}
	s.action(ctx, p, updated.Name, fmt.Sprintf("runbook %s changed by %s: %s",
		updated.Name, p.Actor(), describeSteps(updated.Steps)))
	return updated, nil
}

// DeleteRunbook removes a runbook and, with it, the record of its runs. It is
// refused while a run of it is waiting or in flight, under the same rule
// UpdateRunbook follows -- deleting a waiting run would take the alert saying
// somebody has to decide on it along with the row.
func (s *Service) DeleteRunbook(ctx context.Context, p model.Principal, idOrName string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	runbook, err := s.ResolveRunbook(ctx, p, idOrName)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteRunbook(ctx, runbook.ID); err != nil {
		return err
	}
	s.action(ctx, p, runbook.Name, fmt.Sprintf("runbook %s removed by %s", runbook.Name, p.Actor()))
	return nil
}

// RunbookRuns returns runs, newest first. runbookIDOrName empty is every run
// in the organization.
func (s *Service) RunbookRuns(ctx context.Context, p model.Principal, runbookIDOrName string, limit int) ([]model.RunbookRun, error) {
	var id string
	if runbookIDOrName != "" {
		runbook, err := s.ResolveRunbook(ctx, p, runbookIDOrName)
		if err != nil {
			return nil, err
		}
		id = runbook.ID
	}
	return s.org(p).ListRunbookRuns(ctx, id, limit)
}

// RunbookRun returns one run, its results included.
func (s *Service) RunbookRun(ctx context.Context, p model.Principal, id string) (model.RunbookRun, error) {
	return s.org(p).RunbookRunByID(ctx, id)
}

// PendingRunbookRunCount is how many runs are waiting for a person, which is
// what the dashboard's nav badge shows on every page.
func (s *Service) PendingRunbookRunCount(ctx context.Context, p model.Principal) (int, error) {
	return s.org(p).CountPendingRunbookRuns(ctx)
}

// PendingRunbookRuns returns the runs waiting for a person, oldest first. It
// is its own read and not a filter over RunbookRuns: a run nobody has decided
// is exactly the one a page of the newest runs would eventually lose, and
// losing it would hide the decision somebody still has to make.
func (s *Service) PendingRunbookRuns(ctx context.Context, p model.Principal) ([]model.RunbookRun, error) {
	return s.org(p).ListPendingRunbookRuns(ctx)
}

// StartRunbook asks for one run of a runbook. It answers with the run before
// any of it has happened: a run waiting for a person is the usual case, and
// even one that starts at once takes as long as its steps do.
//
// A plan with any step marked needs_approval waits, and says so through the
// sink as a runbook_pending event, so a route notifies whoever has to decide.
// A plan where every step says otherwise -- which is never the default, since
// a step that did not mention approval asks for it -- is approved by the same
// call that asked for it: what it does, its caller could have done one act
// call at a time with the same scope.
func (s *Service) StartRunbook(ctx context.Context, p model.Principal, idOrName string) (model.RunbookRun, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.RunbookRun{}, err
	}
	runbook, err := s.ResolveRunbook(ctx, p, idOrName)
	if err != nil {
		return model.RunbookRun{}, err
	}
	if err := s.checkStepReach(ctx, p, runbook); err != nil {
		return model.RunbookRun{}, err
	}
	if err := refuseAct(); err != nil {
		return model.RunbookRun{}, err
	}
	// Validated again on the way out: a row written by an older build, or
	// edited in the database by hand, is refused before a step reaches a
	// host rather than after.
	if err := runbook.Validate(); err != nil {
		return model.RunbookRun{}, err
	}
	approvedBy := ""
	if !runbook.NeedsApproval() {
		approvedBy = p.Actor()
	}
	run, err := s.org(p).AddRunbookRun(ctx, runbook.ID, p.Actor(), approvedBy)
	if err != nil {
		return model.RunbookRun{}, err
	}
	if approvedBy == "" {
		s.emit(ctx, p.OrgID, model.Event{
			Kind:    model.EventRunbookPending,
			Subject: runbook.Name,
			Message: fmt.Sprintf("run %s of runbook %s requested by %s needs approval: %s",
				run.ID, runbook.Name, p.Actor(), describeSteps(runbook.Steps)),
			Severity: model.Warning,
			Actor:    p.Actor(),
		})
		return run, nil
	}
	s.action(ctx, p, runbook.Name, fmt.Sprintf("run %s of runbook %s started by %s: no step needs approval",
		run.ID, runbook.Name, p.Actor()))
	s.startRunbookRun(ctx, run)
	return run, nil
}

// ApproveRun allows a run, and is a person's call only. The refusal for a
// token is not a missing scope but the point of the gate: an AI operator
// proposes and a person decides.
func (s *Service) ApproveRun(ctx context.Context, p model.Principal, id string) (model.RunbookRun, error) {
	if err := approverOf(p); err != nil {
		return model.RunbookRun{}, err
	}
	runbook, run, err := s.runWithRunbook(ctx, p, id)
	if err != nil {
		return model.RunbookRun{}, err
	}
	if err := s.checkStepReach(ctx, p, runbook); err != nil {
		return model.RunbookRun{}, err
	}
	if err := refuseAct(); err != nil {
		return model.RunbookRun{}, err
	}
	approved, err := s.org(p).ApproveRunbookRun(ctx, run.ID, p.Actor())
	if err != nil {
		return model.RunbookRun{}, err
	}
	s.action(ctx, p, runbook.Name, fmt.Sprintf("run %s of runbook %s approved by %s", approved.ID, runbook.Name, p.Actor()))
	s.decided(ctx, p, runbook, approved, "approved")
	s.startRunbookRun(ctx, approved)
	return approved, nil
}

// RejectRun ends a run nobody allowed, under the same rule ApproveRun follows.
func (s *Service) RejectRun(ctx context.Context, p model.Principal, id string) (model.RunbookRun, error) {
	if err := approverOf(p); err != nil {
		return model.RunbookRun{}, err
	}
	runbook, run, err := s.runWithRunbook(ctx, p, id)
	if err != nil {
		return model.RunbookRun{}, err
	}
	rejected, err := s.org(p).RejectRunbookRun(ctx, run.ID, p.Actor())
	if err != nil {
		return model.RunbookRun{}, err
	}
	s.action(ctx, p, runbook.Name, fmt.Sprintf("run %s of runbook %s rejected by %s", rejected.ID, runbook.Name, p.Actor()))
	s.decided(ctx, p, runbook, rejected, "rejected")
	return rejected, nil
}

// decided emits the event that resolves the pending run's alert. It is the
// "up" kind runbook_pending is paired with in alerting, and it is a second
// event beside the action above because the two answer different questions:
// the action is the audit record of who decided, and this is what stops a
// channel being told, every time it is offered one, that somebody still has
// to look.
func (s *Service) decided(ctx context.Context, p model.Principal, runbook model.Runbook,
	run model.RunbookRun, outcome string) {
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventRunbookDecided,
		Subject:  runbook.Name,
		Message:  fmt.Sprintf("run %s of runbook %s %s by %s", run.ID, runbook.Name, outcome, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
}

// checkStepReach refuses a principal that may not operate on an application one of the runbook's steps names. The
// run itself acts with a reach of everything, so the check is made for the person who asks and the person who
// approves, each against their own reach.
func (s *Service) checkStepReach(ctx context.Context, p model.Principal, runbook model.Runbook) error {
	if p.Reach.All() {
		return nil
	}
	for _, step := range runbook.Steps {
		switch step.Kind {
		case model.StepDeployApplication, model.StepRollbackApplication, model.StepRunApplicationTask:
			if err := s.mayOperateApplication(ctx, p, step.Application); err != nil {
				return err
			}
		}
	}
	return nil
}

// approverOf is the gate itself, in one place so both halves of it are one
// decision: a token may not approve at all, and a signed-in person may only
// if their role is the one the dashboard's other writes need.
func approverOf(p model.Principal) error {
	if p.User == nil {
		return ErrApprovalIsAPersons
	}
	switch p.Role {
	case model.RoleOwner, model.RoleAdmin, model.RoleOperator:
		return nil
	}
	return ErrApprovalNeedsOperator
}

// runWithRunbook reads a run and the plan it is a run of, so a message can
// name the runbook and not only an id.
func (s *Service) runWithRunbook(ctx context.Context, p model.Principal, id string) (model.Runbook, model.RunbookRun, error) {
	run, err := s.org(p).RunbookRunByID(ctx, id)
	if err != nil {
		return model.Runbook{}, model.RunbookRun{}, err
	}
	runbook, err := s.org(p).RunbookByID(ctx, run.RunbookID)
	if err != nil {
		return model.Runbook{}, model.RunbookRun{}, err
	}
	return runbook, run, nil
}

// startRunbookRun carries out one approved run on a goroutine of its own,
// detached from whatever request approved it: the request is about to be
// answered and the steps take as long as the hosts need.
func (s *Service) startRunbookRun(ctx context.Context, run model.RunbookRun) {
	runCtx := context.WithoutCancel(ctx)
	go s.executeRunbookRun(runCtx, run)
}

// executeRunbookRun claims the run and works through its steps in order,
// stopping at the first failure. A run it cannot claim is one another
// dispatch -- or another hub -- already took, which is what the claim is for.
func (s *Service) executeRunbookRun(ctx context.Context, queued model.RunbookRun) {
	org := s.st.Org(queued.OrgID)
	run, err := org.ClaimRunbookRun(ctx, queued.ID)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		s.log.Error("hub: claim runbook run", "run", queued.ID, "error", err)
		return
	}
	s.publishWork(run.OrgID, WorkRunbookRun, run.ID, string(model.RunRunning), false)
	runbook, err := org.RunbookByID(ctx, run.RunbookID)
	if err != nil {
		s.finishRunbookRun(ctx, run, model.Runbook{}, model.RunFailed, "the runbook it names is gone")
		return
	}
	p := runPrincipal(run)
	for _, step := range runbook.Steps {
		res, err := s.runStep(ctx, p, step)
		if err != nil {
			// The plumbing failed -- a host that is not polling, an
			// application that is gone -- which is the step's own outcome
			// and not a reason to lose the record of it.
			res = model.CommandResult{OK: false, Output: s.storedText(err, "the step", "run", run.ID)}
		}
		if _, err := org.AppendRunbookRunResult(ctx, run.ID, model.RunbookStepResult{
			Step:       step,
			OK:         res.OK,
			Output:     s.stepResultOutput(step, res),
			FinishedAt: s.now(),
		}); err != nil {
			s.log.Error("hub: record runbook step", "run", run.ID, "error", err)
			return
		}
		stepState := WorkStepSucceeded
		if !res.OK {
			stepState = WorkStepFailed
		}
		s.publishWork(run.OrgID, WorkRunbookRun, run.ID, stepState, false)
		if !res.OK {
			s.finishRunbookRun(ctx, run, runbook, model.RunFailed, step.Describe())
			return
		}
	}
	s.finishRunbookRun(ctx, run, runbook, model.RunSucceeded, "")
}

// runStep carries out one step, each through exactly the Service method the
// API and the tool for that operation call. The switch is the whole
// vocabulary; model.RunbookStep.Validate has already refused anything else,
// and the default here is what would catch a kind added to one and not the
// other.
func (s *Service) runStep(ctx context.Context, p model.Principal, step model.RunbookStep) (model.CommandResult, error) {
	one, cancel := context.WithTimeout(ctx, s.stepTimeout(step)+runbookStepGrace)
	defer cancel()
	switch step.Kind {
	case model.StepRestartUnit, model.StepStartUnit, model.StepStopUnit, model.StepEnableUnit, model.StepDisableUnit:
		host, err := s.ResolveHost(one, p, step.Host)
		if err != nil {
			return model.CommandResult{}, err
		}
		act := map[model.RunbookStepKind]func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error){
			model.StepRestartUnit: s.RestartUnit, model.StepStartUnit: s.StartUnit, model.StepStopUnit: s.StopUnit,
			model.StepEnableUnit: s.EnableUnit, model.StepDisableUnit: s.DisableUnit,
		}
		return act[step.Kind](one, p, host, step.Unit)
	case model.StepRestartContainer, model.StepStartContainer, model.StepStopContainer:
		host, err := s.ResolveHost(one, p, step.Host)
		if err != nil {
			return model.CommandResult{}, err
		}
		act := map[model.RunbookStepKind]func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error){
			model.StepRestartContainer: s.RestartContainer, model.StepStartContainer: s.StartContainer,
			model.StepStopContainer: s.StopContainer,
		}
		return act[step.Kind](one, p, host, step.Container)
	case model.StepRunCleanup:
		host, err := s.ResolveHost(one, p, step.Host)
		if err != nil {
			return model.CommandResult{}, err
		}
		return s.RunCleanup(one, p, host, step.Kinds)
	case model.StepUpdateAgent:
		host, err := s.ResolveHost(one, p, step.Host)
		if err != nil {
			return model.CommandResult{}, err
		}
		return s.UpdateAgent(one, p, host, step.Version)
	case model.StepDeployApplication:
		app, err := s.Application(one, p, step.Application)
		if err != nil {
			return model.CommandResult{}, err
		}
		// A runbook deploys the application's own ref: the plan names the
		// application, never a commit, so what was approved is what runs.
		queued, err := s.Deploy(one, p, app, "", p.Actor())
		if err != nil {
			return model.CommandResult{}, err
		}
		return s.waitForDeployments(one, p, queued)
	case model.StepRollbackApplication:
		app, err := s.Application(one, p, step.Application)
		if err != nil {
			return model.CommandResult{}, err
		}
		queued, err := s.Rollback(one, p, app, step.To, p.Actor())
		if err != nil {
			return model.CommandResult{}, err
		}
		return s.waitForDeployments(one, p, queued)
	case model.StepRunApplicationTask:
		app, err := s.Application(one, p, step.Application)
		if err != nil {
			return model.CommandResult{}, err
		}
		task, err := s.ApplicationTask(one, p, app, step.Task)
		if err != nil {
			return model.CommandResult{}, err
		}
		return s.RunApplicationTask(one, p, app, task)
	}
	return model.CommandResult{}, fmt.Errorf("%w: %q is not a step kind", model.ErrInvalidRunbook, step.Kind)
}

// stepTimeout is how long one step may take, which is the bound the operation
// it names already carries.
func (s *Service) stepTimeout(step model.RunbookStep) time.Duration {
	switch step.Kind {
	case model.StepUpdateAgent:
		return s.updateTimeout
	case model.StepDeployApplication, model.StepRollbackApplication:
		return s.deployTimeout + deployGrace
	case model.StepRunApplicationTask:
		return taskTimeout
	}
	return s.commandTimeout
}

// waitForDeployments waits for the rows a deploy step queued to reach an
// outcome. A deploy answers 202 before the work starts, and a runbook's next
// step would otherwise run against an application still being replaced: this
// is the one step that waits on a row rather than on a command.
func (s *Service) waitForDeployments(ctx context.Context, p model.Principal, queued []model.Deployment) (model.CommandResult, error) {
	ticker := time.NewTicker(runbookDeployPoll)
	defer ticker.Stop()
	for {
		done := 0
		var lines []string
		ok := true
		for _, row := range queued {
			current, err := s.Deployment(ctx, p, row.ID)
			if err != nil {
				return model.CommandResult{}, err
			}
			switch current.Status {
			case model.DeploymentSucceeded:
				done++
				lines = append(lines, fmt.Sprintf("deployment %d on %s succeeded", current.Number, current.HostID))
			case model.DeploymentFailed:
				done++
				ok = false
				lines = append(lines, fmt.Sprintf("deployment %d on %s failed", current.Number, current.HostID))
			}
		}
		if done == len(queued) {
			return model.CommandResult{OK: ok, Output: strings.Join(lines, "\n")}, nil
		}
		select {
		case <-ctx.Done():
			// The step's own budget ran out. The deployments go on --
			// nothing cancels a host mid-deploy -- and the run says it
			// stopped waiting rather than that they failed.
			return model.CommandResult{OK: false, Output: "the deploy did not finish inside the step's own time"}, nil
		case <-ticker.C:
		}
	}
}

// finishRunbookRun records how a run ended and says so as an event. failed
// names the step that stopped it, which is what makes the event worth reading
// on its own.
func (s *Service) finishRunbookRun(ctx context.Context, run model.RunbookRun, runbook model.Runbook,
	status model.RunStatus, failedStep string) {
	if _, err := s.st.Org(run.OrgID).FinishRunbookRun(ctx, run.ID, status); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("hub: finish runbook run", "run", run.ID, "error", err)
		}
		return
	}
	kind, severity := model.EventRunbookSucceeded, model.Info
	message := fmt.Sprintf("run %s of runbook %s succeeded", run.ID, runbook.Name)
	if status == model.RunFailed {
		kind, severity = model.EventRunbookFailed, model.Warning
		message = fmt.Sprintf("run %s of runbook %s failed at %s", run.ID, runbook.Name, failedStep)
	}
	s.emit(ctx, run.OrgID, model.Event{
		Kind:     kind,
		Subject:  runbook.Name,
		Message:  message,
		Severity: severity,
		Actor:    run.ApprovedBy,
	})
	s.publishWork(run.OrgID, WorkRunbookRun, run.ID, string(status), true)
}

// dispatchRunbookRuns picks up the runs no request handed over: one approved
// through the management CLI, which writes to the database and has no command
// channel of its own, and one an approval left behind while the hub was down.
func (s *Service) dispatchRunbookRuns(ctx context.Context) {
	approved, err := s.st.Across().ApprovedRunbookRunsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list approved runbook runs", "error", err)
		return
	}
	for _, run := range approved {
		s.startRunbookRun(ctx, run)
	}
}

// failRunningRunbookRuns ends every run left running when this hub started.
// A run is carried out by one hub's goroutine and nothing else: the goroutine
// went with the process, so the run did not finish and nothing is coming to
// finish it. Unlike a deployment, whose reaper waits out the deploy timeout
// first, this runs once at startup -- a hub in flight is the only thing that
// legitimately holds a running row, so the sweep assumes one hub per database
// for runbooks and says so in the ai-operations spec.
func (s *Service) failRunningRunbookRuns(ctx context.Context) {
	// The store answers in bounded batches, and every row this loop reads is
	// one it then finishes, so asking again until nothing comes back leaves
	// none behind however many a stopped hub was carrying out. A run whose
	// plan cannot be read is finished anyway rather than skipped: skipping it
	// would be the one way this loop could ask for the same row for ever.
	for range maxRunbookSweeps {
		running, err := s.st.Across().RunningRunbookRunsAcrossOrganizations(ctx)
		if err != nil {
			s.log.Error("hub: list running runbook runs", "error", err)
			return
		}
		if len(running) == 0 {
			return
		}
		for _, run := range running {
			runbook, err := s.st.Org(run.OrgID).RunbookByID(ctx, run.RunbookID)
			if err != nil {
				s.log.Error("hub: runbook of run", "run", run.ID, "error", err)
			}
			s.finishRunbookRun(ctx, run, runbook, model.RunFailed,
				fmt.Sprintf("step %d: the hub stopped while this run was in flight", run.CurrentStep+1))
		}
	}
	s.log.Warn("hub: runs left running after the startup sweep gave up", "sweeps", maxRunbookSweeps)
}

// maxRunbookSweeps bounds the startup sweep's own loop. A row it finishes
// never comes back, so this is only ever reached if the store keeps handing
// back rows nothing can finish -- at which point looping for ever would be
// the worse of the two failures.
const maxRunbookSweeps = 50

// runPrincipal is what a run's steps are carried out as: the run's own
// organization, and the person who approved it as the actor of every event
// they leave. It presents no credential because the credential was presented
// when the approval was recorded -- what is left is the hub doing what a
// person already allowed, and the event log should say whose decision it was.
func runPrincipal(run model.RunbookRun) model.Principal {
	return model.Principal{
		OrgID: run.OrgID,
		User:  &model.User{Email: run.ApprovedBy},
		Role:  model.RoleOperator,
		Reach: model.ReachAll(),
	}
}

// stepOutput is what a step's result kept: what the tool printed, or, when
// the tool itself failed, its error ahead of whatever it managed to print.
func stepOutput(res model.CommandResult) string {
	if res.OK || res.Error == "" {
		return res.Output
	}
	return strings.TrimSpace(res.Error + "\n" + res.Output)
}

// trimRunbookOutput bounds what a step's result keeps, saying so where it cut.
func trimRunbookOutput(out string) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return "(no output)"
	}
	if len(out) > maxRunbookOutput {
		return out[:maxRunbookOutput] + "… (truncated)"
	}
	return out
}

// describeSteps renders a plan for one event message.
func describeSteps(steps []model.RunbookStep) string {
	parts := make([]string, 0, len(steps))
	for _, step := range steps {
		parts = append(parts, step.Describe())
	}
	return strings.Join(parts, "; ")
}

// stepResultOutput is what a step's result keeps. The three application kinds keep only their outcome line: what a
// deploy log or a task printed may be a secret, and a runbook result is shown to everyone who may read runbooks.
func (s *Service) stepResultOutput(step model.RunbookStep, res model.CommandResult) string {
	switch step.Kind {
	case model.StepDeployApplication, model.StepRollbackApplication:
		if res.OK {
			return "succeeded"
		}
		return "failed"
	case model.StepRunApplicationTask:
		if res.OK {
			return "task succeeded"
		}
		return "task failed"
	}
	return trimRunbookOutput(stepOutput(res))
}
