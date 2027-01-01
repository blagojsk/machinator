package hub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub/release"
	"github.com/blagojsk/machinator/internal/model"
)

// Releases lists the versions this hub knows about, newest first, with the
// version it is itself running marked. Release visibility crosses no
// tenancy boundary the way a host or a check would: every organization on
// one hub is offered updates to the same binary.
func (s *Service) Releases(ctx context.Context) ([]model.Release, error) {
	if s.releases == nil {
		return nil, ErrReleasesUnavailable
	}
	versions, err := s.releases.Versions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Release, 0, len(versions))
	for _, v := range versions {
		// s.version carries no "v" and v, a GitHub tag, always does.
		// Normalized on both sides, or a hub running the very release it
		// lists would never mark it Current.
		current := s.version != "" && model.NormalizeVersion(v) == model.NormalizeVersion(s.version)
		out = append(out, model.Release{Version: v, Current: current})
	}
	return out, nil
}

// releaseWait is how long an agent's request waits for a download. It is shorter than the agent's own 40 seconds, so the
// agent hears why it has no binary yet.
const releaseWait = 30 * time.Second

// AgentBinary returns one release's agent binary for arch and its own
// SHA-256, for GET /api/agent/release/{version}/{arch} to stream to an
// agent. version is validated with model.ValidVersion before it ever reaches
// GitHub: a target that failed that check on the way into a self_update
// command would otherwise resurface here as a confusing 404 instead of the
// 400 it actually is.
func (s *Service) AgentBinary(ctx context.Context, version, arch string) ([]byte, string, error) {
	if s.releases == nil {
		return nil, "", ErrReleasesUnavailable
	}
	if !model.ValidVersion(version) {
		return nil, "", fmt.Errorf("%w: %q", model.ErrInvalidVersion, version)
	}
	wait, cancel := context.WithTimeout(ctx, releaseWait)
	defer cancel()
	data, sum, err := s.releases.AgentBinary(wait, version, arch)
	if err != nil {
		if errors.Is(err, release.ErrTooSlow) {
			return nil, "", ErrReleaseTooSlow
		}
		if wait.Err() != nil && ctx.Err() == nil {
			return nil, "", ErrReleaseDownloading
		}
		if errors.Is(err, release.ErrNotFound) {
			return nil, "", ErrReleaseNotFound
		}
		return nil, "", err
	}
	return data, sum, nil
}
