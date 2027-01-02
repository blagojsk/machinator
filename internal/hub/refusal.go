package hub

import (
	"errors"
	"slices"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// ErrMonitorOnly refuses every act: the hub reads hosts and changes nothing on one or at a provider.
var ErrMonitorOnly = errors.New("refused: machinator only monitors")

// refusals are the errors that are the caller's to fix, so their text is theirs to read.
var refusals = []error{
	model.ErrRefused, model.ErrInvalidGrantRole, store.ErrNameTaken,
	model.ErrInvalidName, model.ErrInvalidSnooze, ErrMonitorOnly,
}

// IsRefusal reports whether err refuses what was asked. The API, MCP and the dashboard show such an error's text and
// log any other.
func IsRefusal(err error) bool {
	var planLimit *model.PlanLimitError
	if errors.As(err, &planLimit) {
		return true
	}
	return slices.ContainsFunc(refusals, func(target error) bool { return errors.Is(err, target) })
}

// told are the hub's named states: no refusal of an input, and still the reader's to know. refusals is not widened
// by them, since it decides the API's statuses. None of them is wrapped with a cause.
var told = []error{
	store.ErrNotFound, ErrHostUnreachable, ErrCommandTimeout, ErrForbidden, ErrOrganizationDisabled,
}

// isTold reports whether err's own text may be written where a member reads it.
func isTold(err error) bool {
	return IsRefusal(err) || slices.ContainsFunc(told, func(target error) bool { return errors.Is(err, target) })
}

// storedText is what may be written for err where a member reads it: its own text when it is told, and otherwise
// fixed words about what failed, with the cause logged. attrs name the row in that log line.
func (s *Service) storedText(err error, what string, attrs ...any) string {
	if isTold(err) {
		return err.Error()
	}
	s.log.Error("hub: stored a failure without its cause", append([]any{"what", what, "error", err}, attrs...)...)
	switch {
	case errors.Is(err, store.ErrNoSecretsKey):
		return "no secrets key configured"
	case errors.Is(err, store.ErrDecrypt):
		return "could not decrypt a stored value"
	}
	return what + " failed; the hub's log has the cause"
}
