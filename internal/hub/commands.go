package hub

import (
	"context"
	"fmt"

	"github.com/blagojsk/machinator/v2/internal/model"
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

// Each method below returns two independent outcomes and they are not the same
// thing: the error is the plumbing — an unusable name, a host that is not
// polling, an agent that never answered — while the result is what the tool on
// the host had to say.

// UnitLogs fetches the last lines of a unit's journal, optionally narrowed
// by q.Since and q.Match.
func (s *Service) UnitLogs(ctx context.Context, host model.Host, unit string, q LogQuery) (model.CommandResult, error) {
	return s.logs(ctx, host, model.UnitLogs, unit, q)
}

// ContainerLogs fetches the last lines of a container's logs, optionally
// narrowed by q.Since and q.Match.
func (s *Service) ContainerLogs(ctx context.Context, p model.Principal, host model.Host, container string,
	q LogQuery) (model.CommandResult, error) {
	if _, err := s.containerReach(ctx, p, host, container); err != nil {
		return model.CommandResult{}, err
	}
	return s.logs(ctx, host, model.ContainerLogs, container, q)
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
