package hub

import (
	"context"

	"github.com/blagojsk/machinator/v2/internal/model"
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
