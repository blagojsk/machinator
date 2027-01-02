package hub

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// An application's scheduled tasks, and the sweep that runs the ones that are
// due.
//
// A task is part of an application's definition, written down once and run by
// id afterwards. Nothing in this file takes a command from a caller: the argv
// reaches an agent because the hub read it out of the row the id named, which
// is the whole of the distinction from the arbitrary-command endpoint
// machinator does not have and will not grow.

// taskInterval is how often the hub looks for tasks that are due. It matches
// the shortest schedule a task may carry, so "every 1m" means what it says
// and nothing coarser is ever late by more than a tick.
const taskInterval = time.Minute

// taskTimeout bounds one run of a task. It is longer than the agent's own
// bound on the same command, so the hub is still waiting when the agent gives
// up and records why -- exactly as a deploy's two bounds are arranged.
const taskTimeout = 5 * time.Minute

// maxTaskOutput is how much of a task's output an event carries. The whole of
// it is in the command result the caller of RunApplicationTask gets; the
// event log is a log of what happened and not a place to keep a build's worth
// of text per run.
const maxTaskOutput = 2000

// ErrNoOnlineHost is returned when an application's hosts are all silent:
// there is nowhere to run the task, and the task stays due rather than being
// marked as having run.
var ErrNoOnlineHost = errors.New("no host of this application is reporting")

// ListApplicationTasks returns an application's tasks.
func (s *Service) ListApplicationTasks(ctx context.Context, p model.Principal, applicationID string) ([]model.ApplicationTask, error) {
	if _, err := s.Application(ctx, p, applicationID); err != nil {
		return nil, err
	}
	return s.org(p).ListApplicationTasks(ctx, applicationID)
}

// ListAllApplicationTasks returns every task in the organization. It is the
// projects page's own read: one call for a fleet, grouped in Go, rather than
// one per application.
func (s *Service) ListAllApplicationTasks(ctx context.Context, p model.Principal) ([]model.ApplicationTask, error) {
	tasks, err := s.org(p).ListAllApplicationTasks(ctx)
	if err != nil || p.Reach.All() {
		return tasks, err
	}
	projects, err := s.applicationProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	kept := make([]model.ApplicationTask, 0, len(tasks))
	for _, task := range tasks {
		if p.Reach.Reaches(projects[task.ApplicationID]) {
			kept = append(kept, task)
		}
	}
	return kept, nil
}

// ApplicationTask returns one task of one application. A task of another
// application is not this one's, and saying so here is what keeps a path that
// names both consistent -- the same rule a rollback target follows.
func (s *Service) ApplicationTask(ctx context.Context, p model.Principal, app model.Application, id string) (model.ApplicationTask, error) {
	if err := reaches(p, app.ProjectID); err != nil {
		return model.ApplicationTask{}, err
	}
	task, err := s.org(p).ApplicationTaskByID(ctx, id)
	if err != nil {
		return model.ApplicationTask{}, err
	}
	if task.ApplicationID != app.ID {
		return model.ApplicationTask{}, fmt.Errorf("task %q: %w", id, store.ErrNotFound)
	}
	return task, nil
}

// AddApplicationTask stores a task on an application and records who added
// it, with the argv in the event: what a task may run is the thing worth
// having written down, and it is written down when it is defined rather than
// when it runs.
func (s *Service) AddApplicationTask(ctx context.Context, p model.Principal, app model.Application,
	task model.ApplicationTask) (model.ApplicationTask, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return model.ApplicationTask{}, err
	}
	if err := refuseAct(); err != nil {
		return model.ApplicationTask{}, err
	}
	task.ApplicationID = app.ID
	if err := task.Validate(); err != nil {
		return model.ApplicationTask{}, err
	}
	created, err := s.org(p).AddApplicationTask(ctx, task)
	if err != nil {
		return model.ApplicationTask{}, err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("task %s added to %s by %s: %s (%s)",
		created.Name, app.Name, p.Actor(), quoteArgv(created.Argv), created.Schedule))
	return created, nil
}

// DeleteApplicationTask removes one of an application's tasks and records who
// removed it.
func (s *Service) DeleteApplicationTask(ctx context.Context, p model.Principal, app model.Application, id string) error {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return err
	}
	task, err := s.ApplicationTask(ctx, p, app, id)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteApplicationTask(ctx, task.ID); err != nil {
		return err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("task %s removed from %s by %s", task.Name, app.Name, p.Actor()))
	return nil
}

// RunApplicationTask runs one stored task now, on one of the application's
// hosts, and records how it went. The result is the command's own: the error
// is the plumbing -- an application on no hosts, none of them reporting, an
// agent that never answered -- and the result is what the task itself had to
// say.
func (s *Service) RunApplicationTask(ctx context.Context, p model.Principal, app model.Application,
	task model.ApplicationTask) (model.CommandResult, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return model.CommandResult{}, err
	}
	if err := refuseAct(); err != nil {
		return model.CommandResult{}, err
	}
	return s.runTask(ctx, app, task, p.Actor())
}

// runTask is the one path a task ever runs through, whether a request asked
// for it or the sweep found it due. actor is "" for the sweep's own runs,
// which is what tells them apart in the event log.
func (s *Service) runTask(ctx context.Context, app model.Application, task model.ApplicationTask,
	actor string) (model.CommandResult, error) {
	org := s.st.Org(app.OrgID)
	host, err := s.taskHost(ctx, org, app)
	if err != nil {
		return model.CommandResult{}, err
	}
	cmd, err := s.taskCommand(ctx, org, app, task)
	if err != nil {
		return model.CommandResult{}, err
	}
	res, err := s.runCommand(ctx, host, cmd, taskTimeout)
	if err != nil {
		return model.CommandResult{}, err
	}
	s.finishTask(ctx, org, host, app, task, actor, res)
	return res, nil
}

// taskHost is where a task runs: the first host the application names that is
// reporting.
//
// One host and not all of them. A task is a job the application has to do --
// a migration, a nightly report -- and doing it once per host is doing it
// twice; the event names which host ran it, so an operator can always see
// where it happened.
func (s *Service) taskHost(ctx context.Context, org *store.OrgStore, app model.Application) (model.Host, error) {
	if len(app.Hosts) == 0 {
		return model.Host{}, fmt.Errorf("%s: %w", app.Name, ErrNoHosts)
	}
	for _, id := range app.Hosts {
		host, err := org.HostByID(ctx, id)
		if err != nil {
			continue // a host removed since leaves an id that matches nothing
		}
		if host.Online {
			return host, nil
		}
	}
	return model.Host{}, fmt.Errorf("%s: %w", app.Name, ErrNoOnlineHost)
}

// taskCommand builds what one task asks of its host. The argv comes off the
// task's own row; the rest is what names the application's compose project on
// that host, exactly as a deploy names it.
func (s *Service) taskCommand(ctx context.Context, org *store.OrgStore, app model.Application,
	task model.ApplicationTask) (model.Command, error) {
	project, err := org.ProjectByID(ctx, app.ProjectID)
	if err != nil {
		return model.Command{}, err
	}
	env, err := org.EnvironmentByID(ctx, app.EnvironmentID)
	if err != nil {
		return model.Command{}, err
	}
	// Validated again here, on the way out: a row written by an older build
	// or edited in the database by hand is refused before it reaches a host,
	// rather than after.
	if err := task.Validate(); err != nil {
		return model.Command{}, err
	}
	cmd, err := s.newCommand(model.RunApplicationTask, task.ID, 0, "", "")
	if err != nil {
		return model.Command{}, err
	}
	cmd.Task = &model.TaskSpec{
		TaskID:          task.ID,
		Name:            task.Name,
		ApplicationID:   app.ID,
		ApplicationName: app.Name,
		Project:         project.Name,
		Environment:     env.Name,
		Kind:            app.Kind,
		Source:          model.DeploySourceOf(app.Source),
		Service:         task.Service,
		Argv:            task.Argv,
	}
	return cmd, nil
}

// finishTask records the run: the task's last status and output, and the one event a run always leaves. The event
// says only whether it succeeded: what a task prints may be a secret, and an event is copied to every channel.
func (s *Service) finishTask(ctx context.Context, org *store.OrgStore, host model.Host, app model.Application,
	task model.ApplicationTask, actor string, res model.CommandResult) {
	status, outcome := model.TaskSucceeded, "succeeded"
	kind, severity := model.EventTaskSucceeded, model.Info
	printed := res.Output
	if !res.OK {
		status, outcome, kind, severity = model.TaskFailed, "failed", model.EventTaskFailed, model.Warning
		printed = res.Error + "\n" + res.Output
	}
	if err := org.FinishApplicationTask(ctx, task.ID, status, trimOutput(printed)); err != nil {
		s.log.Error("hub: finish task", "task", task.ID, "error", err)
	}
	s.emit(ctx, app.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     kind,
		Subject:  task.Name,
		Message:  fmt.Sprintf("task %s of %s on %s %s", task.Name, app.Name, host.Name, outcome),
		Severity: severity,
		Actor:    actor,
	})
}

// runDueTasks sweeps every organization's enabled tasks and starts the ones
// that are due. Each runs on a goroutine of its own with a context detached
// from the ticker's: a task may take minutes, and the sweep that found it must
// not be the thing waiting for it.
//
// The claim is what keeps the next minute's sweep from starting the same task
// again: it moves last_run_at forward only while it is still the value this
// sweep read.
func (s *Service) runDueTasks(ctx context.Context) {
	tasks, err := s.st.Across().EnabledApplicationTasksAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list tasks", "error", err)
		return
	}
	now := s.now()
	for _, task := range tasks {
		schedule, err := model.ParseSchedule(task.Schedule)
		if err != nil {
			s.log.Error("hub: task schedule", "task", task.ID, "error", err)
			continue
		}
		if !schedule.Due(now, task.TaskBase()) {
			continue
		}
		s.startTask(ctx, task, now)
	}
}

// startTask claims one due task and runs it, detached from the sweep.
func (s *Service) startTask(ctx context.Context, task model.ApplicationTask, now time.Time) {
	org := s.st.Org(task.OrgID)
	claimed, err := org.ClaimApplicationTask(ctx, task.ID, task.LastRunAt, now)
	if errors.Is(err, store.ErrNotFound) {
		return // another sweep took it, or it was disabled or removed since
	}
	if err != nil {
		s.log.Error("hub: claim task", "task", task.ID, "error", err)
		return
	}
	app, err := org.ApplicationByID(ctx, claimed.ApplicationID)
	if err != nil {
		s.log.Error("hub: task application", "task", claimed.ID, "error", err)
		return
	}
	runCtx := context.WithoutCancel(ctx)
	go func() {
		one, cancel := context.WithTimeout(runCtx, taskTimeout+taskGrace)
		defer cancel()
		if _, err := s.runTask(one, app, claimed, ""); err != nil {
			// Nowhere to run it and nothing to record on the host: the run
			// did not happen, and the log is where a scheduler's own failure
			// belongs -- an event would say a task ran when none did.
			s.log.Warn("hub: scheduled task", "task", claimed.ID, "application", app.Name, "error", err)
		}
	}()
}

// taskGrace is how much longer than the command wait a task's own context
// lives, so the wait times out and records why rather than being cancelled
// underneath and recording nothing. It is deployGrace's twin.
const taskGrace = 30 * time.Second

// trimOutput bounds what a task's last run keeps of its output: at most maxTaskOutput bytes, cut on a rune boundary
// with a mark where it cut, with NUL bytes dropped and invalid UTF-8 replaced, as the column is text.
func trimOutput(out string) string {
	out = strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(out, "\x00", ""), "\ufffd"))
	if out == "" {
		return ""
	}
	if len(out) > maxTaskOutput {
		cut := maxTaskOutput
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		return out[:cut] + "… (truncated)"
	}
	return out
}

// quoteArgv renders an argv for an event message, one quoted element at a
// time, so a message never reads as something a shell could have been given.
func quoteArgv(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, arg := range argv {
		parts = append(parts, strconv.Quote(arg))
	}
	return "[" + strings.Join(parts, " ") + "]"
}
