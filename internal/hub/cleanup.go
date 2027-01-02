package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// cleanupInterval is how often Run sweeps every organization's cleanup
// schedules. It is well under the hourly floor a schedule is bound by, the
// same relationship offlineInterval has to offlineAfter, so "as soon as the
// root filesystem crosses its threshold" is never off by more than a
// fraction of the floor it is racing against.
const cleanupInterval = 15 * time.Minute

// ListCleanupSchedules returns a host's Docker cleanup schedules.
func (s *Service) ListCleanupSchedules(ctx context.Context, p model.Principal, hostID string) ([]model.CleanupSchedule, error) {
	return s.org(p).ListCleanupSchedules(ctx, hostID)
}

// AddCleanupSchedule creates a cleanup schedule for host and records who
// asked for it. Kinds, EveryHours, WhenDiskOver and Enabled are read from
// sched; its ID, OrgID and HostID are the store's and the caller's to set,
// not the request body's.
func (s *Service) AddCleanupSchedule(ctx context.Context, p model.Principal, host model.Host, sched model.CleanupSchedule) (model.CleanupSchedule, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CleanupSchedule{}, err
	}
	if err := refuseAct(); err != nil {
		return model.CleanupSchedule{}, err
	}
	sched.HostID = host.ID
	created, err := s.org(p).AddCleanupSchedule(ctx, sched)
	if err != nil {
		return model.CleanupSchedule{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		HostID:  host.ID,
		Kind:    model.EventAction,
		Subject: host.Name,
		Message: fmt.Sprintf("cleanup schedule added for %s by %s: %s every %dh",
			host.Name, p.Actor(), joinPruneKinds(created.Kinds), created.EveryHours),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// DeleteCleanupSchedule removes one of host's cleanup schedules and records
// who removed it. The schedule is read first so the event can name it:
// after the delete there is nothing left to ask.
func (s *Service) DeleteCleanupSchedule(ctx context.Context, p model.Principal, host model.Host, id int64) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	sched, err := org.CleanupScheduleByID(ctx, host.ID, id)
	if err != nil {
		return fmt.Errorf("cleanup schedule %d: %w", id, err)
	}
	if err := org.DeleteCleanupSchedule(ctx, host.ID, id); err != nil {
		return err
	}
	s.emit(ctx, p.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     model.EventAction,
		Subject:  host.Name,
		Message:  fmt.Sprintf("cleanup schedule for %s removed by %s: %s", host.Name, p.Actor(), joinPruneKinds(sched.Kinds)),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}

// RunCleanup runs a docker_prune command over kinds on host right now and
// records who asked for it. The command's own outcome becomes a
// cleanup_ran or cleanup_failed event naming the actor -- see restart for
// why the actor and the event are not two parameters a caller could
// disagree with itself about.
func (s *Service) RunCleanup(ctx context.Context, p model.Principal, host model.Host, kinds []model.PruneKind) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	if err := refuseAct(); err != nil {
		return model.CommandResult{}, err
	}
	target, err := model.PruneTarget(kinds)
	if err != nil {
		return model.CommandResult{}, err
	}
	cmd, err := s.newCommand(model.DockerPrune, target, 0, "", "")
	if err != nil {
		return model.CommandResult{}, err
	}
	res, err := s.runCommand(ctx, host, cmd, s.commandTimeout)
	if err != nil {
		return model.CommandResult{}, err
	}
	s.emitCleanupEvent(ctx, host, p.Actor(), res)
	return res, nil
}

// emitCleanupEvent turns a docker_prune command's result into the one event
// a cleanup run always leaves, whoever or whatever asked for it: cleanup_ran
// when every kind succeeded, cleanup_failed when the command itself could
// not be run or any kind of it failed. actor is "" for the scheduler's own
// runs, which is what tells them apart from one a principal asked for.
func (s *Service) emitCleanupEvent(ctx context.Context, host model.Host, actor string, res model.CommandResult) {
	if res.OK {
		s.emit(ctx, host.OrgID, model.Event{
			HostID:   host.ID,
			Kind:     model.EventCleanupRan,
			Subject:  host.Name,
			Message:  fmt.Sprintf("docker cleanup on %s: %s", host.Name, res.Output),
			Severity: model.Info,
			Actor:    actor,
		})
		return
	}
	s.emit(ctx, host.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     model.EventCleanupFailed,
		Subject:  host.Name,
		Message:  fmt.Sprintf("docker cleanup on %s failed: %s", host.Name, res.Error),
		Severity: model.Warning,
		Actor:    actor,
	})
}

// runDueCleanups sweeps every organization's enabled cleanup schedules and
// runs the ones dueCleanup finds due, through the org handle its own
// OrgID names -- the same shape checkOffline and prune use for their own
// sweeps.
func (s *Service) runDueCleanups(ctx context.Context) {
	schedules, err := s.st.Across().CleanupSchedulesAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list cleanup schedules", "error", err)
		return
	}
	now := s.now()
	for _, sched := range schedules {
		org := s.st.Org(sched.OrgID)
		host, err := org.HostByID(ctx, sched.HostID)
		if err != nil {
			s.log.Error("hub: cleanup schedule host", "schedule", sched.ID, "error", err)
			continue
		}
		// A host that is not polling would never run the command anyway; the
		// schedule stays due and is picked up again once it is back, rather
		// than have last_run move forward for a cleanup that never happened.
		if !host.Online {
			continue
		}
		if !dueCleanup(now, sched, rootDiskPercent(host.Latest)) {
			continue
		}
		s.runScheduledCleanup(ctx, org, sched, host, now)
	}
}

// runScheduledCleanup runs one due schedule's docker_prune command and
// records that it ran, whether or not the command itself succeeded: once a
// host is online and the command has been attempted, last_run moves
// forward so the hourly floor is measured from here and not from whenever
// the schedule was last due.
func (s *Service) runScheduledCleanup(ctx context.Context, org *store.OrgStore, sched model.CleanupSchedule, host model.Host, now time.Time) {
	target, err := model.PruneTarget(sched.Kinds)
	if err != nil {
		// AddCleanupSchedule already validated Kinds; a row that no longer
		// parses is a bug in what wrote it, not something to retry on.
		s.log.Error("hub: cleanup schedule kinds", "schedule", sched.ID, "error", err)
		return
	}
	cmd, err := s.newCommand(model.DockerPrune, target, 0, "", "")
	if err != nil {
		s.log.Error("hub: cleanup schedule command", "schedule", sched.ID, "error", err)
		return
	}
	res, runErr := s.runCommand(ctx, host, cmd, s.commandTimeout)
	if err := org.SetCleanupLastRun(ctx, sched.ID, now); err != nil {
		s.log.Error("hub: set cleanup schedule last run", "schedule", sched.ID, "error", err)
	}
	if runErr != nil {
		s.emitCleanupEvent(ctx, host, "", model.CommandResult{Error: runErr.Error()})
		return
	}
	s.emitCleanupEvent(ctx, host, "", res)
}

// dueCleanup reports whether sched should run now: enabled, and its last
// run either old enough for every_hours to have elapsed or -- once an hour
// has passed regardless, the floor neither trigger may run more often than
// -- the root filesystem at or over when_disk_over. A schedule that has
// never run is due immediately, so adding one does not wait a full
// interval for its first run.
func dueCleanup(now time.Time, sched model.CleanupSchedule, rootPercent float64) bool {
	if !sched.Enabled {
		return false
	}
	if sched.LastRun.IsZero() {
		return true
	}
	elapsed := now.Sub(sched.LastRun)
	if elapsed < time.Hour {
		return false
	}
	if elapsed >= time.Duration(sched.EveryHours)*time.Hour {
		return true
	}
	return sched.WhenDiskOver > 0 && rootPercent >= float64(sched.WhenDiskOver)
}

// rootDiskPercent is how full a host's root filesystem is, by its latest
// sample, the same figure diffDisk compares against the hub's own disk
// threshold. A host with no sample yet is 0%, which never triggers a
// disk-driven schedule -- there is nothing to be sure is actually full.
func rootDiskPercent(sample *model.Sample) float64 {
	if sample == nil {
		return 0
	}
	return mountPercent(mountsByPath(*sample)["/"])
}

// joinPruneKinds renders a schedule's kinds for an event's message, e.g.
// "images, volumes" or "all".
func joinPruneKinds(kinds []model.PruneKind) string {
	out := ""
	for i, k := range kinds {
		if i > 0 {
			out += ", "
		}
		out += string(k)
	}
	return out
}
