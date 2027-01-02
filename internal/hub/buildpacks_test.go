package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// registryFor stores one registry credential on the fixture's organization.
func (f *deployFixture) registryFor(t *testing.T, name string) model.Registry {
	t.Helper()
	reg, err := f.CreateRegistry(context.Background(), f.actor, name, "registry.test", "acme", "hunter2-hunter2")
	if err != nil {
		t.Fatalf("CreateRegistry(%q): %v", name, err)
	}
	return reg
}

// builtApplication replaces the fixture's compose application with one of a
// built kind, optionally on a registry and a build host.
func (f *deployFixture) builtApplication(t *testing.T, kind model.ApplicationKind, registryID, buildHostID string) model.Application {
	t.Helper()
	app := f.app
	app.Kind = kind
	app.Source = model.Source{"kind": string(kind), "url": "https://example.test/acme/shop.git", "ref": "main"}
	app.RegistryID = registryID
	app.BuildHostID = buildHostID
	updated, err := f.UpdateApplication(context.Background(), f.actor, app)
	if err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	f.app = updated
	return updated
}

func TestApplicationRefusesAnImpossibleBuildHost(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	builder := f.online(t, "builder-1")
	reg := f.registryFor(t, "ghcr")

	for _, tc := range []struct {
		name       string
		registryID string
		buildHost  string
		want       error
	}{
		{
			name:      "a build host with nowhere to push",
			buildHost: builder.ID,
			want:      ErrBuildHostNeedsRegistry,
		},
		{
			name:       "a build host that also runs the application",
			registryID: reg.ID,
			buildHost:  f.host.ID,
			want:       ErrBuildHostIsTarget,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := f.app
			app.Kind = model.KindDockerfile
			app.RegistryID = tc.registryID
			app.BuildHostID = tc.buildHost
			_, err := f.UpdateApplication(ctx, f.actor, app)
			if !errors.Is(err, tc.want) {
				t.Fatalf("UpdateApplication error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDeleteRegistryRefusedWhileAnApplicationUsesIt(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	reg := f.registryFor(t, "ghcr")
	f.builtApplication(t, model.KindDockerfile, reg.ID, "")

	err := f.DeleteRegistry(ctx, f.actor, reg.ID)
	if !errors.Is(err, ErrRegistryInUse) {
		t.Fatalf("DeleteRegistry error = %v, want %v", err, ErrRegistryInUse)
	}
	app := f.app
	app.RegistryID = ""
	if _, err := f.UpdateApplication(ctx, f.actor, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.DeleteRegistry(ctx, f.actor, reg.ID); err != nil {
		t.Fatalf("DeleteRegistry: %v", err)
	}
}
