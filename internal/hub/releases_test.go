package hub

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blagojsk/machinator/internal/hub/release"
)

// slowReleases answers a binary after takes, or with err.
type slowReleases struct {
	takes time.Duration
	err   error
}

func (r slowReleases) Versions(context.Context) ([]string, error) { return nil, nil }

func (r slowReleases) AgentBinary(ctx context.Context, _, _ string) ([]byte, string, error) {
	select {
	case <-time.After(r.takes):
		return []byte("binary"), "sum", r.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

func TestAgentBinarySaysWhyItIsNotThere(t *testing.T) {
	tests := []struct {
		name   string
		source slowReleases
		caller time.Duration
		want   error
	}{
		{"in time", slowReleases{takes: releaseWait - time.Second}, time.Hour, nil},
		{"still downloading", slowReleases{takes: 2 * releaseWait}, time.Hour, ErrReleaseDownloading},
		{"given up", slowReleases{err: release.ErrTooSlow}, time.Hour, ErrReleaseTooSlow},
		{"the agent went away", slowReleases{takes: releaseWait}, time.Second, context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tt.caller)
				defer cancel()
				s := &Service{releases: tt.source}
				if _, _, err := s.AgentBinary(ctx, "v0.3.1", "amd64"); !errors.Is(err, tt.want) {
					t.Errorf("err = %v, want %v", err, tt.want)
				}
			})
		})
	}
}
