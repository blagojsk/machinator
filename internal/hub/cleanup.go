package hub

import (
	"context"
	"fmt"

	"github.com/blagojsk/machinator/internal/model"
)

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
