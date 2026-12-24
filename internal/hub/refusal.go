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
	ErrRelayHost, ErrTunnelProvider,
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
