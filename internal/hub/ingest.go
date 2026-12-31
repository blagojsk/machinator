package hub

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The two states the diff is about. Everything else a unit or a container can
// be — activating, restarting, paused — is neither a failure nor a recovery,
// and a report that catches a host mid-transition should say nothing.
const (
	unitFailed       = "failed"
	containerRunning = "running"
)

// Ingest takes one report from a host: it writes what the report says, diffs it
// against what the host said last time, turns every difference into an event,
// and returns the commands queued for the host since it was last heard from.
//
// The order matters. The previous state is read before anything is written,
// because every write below replaces the thing the diff needs to compare
// against.
func (s *Service) Ingest(ctx context.Context, host model.Host, r model.Report) ([]model.Command, error) {
	now := s.now()
	// The organization comes from the host the token resolved to, so a report
	// writes into the one organization its own credential belongs to.
	org := s.st.Org(host.OrgID)

	// Not the host the caller authenticated with: HostByToken deliberately
	// attaches no latest sample, and the disk threshold is a comparison against
	// exactly that sample.
	prev, err := org.HostByID(ctx, host.ID)
	if err != nil {
		return nil, err
	}

	hk := hostKey{org: host.OrgID, host: host.ID}
	s.noteReport(hk, r, now)
	s.rememberOSUpdates(hk, r)
	if err := org.RecordReport(ctx, host.ID, r.Host, now); err != nil {
		return nil, err
	}
	s.diffAgentVersion(ctx, host, prev.Info.AgentVersion, r.Host.AgentVersion, now)
	if !prev.Online {
		message := fmt.Sprintf("%s is reporting again", prev.Name)
		if prev.FirstSeen.IsZero() {
			message = fmt.Sprintf("%s reported for the first time", prev.Name)
		}
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventHostOnline,
			Message:  message,
			Severity: model.Info,
		})
	}

	sample := r.Sample
	if sample.At.IsZero() {
		sample.At = now
	}
	if err := org.AddSample(ctx, host.ID, sample); err != nil {
		return nil, err
	}

	if !r.UnitsFailed {
		if err := s.diffUnits(ctx, host, r, now); err != nil {
			return nil, err
		}
	}
	if !r.ContainersFailed {
		if err := s.diffContainers(ctx, host, r, now); err != nil {
			return nil, err
		}
	}
	s.diffRestarts(ctx, host, r, now)
	if open, err := s.openOnHost(ctx, hk); err != nil {
		s.log.Error("hub: read open alerts", "host", host.Name, "error", err)
	} else {
		s.diffTimers(ctx, host, r, open, now)
		s.diffOSUpdates(ctx, host, r, open, now)
		s.diffCerts(ctx, host, r, open, now)
	}
	s.diffDisk(ctx, host, prev.Latest, sample, now)
	if err := s.diffListeners(ctx, host, r, now); err != nil {
		return nil, err
	}

	if err := org.AddContainerSamples(ctx, host.ID, r.ContainerSamples); err != nil {
		return nil, err
	}
	if len(r.Engines) > 0 {
		dropped, err := org.AddEngineSamples(ctx, host.ID, stampEngineSamples(r.Engines, now))
		if err != nil {
			return nil, err
		}
		if dropped > 0 {
			s.log.Debug("hub: engine samples dropped", "host", host.Name, "dropped", dropped)
		}
	}
	s.syncEngines(ctx, host, r, now)
	// Processes is an inventory, not a state machine: it is replaced like
	// every other snapshot, but nothing here diffs it, because there is no
	// "process failed" event to raise.
	if err := org.ReplaceProcesses(ctx, host.ID, r.Processes); err != nil {
		return nil, err
	}

	// Published last, after every write above has landed: a subscriber that
	// re-fetches on this notice must find the report it describes already on
	// disk.
	s.publish(host.OrgID, Update{Sample: &SampleNotice{HostID: host.ID, HostName: host.Name, At: sample.At}})

	return s.drain(host.ID), nil
}

// stampEngineSamples gives a sample the agent left without a time the hub's own, on a copy, so a report is not
// changed under whoever holds it.
func stampEngineSamples(samples []model.EngineSample, now time.Time) []model.EngineSample {
	out := make([]model.EngineSample, len(samples))
	for i, sample := range samples {
		if sample.At.IsZero() {
			sample.At = now
		}
		out[i] = sample
	}
	return out
}

// diffAgentVersion reports a self_update that took: a previously reported
// version that differs from this report's is exactly what a rename over the
// running binary followed by a restart looks like from here. Either side
// being empty is not a change worth an event -- a host reporting for the
// first time, or an agent built before AgentVersion existed and reporting
// none at all -- so both have to be non-empty and different.
//
// An SSH host's AgentVersion is the hub's own version, stamped there because
// the hub is what collected the report, not an agent. A change there is the
// hub being upgraded, which every SSH host would otherwise report on the
// same reload and each turn into a false "agent updated" -- self_update
// does not exist on this path for diffAgentVersion to be confirming.
func (s *Service) diffAgentVersion(ctx context.Context, host model.Host, was, is string, now time.Time) {
	if was == "" || is == "" || was == is || host.Mode == model.ModeSSH {
		return
	}
	s.emit(ctx, host.OrgID, model.Event{
		At:       now,
		HostID:   host.ID,
		Kind:     model.EventAgentUpdated,
		Message:  fmt.Sprintf("%s's agent updated from %s to %s", host.Name, was, is),
		Severity: model.Info,
	})
}

// diffUnits replaces the unit snapshot and reports what changed.
func (s *Service) diffUnits(ctx context.Context, host model.Host, r model.Report, now time.Time) error {
	units := r.Units
	if !r.Systemd {
		// A host that lost systemd — the package removed, the agent moved into
		// a container — has no units, and the snapshot has to say so. Diffing
		// against an empty list is also what closes the failures it was
		// carrying, which is the honest answer: nobody is watching them now.
		units = nil
	}
	org := s.st.Org(host.OrgID)
	if len(r.UnitsUnknown) > 0 && r.Systemd {
		old, err := org.Units(ctx, host.ID, "")
		if err != nil {
			return err
		}
		units = carryUnknown(units, old, r.UnitsUnknown)
	}
	previous, err := org.ReplaceUnits(ctx, host.ID, units)
	if err != nil {
		return err
	}

	was := make(map[string]model.Unit, len(previous))
	for _, u := range previous {
		was[u.Name] = u
	}
	present := make(map[string]struct{}, len(units))
	for _, u := range units {
		present[u.Name] = struct{}{}
		old, seen := was[u.Name]
		switch {
		case u.ActiveState == unitFailed && (!seen || old.ActiveState != unitFailed):
			message := fmt.Sprintf("%s failed (%s)", u.Name, u.SubState)
			if u.Description != "" {
				message += ": " + u.Description
			}
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventUnitFailed,
				Subject:  u.Name,
				Message:  message,
				Severity: model.Critical,
			})
		case u.ActiveState != unitFailed && seen && old.ActiveState == unitFailed:
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventUnitRecovered,
				Subject:  u.Name,
				Message:  fmt.Sprintf("%s is %s again", u.Name, u.ActiveState),
				Severity: model.Info,
			})
		}
	}
	// A failed unit that is simply gone recovered as far as this host is
	// concerned. Without this the alert it opened would stay open forever,
	// waiting for a unit that will never report again.
	for _, old := range previous {
		if old.ActiveState != unitFailed {
			continue
		}
		if _, still := present[old.Name]; still {
			continue
		}
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventUnitRecovered,
			Subject:  old.Name,
			Message:  fmt.Sprintf("%s is no longer present", old.Name),
			Severity: model.Info,
		})
	}
	return nil
}

// carryUnknown adds to units the previous row of each named unit the report left out, so a row the agent could not
// compute is neither replaced by a guess nor read as gone. A name with no previous row stays absent.
func carryUnknown(units, previous []model.Unit, unknown []string) []model.Unit {
	have := make(map[string]struct{}, len(units))
	for _, u := range units {
		have[u.Name] = struct{}{}
	}
	named := make(map[string]struct{}, len(unknown))
	for _, n := range unknown {
		named[n] = struct{}{}
	}
	out := append([]model.Unit(nil), units...)
	for _, old := range previous {
		_, isNamed := named[old.Name]
		if _, dup := have[old.Name]; isNamed && !dup {
			out = append(out, old)
		}
	}
	return out
}

// diffContainers replaces the container snapshot and reports what changed.
//
// Containers are matched by name, not by id: a redeploy replaces the container
// under the same name with a new id, and matching on the id would read that as
// one container vanishing and another appearing.
func (s *Service) diffContainers(ctx context.Context, host model.Host, r model.Report, now time.Time) error {
	containers := r.Containers
	if !r.Docker {
		containers = nil
	}
	containers, err := s.carryHealth(ctx, host, containers)
	if err != nil {
		return err
	}
	previous, err := s.st.Org(host.OrgID).ReplaceContainers(ctx, host.ID, containers)
	if err != nil {
		return err
	}

	was := make(map[string]model.Container, len(previous))
	for _, c := range previous {
		was[c.Name] = c
	}
	present := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		// A restore's scratch container is created and removed inside one
		// command. Diffing it would raise container_exited every time a
		// backup was verified, and open an alert nothing could resolve --
		// there is no container left to come back.
		if model.IsVerifyContainer(c.Name) {
			continue
		}
		present[c.Name] = struct{}{}
		old, seen := was[c.Name]
		// A container the hub has never seen says nothing about its state,
		// whatever state it is in. A host joining the fleet with a year of
		// stopped containers on it would otherwise open an alert for every one
		// of them.
		// One that is running again after a report without it still answers the alert its going opened.
		if !seen {
			if err := s.resolveExited(ctx, host, c, now); err != nil {
				return err
			}
			if err := s.diffHealth(ctx, host, c, old, false, now); err != nil {
				return err
			}
			continue
		}
		switch {
		case old.State == containerRunning && c.State != containerRunning:
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventContainerExited,
				Subject:  c.Name,
				Message:  fmt.Sprintf("%s is %s: %s", c.Name, c.State, c.Status),
				Severity: model.Warning,
			})
		case old.State != containerRunning && c.State == containerRunning:
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventContainerRecovered,
				Subject:  c.Name,
				Message:  fmt.Sprintf("%s is running again: %s", c.Name, c.Status),
				Severity: model.Info,
			})
		}
		if err := s.diffHealth(ctx, host, c, old, true, now); err != nil {
			return err
		}
	}
	// A container that is no longer in the report was removed, and which event
	// that is depends on what it was doing. One that was running is gone while
	// it was needed. One that had already exited is a `docker rm` after the
	// fact, and it recovers -- not because anything got better, but because the
	// alert it opened has nothing left to be about, and the only other way to
	// close it would be by hand.
	for _, old := range previous {
		if _, still := present[old.Name]; still || model.IsVerifyContainer(old.Name) {
			continue
		}
		if old.State == containerRunning {
			if !r.Docker {
				// Docker itself went away, not the container: every container
				// the snapshot held looks gone by this same test, and a
				// flapping socket must not alert "down" for a fleet that
				// never stopped running. The snapshot is still cleared above;
				// only the event is withheld.
				continue
			}
			if err := s.emitGoneUnlessRemoved(ctx, host, old, now); err != nil {
				return err
			}
			continue
		}
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventContainerRecovered,
			Subject:  old.Name,
			Message:  fmt.Sprintf("%s was removed", old.Name),
			Severity: model.Info,
		})
		if err := s.resolveUnhealthy(ctx, host, old.Name, fmt.Sprintf("%s was removed", old.Name), now); err != nil {
			return err
		}
	}
	if !r.Docker {
		return nil
	}
	return s.diffStacks(ctx, host, previous, containers, now)
}

// resolveExited raises container_recovered for a running container the hub does not remember when a container_exited
// alert is open for its name: it was removed while running and created again.
func (s *Service) resolveExited(ctx context.Context, host model.Host, c model.Container, now time.Time) error {
	if c.State != containerRunning {
		return nil
	}
	open, err := s.st.Org(host.OrgID).AlertOpen(ctx, model.EventContainerExited, host.ID, c.Name)
	if err != nil || !open {
		return err
	}
	s.emit(ctx, host.OrgID, model.Event{
		At:       now,
		HostID:   host.ID,
		Kind:     model.EventContainerRecovered,
		Subject:  c.Name,
		Message:  fmt.Sprintf("%s is running again: %s", c.Name, c.Status),
		Severity: model.Info,
	})
	return nil
}

// oneOff reports whether nothing was meant to bring a running container back, so its going is no outage. A policy
// the agent did not report is not one, and neither is a container of a compose project named as machinator names its
// own: compose gives a service without a restart line the policy "no", and a deployed application is missed all the
// same.
func oneOff(c model.Container) bool {
	if _, own := composeProjectTrailingID(c.Labels[composeProjectLabel]); own {
		return false
	}
	return c.State == containerRunning && c.RestartPolicy == string(model.RestartNo)
}

// emitGoneUnlessRemoved raises container_exited for a running container that left the report, unless it was removed
// on purpose, and container_removed for a one-off. The question and the write are one step under removalEndMu for a
// database's container.
func (s *Service) emitGoneUnlessRemoved(ctx context.Context, host model.Host, old model.Container, now time.Time) error {
	release := s.removalGuard(old)
	defer release()
	if s.removedOnPurpose(ctx, host, old) {
		return nil
	}
	if oneOff(old) {
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventContainerRemoved,
			Subject:  old.Name,
			Message:  fmt.Sprintf("%s is gone; it had no restart policy", old.Name),
			Severity: model.Info,
		})
		return s.resolveUnhealthy(ctx, host, old.Name, fmt.Sprintf("%s was removed", old.Name), now)
	}
	s.emit(ctx, host.OrgID, model.Event{
		At:       now,
		HostID:   host.ID,
		Kind:     model.EventContainerExited,
		Subject:  old.Name,
		Message:  fmt.Sprintf("%s is gone", old.Name),
		Severity: model.Warning,
	})
	return nil
}

// goneWithoutLoss reports whether containers is not empty and none of them is missed: each was a one-off, had
// finished, or was removed on purpose. The question is asked afresh for each: an answer given for container_exited
// earlier in the report is not reused.
func (s *Service) goneWithoutLoss(ctx context.Context, host model.Host, containers []model.Container) bool {
	if len(containers) == 0 {
		return false
	}
	for _, c := range containers {
		if oneOff(c) || c.Finished() {
			continue
		}
		if !s.removedOnPurpose(ctx, host, c) {
			return false
		}
	}
	return true
}

// removalGuard takes removalEndMu when any of containers is a managed database's or belongs to a compose project
// that ends in an id, which a preview's does, and returns what releases it. It reads no store: the label alone
// decides. A report that names no such container never waits on it.
func (s *Service) removalGuard(containers ...model.Container) func() {
	for _, c := range containers {
		_, database := model.DatabaseIDFromContainer(c.Name)
		_, project := composeProjectTrailingID(c.Labels[composeProjectLabel])
		if database || project {
			if s.beforeRemovalEnd != nil {
				s.beforeRemovalEnd("ingest")
			}
			s.removalEndMu.Lock()
			return s.removalEndMu.Unlock
		}
	}
	return func() {}
}

// removedOnPurpose reports whether a container that was running in the previous report and is absent from this one
// went because somebody asked for it: any of the rules below says yes, and a yes means no event is written. The
// container is the previous snapshot's record, its name and its labels, so a rule may match on either.
func (s *Service) removedOnPurpose(ctx context.Context, host model.Host, container model.Container) bool {
	rules := append([]removalRule{s.databaseRemoved, s.previewRemoved}, s.removalRules...)
	for _, rule := range rules {
		if rule(ctx, host, container) {
			return true
		}
	}
	return false
}

// removalRule answers whether one container that left a report was removed on purpose.
type removalRule func(ctx context.Context, host model.Host, container model.Container) bool

// databaseRemoved is the rule for a managed database's container: it is named machinator-db-<id>, the organization
// holds no database of that id, and the hub finished destroying that database on this host within the window. A row
// gone any other way leaves the container's going to alert. It reads the store only for a name of that shape.
func (s *Service) databaseRemoved(ctx context.Context, host model.Host, container model.Container) bool {
	id, ok := model.DatabaseIDFromContainer(container.Name)
	if !ok {
		return false
	}
	_, err := s.st.Org(host.OrgID).DatabaseByID(ctx, id)
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		return s.removedWithinWindow(finishedKey{kind: finishedDatabase, org: host.OrgID, host: host.ID, subject: id})
	default:
		s.log.Error("hub: ingest: database record", "database", id, "error", err)
		return false
	}
}

// carryHealth returns the reported containers with their health normalised, on a copy, with the last known health and
// restart policy kept for a running container whose inspect was skipped, and the last known exit code kept for an
// exited one whose inspect was: the snapshot is replaced whole on every report, so a gap would otherwise erase what the
// container last said, and an exit-0 container with no code counts as not running for that report. Only an exited
// container with a compose project label is one the agent inspects, so only it can have been skipped.
func (s *Service) carryHealth(ctx context.Context, host model.Host, reported []model.Container) ([]model.Container, error) {
	out := make([]model.Container, len(reported))
	copy(out, reported)
	skipped := false
	for i := range out {
		out[i].Health = model.NormalizeContainerHealth(out[i].Health)
		if (out[i].Health == "" && out[i].State == containerRunning) ||
			(out[i].ExitCode == nil && out[i].State == containerExited && out[i].Labels[composeProjectLabel] != "") {
			skipped = true
		}
	}
	if !skipped {
		return out, nil
	}
	stored, err := s.st.Org(host.OrgID).Containers(ctx, host.ID, "")
	if err != nil {
		return nil, err
	}
	was := make(map[string]model.Container, len(stored))
	for _, c := range stored {
		was[c.Name] = c
	}
	for i := range out {
		old, ok := was[out[i].Name]
		if !ok || old.ID != out[i].ID {
			continue
		}
		if out[i].Health == "" && out[i].State == containerRunning {
			out[i].Health, out[i].RestartPolicy = old.Health, old.RestartPolicy
		}
		if out[i].ExitCode == nil && out[i].State == containerExited && old.State == containerExited {
			out[i].ExitCode = old.ExitCode
			out[i].RestartPolicy = old.RestartPolicy
		}
	}
	return out, nil
}

// diffHealth raises the event a container's health transition is, against the stored row old when the hub has seen
// the container under that name. The bookkeeping of open alerts is read only where a transition cannot say for
// itself whether a container_unhealthy alert is waiting for its recovery.
func (s *Service) diffHealth(ctx context.Context, host model.Host, c, old model.Container, seen bool, now time.Time) error {
	switch c.Health {
	case model.HealthUnhealthy:
		if seen && old.Health != model.HealthUnhealthy {
			s.emitHealth(ctx, host, model.EventContainerUnhealthy, c.Name,
				fmt.Sprintf("%s is unhealthy: %s", c.Name, c.Status), now)
		}
	case model.HealthHealthy:
		if seen && old.Health == model.HealthUnhealthy {
			s.emitHealth(ctx, host, model.EventContainerHealthy, c.Name,
				fmt.Sprintf("%s is healthy: %s", c.Name, c.Status), now)
			return nil
		}
		if seen && old.Health != model.HealthStarting && old.Health != "" {
			return nil
		}
		return s.resolveUnhealthy(ctx, host, c.Name, fmt.Sprintf("%s is healthy: %s", c.Name, c.Status), now)
	case model.HealthNone:
		if seen && old.Health == model.HealthNone {
			return nil
		}
		return s.resolveUnhealthy(ctx, host, c.Name, fmt.Sprintf("%s has no health check", c.Name), now)
	}
	return nil
}

// resolveUnhealthy raises container_healthy when a container_unhealthy alert is open for the container.
func (s *Service) resolveUnhealthy(ctx context.Context, host model.Host, name, message string, now time.Time) error {
	open, err := s.unhealthyAlertOpen(ctx, host, name)
	if err != nil || !open {
		return err
	}
	s.emitHealth(ctx, host, model.EventContainerHealthy, name, message, now)
	return nil
}

func (s *Service) unhealthyAlertOpen(ctx context.Context, host model.Host, name string) (bool, error) {
	return s.st.Org(host.OrgID).AlertOpen(ctx, model.EventContainerUnhealthy, host.ID, name)
}

func (s *Service) emitHealth(ctx context.Context, host model.Host, kind, name, message string, now time.Time) {
	severity := model.Info
	if kind == model.EventContainerUnhealthy {
		severity = model.Warning
	}
	s.emit(ctx, host.OrgID, model.Event{
		At: now, HostID: host.ID, Kind: kind, Subject: name, Message: message, Severity: severity,
	})
}

// diffStacks derives the stacks of the previous and the new container snapshot and raises the difference: a stack
// leaving running is stack_degraded and one returning to it stack_recovered, the stack_recovered of a stack that
// is gone while stopped is the alert its going opened having nothing left to be about, and a stack the hub has
// not seen raises nothing -- except when it is running and a stack_degraded alert is open for it, which is a
// project brought down and up again.
func (s *Service) diffStacks(ctx context.Context, host model.Host, previous, containers []model.Container, now time.Time) error {
	before := Stacks(previous, nil, nil)
	was := make(map[string]model.Stack, len(before))
	for _, st := range before {
		was[st.Project] = st
	}
	current := Stacks(containers, nil, nil)
	present := make(map[string]struct{}, len(current))
	event := func(kind, project, message string, severity model.Severity) {
		s.emit(ctx, host.OrgID, model.Event{
			At: now, HostID: host.ID, Kind: kind, Subject: project, Message: message, Severity: severity,
		})
	}
	for _, st := range current {
		present[st.Project] = struct{}{}
		old, seen := was[st.Project]
		switch {
		case !seen:
			if st.State != model.StackRunning {
				continue
			}
			open, err := s.st.Org(host.OrgID).AlertOpen(ctx, model.EventStackDegraded, host.ID, st.Project)
			if err != nil {
				return err
			}
			if open {
				event(model.EventStackRecovered, st.Project, fmt.Sprintf("stack %s is running again", st.Project), model.Info)
			}
		case old.State == model.StackRunning && st.State != model.StackRunning:
			stopped := stackServicesNotRunning(st.Containers)
			if len(stopped) == 0 && onlyOneOffsWent(old, st) {
				continue
			}
			why := "every container left has finished"
			if len(stopped) > 0 {
				why = strings.Join(stopped, ", ") + " not running"
			}
			event(model.EventStackDegraded, st.Project, fmt.Sprintf("stack %s is %s: %s", st.Project, st.State, why),
				model.Warning)
		case old.State != model.StackRunning && st.State == model.StackRunning:
			event(model.EventStackRecovered, st.Project, fmt.Sprintf("stack %s is running again", st.Project), model.Info)
		}
	}
	for _, old := range before {
		if _, still := present[old.Project]; still {
			continue
		}
		if old.State == model.StackRunning {
			release := s.removalGuard(old.Containers...)
			if !s.goneWithoutLoss(ctx, host, old.Containers) {
				event(model.EventStackDegraded, old.Project, fmt.Sprintf("stack %s is gone", old.Project), model.Warning)
			}
			release()
			continue
		}
		event(model.EventStackRecovered, old.Project, fmt.Sprintf("stack %s was removed", old.Project), model.Info)
	}
	return nil
}

// onlyOneOffsWent reports whether each container of old that was running either still runs in st or was a one-off that
// is gone. One that stopped and stayed has not gone.
func onlyOneOffsWent(old, st model.Stack) bool {
	state := make(map[string]string, len(st.Containers))
	for _, c := range st.Containers {
		state[c.Name] = c.State
	}
	for _, c := range old.Containers {
		if c.State != containerRunning {
			continue
		}
		if now, still := state[c.Name]; still && now != containerRunning || !still && !oneOff(c) {
			return false
		}
	}
	return true
}

// listenerKey is a listening socket's identity for the purposes of the
// diff below: proto, address and port together, not the pid that happens to
// hold it -- a socket that keeps listening while ownership moves from one
// process to another (a restart under the same bind) has not opened or
// closed anything.
type listenerKey struct {
	proto   string
	address string
	port    int
}

func keyOf(l model.Listener) listenerKey {
	return listenerKey{proto: l.Proto, address: l.Address, port: l.Port}
}

// diffListeners replaces a host's listener snapshot and reports every
// socket that appeared or disappeared. Unlike diffUnits and diffContainers
// there is no third state to sit still in -- a listener is present or it is
// not -- so every difference is exactly one event, both Info: a fleet
// operator wants to know what changed, not that anything is currently wrong.
func (s *Service) diffListeners(ctx context.Context, host model.Host, r model.Report, now time.Time) error {
	previous, err := s.st.Org(host.OrgID).ReplaceListeners(ctx, host.ID, r.Listeners)
	if err != nil {
		return err
	}

	was := make(map[listenerKey]struct{}, len(previous))
	for _, l := range previous {
		was[keyOf(l)] = struct{}{}
	}
	present := make(map[listenerKey]struct{}, len(r.Listeners))
	for _, l := range r.Listeners {
		key := keyOf(l)
		present[key] = struct{}{}
		if _, seen := was[key]; seen {
			continue
		}
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventListenerOpened,
			Subject:  listenerSubject(l),
			Message:  fmt.Sprintf("%s %s:%d opened%s", l.Proto, l.Address, l.Port, ownedBy(l)),
			Severity: model.Info,
		})
	}
	for _, l := range previous {
		if _, still := present[keyOf(l)]; still {
			continue
		}
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventListenerClosed,
			Subject:  listenerSubject(l),
			Message:  fmt.Sprintf("%s %s:%d closed%s", l.Proto, l.Address, l.Port, ownedBy(l)),
			Severity: model.Info,
		})
	}
	return nil
}

// listenerSubject is a listener event's Subject: proto and port, without the
// address -- the hub spec's own example is "tcp:443" -- so a socket rebinding
// from one address to another on the same port is still recognisably the
// same subject to whoever is reading the event log.
func listenerSubject(l model.Listener) string {
	return fmt.Sprintf("%s:%d", l.Proto, l.Port)
}

// ownedBy renders a listener's owning process for an event's message, or
// nothing when the agent could not determine one.
func ownedBy(l model.Listener) string {
	if l.PID == 0 {
		return ""
	}
	if l.Command != "" {
		return fmt.Sprintf(" by %s (pid %d)", l.Command, l.PID)
	}
	return fmt.Sprintf(" by pid %d", l.PID)
}

// diffDisk reports every mount crossing the threshold, either way. Only a
// crossing is an event: a mount that sits at 95% for a week says so once.
// The root filesystem is always diffed under the path "/", whether or not
// the report's Mounts also names it: an agent built before per-mount disk
// usage landed reports no Mounts at all, and the root must still be watched. Every mount
// this diffs by path, sorted, so two mounts crossing on the same report
// always emit in the same order.
func (s *Service) diffDisk(ctx context.Context, host model.Host, previous *model.Sample, current model.Sample, now time.Time) {
	currentMounts := mountsByPath(current)
	var previousMounts map[string]model.Mount
	if previous != nil {
		previousMounts = mountsByPath(*previous)
	}

	paths := make([]string, 0, len(currentMounts))
	for path := range currentMounts {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		mount := currentMounts[path]
		if mount.Total == 0 {
			// No disk figures for this mount — a collector that could not read
			// the filesystem, not a filesystem that emptied. Nothing crossed
			// anything.
			continue
		}
		used := mountPercent(mount)
		before := 0.0
		if pm, ok := previousMounts[path]; ok {
			before = mountPercent(pm)
		}
		switch {
		case used >= s.diskThreshold && before < s.diskThreshold:
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventDiskHigh,
				Subject:  path,
				Message:  fmt.Sprintf("%s is %.1f%% full, over the %.0f%% threshold", path, used, s.diskThreshold),
				Severity: model.Warning,
			})
		case used < s.diskThreshold && before >= s.diskThreshold:
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventDiskNormal,
				Subject:  path,
				Message:  fmt.Sprintf("%s is back under the %.0f%% threshold at %.1f%%", path, s.diskThreshold, used),
				Severity: model.Info,
			})
		}
	}
}

// mountsByPath collects every mount a sample carries, keyed by path, with
// the root filesystem's own DiskUsed/DiskTotal folded in under "/" when
// Mounts does not already carry an entry for it.
func mountsByPath(sm model.Sample) map[string]model.Mount {
	mounts := make(map[string]model.Mount, len(sm.Mounts)+1)
	for _, m := range sm.Mounts {
		mounts[m.Path] = m
	}
	if _, ok := mounts["/"]; !ok {
		mounts["/"] = model.Mount{Path: "/", Total: sm.DiskTotal, Used: sm.DiskUsed}
	}
	return mounts
}

// mountPercent is how full a mount is. A mount with no total counts as
// empty, which keeps it below every threshold.
func mountPercent(m model.Mount) float64 {
	if m.Total == 0 {
		return 0
	}
	return float64(m.Used) / float64(m.Total) * 100
}
