package hub

import (
	"errors"
	"net/http"
	"slices"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// ErrMonitorOnly refuses every act: the hub reads hosts and changes nothing on one or at a provider.
var ErrMonitorOnly = errors.New("refused: machinator only monitors")

// refuseAct is the door of every act. It follows the last check of who is asking and comes before anything else the
// act does, so its input is not judged, no row is written and no provider is called.
func refuseAct() error { return ErrMonitorOnly }

// refusals are the errors that are the caller's to fix, so their text is theirs to read.
var refusals = []error{
	model.ErrRefused, model.ErrInvalidGrantRole, store.ErrNameTaken,
	model.ErrInvalidName, model.ErrInvalidVersion, model.ErrInvalidSettings, model.ErrInvalidTask,
	model.ErrInvalidRunbook, model.ErrInvalidSnooze, model.ErrInvalidEngine,
	store.ErrCloudCredentialInUse, store.ErrRunbookInFlight,
	ErrInvalidEnv, ErrServerNotRunning, ErrPreviewDeploy, ErrEnvironmentNeedsProject,
	ErrBuildHostIsTarget, ErrBuildHostNeedsRegistry, ErrGitSourceInUse, ErrGitSourceKind,
	ErrHostNotInApplication, ErrInvalidPort, ErrInvalidRef, ErrNoStorageTarget, ErrNoTunnel,
	ErrNotRestorable, ErrPublicURLRequired, ErrRegistryInUse, ErrRegistryInvalid,
	ErrRelayHost, ErrTunnelProvider, ErrMonitorOnly,
}

// IsRefusal reports whether err refuses what was asked. The API, MCP and the dashboard show such an error's text and
// log any other. A provider's answer is one too: it is its own status and message, and never the request or the
// token that reached it. ErrTunnelInUse is not listed, because it also wraps a failed delete: the store's refusal
// under it is what matches.
func IsRefusal(err error) bool {
	var cloudErr *cloud.Error
	var tunnelErr *tunnel.Error
	var planLimit *model.PlanLimitError
	if errors.As(err, &cloudErr) || errors.As(err, &tunnelErr) || errors.As(err, &planLimit) ||
		IsPreviewConflict(err) || IsPreviewInvalid(err) {
		return true
	}
	return slices.ContainsFunc(refusals, func(target error) bool { return errors.Is(err, target) })
}

// IsProviderOutage reports whether err is a provider's own rate limit, server failure or unreadable answer, which the
// caller may retry, as opposed to a rejection of the request's content such as an unknown region.
func IsProviderOutage(err error) bool {
	var cloudErr *cloud.Error
	if errors.As(err, &cloudErr) {
		return outageStatus(cloudErr.Status)
	}
	var tunnelErr *tunnel.Error
	if errors.As(err, &tunnelErr) {
		return tunnelErr.Unreadable || outageStatus(tunnelErr.Status)
	}
	var github githubOutage
	return errors.As(err, &github)
}

func outageStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

// told are the hub's named states: no refusal of an input, and still the reader's to know. refusals is not widened
// by them, since it decides the API's statuses. None of them is wrapped with a cause.
var told = []error{
	store.ErrNotFound, store.ErrNoHosts, ErrHostUnreachable, ErrCommandTimeout, ErrNoHosts, ErrNothingToRollBackTo,
	ErrNoOnlineHost, ErrForbidden, ErrOrganizationDisabled, ErrRestoreInFlight, ErrDatabaseRemoving,
	ErrDatabaseCreating, ErrStackReapplying,
}

// isTold reports whether err's own text may be written where a member reads it.
func isTold(err error) bool {
	return IsRefusal(err) || IsProviderOutage(err) ||
		slices.ContainsFunc(told, func(target error) bool { return errors.Is(err, target) })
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
	case errors.Is(err, ErrGitHubApp):
		return "github app: github could not be reached or its answer could not be read"
	}
	return what + " failed; the hub's log has the cause"
}
