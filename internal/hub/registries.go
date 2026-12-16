package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Registries are the credentials the hub holds for an image registry: what a
// kind image pulls a private image with, and what a build host pushes to so
// an image built on one machine can run on another.
//
// Everything here goes through [Service] like every other write: an `act`
// scope is checked at the door that called it, and every write leaves an
// action event naming the actor. There is deliberately **no read that returns
// a password** -- not an endpoint, not a tool, not a CLI subcommand. A
// registry credential is shown to nobody after it is set; an operator who
// lost one replaces it.

// The errors a caller distinguishes.
var (
	// ErrRegistryInUse is returned when a registry an application still
	// reaches an image with is asked to be removed.
	ErrRegistryInUse = errors.New("the registry is still in use")
	// ErrRegistryInvalid is returned for a server, username or password that
	// could not be a registry credential.
	ErrRegistryInvalid = errors.New("invalid registry credential")
	// ErrBuildHostNeedsRegistry is returned when an application names a build
	// host and no registry. An image built on one machine and run on another
	// has to travel, and a registry is the only way it can.
	ErrBuildHostNeedsRegistry = errors.New("a build host needs a registry")
	// ErrBuildHostIsTarget is returned when an application's build host is
	// also one of the hosts it runs on. The two roles are told apart by the
	// host a deployment row names, and one host cannot hold both.
	ErrBuildHostIsTarget = errors.New("the build host cannot also run the application")
)

// ListRegistries returns the organization's registries. The password is not
// on the record at all, so a listing cannot leak one.
func (s *Service) ListRegistries(ctx context.Context, p model.Principal) ([]model.Registry, error) {
	return s.org(p).ListRegistries(ctx)
}

// ResolveRegistry finds a registry by id or, failing that, by name -- the one
// place either is turned into a registry, for the same reason ResolveHost is.
func (s *Service) ResolveRegistry(ctx context.Context, p model.Principal, idOrName string) (model.Registry, error) {
	reg, err := s.org(p).RegistryByID(ctx, idOrName)
	if err == nil {
		return reg, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Registry{}, err
	}
	reg, err = s.org(p).RegistryByName(ctx, idOrName)
	if err != nil {
		return model.Registry{}, fmt.Errorf("registry %q: %w", idOrName, err)
	}
	return reg, nil
}

// CreateRegistry seals the password and stores the credential. What comes
// back is the record every reader sees -- the server and the username, and
// nothing else -- because there is nowhere the password is ever shown again.
func (s *Service) CreateRegistry(ctx context.Context, p model.Principal,
	name, server, username, password string) (model.Registry, error) {
	if err := requireEveryProject(p); err != nil {
		return model.Registry{}, err
	}
	cred := model.RegistryCredential{Server: server, Username: username, Password: password}
	if !cred.Valid() {
		return model.Registry{}, fmt.Errorf(
			"a registry needs a server like registry.example.com, a username and a password: %w", ErrRegistryInvalid)
	}
	reg, err := s.org(p).AddRegistry(ctx, name, cred)
	if err != nil {
		return model.Registry{}, err
	}
	s.action(ctx, p, reg.Name, fmt.Sprintf("registry %s added by %s", reg.Name, p.Actor()))
	return reg, nil
}

// DeleteRegistry removes a registry, refusing while an application still
// reaches an image with it.
func (s *Service) DeleteRegistry(ctx context.Context, p model.Principal, id string) error {
	if err := requireEveryProject(p); err != nil {
		return err
	}
	reg, err := s.org(p).RegistryByID(ctx, id)
	if err != nil {
		return err
	}
	apps, err := s.org(p).ListApplications(ctx, store.ApplicationFilter{RegistryID: id})
	if err != nil {
		return err
	}
	if len(apps) > 0 {
		return fmt.Errorf("%s is used by %d application(s): %w", reg.Name, len(apps), ErrRegistryInUse)
	}
	if err := s.org(p).DeleteRegistry(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, reg.Name, fmt.Sprintf("registry %s removed by %s", reg.Name, p.Actor()))
	return nil
}

// registryCredential resolves an application's registry into the credential
// its deploy carries, and returns nil for an application that names none --
// a public image, or a build that never leaves the host it ran on.
func (s *Service) registryCredential(ctx context.Context, org *store.OrgStore,
	app model.Application) (*model.RegistryCredential, error) {
	if app.RegistryID == "" {
		return nil, nil
	}
	cred, err := org.RegistryCredential(ctx, app.RegistryID)
	if err != nil {
		return nil, err
	}
	return &cred, nil
}
