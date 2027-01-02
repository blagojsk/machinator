package hub

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

type listedReleases []string

func (r listedReleases) Versions(context.Context) ([]string, error) { return r, nil }

func TestReleasesMarksTheRunningOne(t *testing.T) {
	ctx := context.Background()
	s := &Service{version: "0.3.1", releases: listedReleases{"v0.4.0", "v0.3.1"}}
	got, err := s.Releases(ctx)
	want := []model.Release{{Version: "v0.4.0"}, {Version: "v0.3.1", Current: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Releases = %+v, %v; want %+v", got, err, want)
	}
	if _, err := (&Service{}).Releases(ctx); !errors.Is(err, ErrReleasesUnavailable) {
		t.Errorf("Releases with no source = %v, want ErrReleasesUnavailable", err)
	}
}
