package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/internal/model"
)

// defaultLogLines is what a caller who asked for no particular number gets. The
// API and MCP have the same default in their own defaulting, and this one is
// the floor under both: a command that reached an agent asking for zero lines
// would come back empty and look like a broken service.
const defaultLogLines = 100

// maxMatchSize caps how much of a match substring is ever forwarded to an
// agent: a log line is only ever so long, so a caller filtering on more text
// than that could contain is truncated, not refused — unlike Since, a bad
// Match cannot fail to parse, so there is nothing to reject it for.
const maxMatchSize = 200

// LogQuery narrows a log fetch beyond how many trailing lines to return. The
// zero value asks for exactly what UnitLogs and ContainerLogs always
// returned: the trailing Lines, unfiltered.
type LogQuery struct {
	Lines int
	// Since is a duration ("30m", "2h"), a day count ("7d"), or an RFC 3339
	// time; "" means no lower bound. Validated with ParseSince before it
	// reaches an agent.
	Since string
	// Match is a case-insensitive substring every returned line must
	// contain; "" means every line. Longer than maxMatchSize is truncated.
	Match string
}

// The four methods below are the entire action vocabulary the hub can ask of an
// agent. Each one returns two independent outcomes and they are not the same
// thing: the error is the plumbing — an unusable name, a host that is not
// polling, an agent that never answered — while the result is what the tool on
// the host had to say. A restart that reached systemd and was refused by it
// comes back with a nil error and OK false.

// UnitLogs fetches the last lines of a unit's journal, optionally narrowed
// by q.Since and q.Match.
func (s *Service) UnitLogs(ctx context.Context, host model.Host, unit string, q LogQuery) (model.CommandResult, error) {
	return s.logs(ctx, host, model.UnitLogs, unit, q)
}

// ContainerLogs fetches the last lines of a container's logs, optionally
// narrowed by q.Since and q.Match.
func (s *Service) ContainerLogs(ctx context.Context, p model.Principal, host model.Host, container string,
	q LogQuery) (model.CommandResult, error) {
	if _, err := s.containerReach(ctx, p, host, container, false); err != nil {
		return model.CommandResult{}, err
	}
	return s.logs(ctx, host, model.ContainerLogs, container, q)
}

// RestartUnit restarts a systemd unit and records who asked for it. The actor
// the event names is the principal's own, which is why the two are not two
// parameters a caller could disagree with itself about.
func (s *Service) RestartUnit(ctx context.Context, p model.Principal, host model.Host, unit string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.RestartUnit, unit)
}

// RestartContainer restarts a Docker container and records who asked for it.
func (s *Service) RestartContainer(ctx context.Context, p model.Principal, host model.Host, container string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.RestartContainer, container)
}

// StartUnit starts a systemd unit and records who asked for it.
func (s *Service) StartUnit(ctx context.Context, p model.Principal, host model.Host, unit string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.StartUnit, unit)
}

// StopUnit stops a systemd unit and records who asked for it. It does not disable the unit: an enabled one comes
// back at the next boot.
func (s *Service) StopUnit(ctx context.Context, p model.Principal, host model.Host, unit string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.StopUnit, unit)
}

// EnableUnit enables a systemd unit and records who asked for it. It does not start the unit now.
func (s *Service) EnableUnit(ctx context.Context, p model.Principal, host model.Host, unit string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.EnableUnit, unit)
}

// DisableUnit disables a systemd unit and records who asked for it. It does not stop a unit that is running.
func (s *Service) DisableUnit(ctx context.Context, p model.Principal, host model.Host, unit string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.DisableUnit, unit)
}

// StartContainer starts a Docker container and records who asked for it.
func (s *Service) StartContainer(ctx context.Context, p model.Principal, host model.Host, container string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.StartContainer, container)
}

// StopContainer stops a Docker container and records who asked for it.
func (s *Service) StopContainer(ctx context.Context, p model.Principal, host model.Host, container string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, model.StopContainer, container)
}

// StartStack starts every container of a compose project on the host and records who asked for it. The project must
// be in the host's stored snapshot, or the answer is store.ErrNotFound and nothing is queued. No dependency order
// is honoured.
func (s *Service) StartStack(ctx context.Context, p model.Principal, host model.Host, project string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.stackAct(ctx, p, host, model.StartStack, project)
}

// StopStack stops every container of a compose project on the host and records who asked for it. Nothing is
// removed.
func (s *Service) StopStack(ctx context.Context, p model.Principal, host model.Host, project string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.stackAct(ctx, p, host, model.StopStack, project)
}

// RestartStack restarts every container of a compose project on the host and records who asked for it.
func (s *Service) RestartStack(ctx context.Context, p model.Principal, host model.Host, project string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	return s.stackAct(ctx, p, host, model.RestartStack, project)
}

// stackAct checks the project's name and the host's snapshot before it queues anything, so a project that is not
// there is the door's 404 rather than a command that reaches an agent to find nothing.
func (s *Service) stackAct(ctx context.Context, p model.Principal, host model.Host, kind model.CommandKind, project string) (model.CommandResult, error) {
	if !model.ValidName(project) {
		return model.CommandResult{}, fmt.Errorf("stack %q: %w", project, model.ErrInvalidName)
	}
	if _, err := s.Stack(ctx, p, host.ID, project); err != nil {
		return model.CommandResult{}, err
	}
	return s.restart(ctx, p, host, kind, project)
}

// UpdateAgent asks a host's agent to update itself to version and records
// who asked for it. The result is the agent's own account of the swap --
// applied and restarting, or refused before anything on disk changed -- not
// of whether it went on to report the new version; that arrives with its
// next report and is what turns into an agent_updated event.
func (s *Service) UpdateAgent(ctx context.Context, p model.Principal, host model.Host, version string) (model.CommandResult, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CommandResult{}, err
	}
	cmd, err := s.newSelfUpdateCommand(version)
	if err != nil {
		return model.CommandResult{}, err
	}
	res, err := s.runCommand(ctx, host, cmd, s.updateTimeout)
	if err != nil {
		return model.CommandResult{}, err
	}
	outcome := "ok"
	if !res.OK {
		outcome = "failed: " + res.Error
	}
	s.emit(ctx, host.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     model.EventAction,
		Subject:  version,
		Message:  fmt.Sprintf("update of %s to %s requested by %s: %s", host.Name, version, p.Actor(), outcome),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return res, nil
}

// logs runs one of the two read-only kinds. Reading logs changes nothing, so it
// leaves no action event behind — the event log is for what happened to a host,
// not for who looked at it.
func (s *Service) logs(ctx context.Context, host model.Host, kind model.CommandKind, target string, q LogQuery) (model.CommandResult, error) {
	lines := q.Lines
	if lines <= 0 {
		lines = defaultLogLines
	}
	// Rejected here, before anything is queued: an agent has no way to
	// answer a since it cannot parse, so the caller learns that now instead
	// of from a command that timed out finding it out for them.
	if q.Since != "" {
		if _, err := ParseSince(q.Since, s.now()); err != nil {
			return model.CommandResult{}, fmt.Errorf("%w: %v", ErrInvalidSince, err)
		}
	}
	match := q.Match
	if len(match) > maxMatchSize {
		match = match[:maxMatchSize]
	}
	cmd, err := s.newCommand(kind, target, lines, q.Since, match)
	if err != nil {
		return model.CommandResult{}, err
	}
	return s.runCommand(ctx, host, cmd, s.logsTimeout)
}

// actionVerbs is the word each acting kind puts in its event's message.
var actionVerbs = map[model.CommandKind]string{
	model.RestartUnit: "restart", model.RestartContainer: "restart",
	model.StartUnit: "start", model.StartContainer: "start",
	model.StopUnit: "stop", model.StopContainer: "stop",
	model.EnableUnit: "enable", model.DisableUnit: "disable",
	model.StartStack: "start", model.StopStack: "stop", model.RestartStack: "restart",
}

// actionNoun is what an acting kind's event message names its target as: the target itself, or "stack <target>".
func actionNoun(kind model.CommandKind, target string) string {
	switch kind {
	case model.StartStack, model.StopStack, model.RestartStack:
		return "stack " + target
	}
	return target
}

// restart runs one of the acting kinds and writes the action event that names the actor. The event is written once
// a result came back, or once the command was queued and no result arrived inside the timeout or before the caller
// left, since it may have run; a command that never reached the host changed nothing on it and writes none.
func (s *Service) restart(ctx context.Context, p model.Principal, host model.Host, kind model.CommandKind, target string) (model.CommandResult, error) {
	cmd, err := s.newCommand(kind, target, 0, "", "")
	if err != nil {
		return model.CommandResult{}, err
	}
	res, err := s.runCommand(ctx, host, cmd, s.commandTimeout)
	var outcome string
	switch {
	case err == nil && res.OK:
		outcome = "ok"
	case err == nil:
		outcome = "failed: " + res.Error
	case errors.Is(err, ErrCommandTimeout) && errors.Is(err, errWithdrawn):
		outcome = "withdrawn: no agent took it within " + s.commandTimeout.String()
	case errors.Is(err, ErrCommandTimeout):
		outcome = "no answer within " + s.commandTimeout.String() + "; the agent may still run it"
	case errors.Is(err, errCallerLeft) && errors.Is(err, errWithdrawn):
		outcome = "caller left before any agent took it: withdrawn"
	case errors.Is(err, errCallerLeft):
		outcome = "caller left before the answer; the agent may still run it"
	default:
		return model.CommandResult{}, err
	}
	s.emit(ctx, host.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     model.EventAction,
		Subject:  target,
		Message:  fmt.Sprintf("%s of %s requested by %s: %s", actionVerbs[kind], actionNoun(kind, target), p.Actor(), outcome),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return res, err
}

// RotateHostToken replaces an agent host's token, records who did it and returns the new token. The management CLI
// is the only caller, which is why it takes an actor rather than a principal.
func (s *Service) RotateHostToken(ctx context.Context, host model.Host, actor string) (string, error) {
	secret, err := s.st.Org(host.OrgID).RotateHostToken(ctx, host.ID)
	if err != nil {
		return "", err
	}
	err = s.Emit(ctx, host.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     model.EventAction,
		Subject:  host.Name,
		Message:  fmt.Sprintf("rotated the token of host %s", host.Name),
		Severity: model.Info,
		Actor:    actor,
	})
	if err != nil {
		return "", fmt.Errorf("the old token is ended but no event was written; run host rotate again: %w", err)
	}
	return secret, nil
}
