package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Engine targets. A host's targets are rows the hub owns; no agent is told of them, so none is sampled and
// what is left to read is what an earlier release stored.

// EngineInput is what setting an engine target takes. A postgresql target names exactly one of Database and URL,
// an nginx target no Database and an optional URL.
type EngineInput struct {
	Kind     model.EngineKind
	Name     string
	Database string
	URL      string
}

// Engines returns a host's engine targets, each with its newest sample and never a URL. An empty hostID is every
// host's. The list is never nil.
func (s *Service) Engines(ctx context.Context, p model.Principal, hostID string) ([]model.EngineTarget, error) {
	return s.org(p).EngineTargets(ctx, hostID)
}

// SetEngine creates the target named in.Name on host, or replaces how an existing target of the same kind is
// reached, and reports whether it created one. It writes one action event naming the actor. A URL is sealed by the
// store and appears in no event, log or result.
func (s *Service) SetEngine(ctx context.Context, p model.Principal, host model.Host, in EngineInput) (model.EngineTarget, bool, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.EngineTarget{}, false, err
	}
	if err := refuseAct(); err != nil {
		return model.EngineTarget{}, false, err
	}
	if !in.Kind.Valid() {
		return model.EngineTarget{}, false, model.NewEngineRefusal(fmt.Sprintf("%s is not an engine kind", in.Kind))
	}
	if !model.ValidName(in.Name) {
		return model.EngineTarget{}, false, fmt.Errorf("%w: %q", model.ErrInvalidName, in.Name)
	}
	org := s.org(p)
	input := store.EngineTargetInput{HostID: host.ID, Kind: in.Kind, Name: in.Name}
	switch in.Kind {
	case model.EngineKindPostgreSQL:
		if (in.Database == "") == (in.URL == "") {
			return model.EngineTarget{}, false, model.NewEngineRefusal("a postgresql engine takes exactly one of database and url")
		}
		if in.Database != "" {
			id, err := s.managedPostgreSQL(ctx, org, host, in.Database)
			if err != nil {
				return model.EngineTarget{}, false, err
			}
			input.DatabaseID = id
		}
	case model.EngineKindNginx:
		if in.Database != "" {
			return model.EngineTarget{}, false, model.NewEngineRefusal("an nginx engine takes no database")
		}
	}
	if in.URL != "" {
		normalised, err := model.NormalizeEngineURL(in.Kind, in.URL)
		if err != nil {
			return model.EngineTarget{}, false, err
		}
		input.URL = normalised
	}
	target, created, err := org.SetEngineTarget(ctx, input)
	if err != nil {
		return model.EngineTarget{}, false, err
	}
	s.action(ctx, p, target.Name, fmt.Sprintf("engine %s (%s) set on %s by %s", target.Name, target.Kind, host.Name, p.Actor()))
	return target, created, nil
}

// managedPostgreSQL resolves idOrName to a managed PostgreSQL database on host.
func (s *Service) managedPostgreSQL(ctx context.Context, org *store.OrgStore, host model.Host, idOrName string) (string, error) {
	databases, err := org.DatabasesOnHost(ctx, host.ID)
	if err != nil {
		return "", err
	}
	var byName []model.Database
	for _, d := range databases {
		if d.Engine != model.EnginePostgreSQL {
			continue
		}
		if d.ID == idOrName {
			return d.ID, nil
		}
		if d.Name == idOrName {
			byName = append(byName, d)
		}
	}
	switch len(byName) {
	case 0:
		return "", model.NewEngineRefusal(fmt.Sprintf("database %s is not a postgresql database on this host", idOrName))
	case 1:
		return byName[0].ID, nil
	default:
		return "", model.NewEngineRefusal(fmt.Sprintf("database %s names more than one database on this host; use its id", idOrName))
	}
}

// RemoveEngine deletes the target named name from host and, with it, its series. It writes one action event naming
// the actor.
func (s *Service) RemoveEngine(ctx context.Context, p model.Principal, host model.Host, name string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	target, err := s.org(p).EngineTargetByName(ctx, host.ID, name)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteEngineTarget(ctx, host.ID, name); err != nil {
		return err
	}
	s.action(ctx, p, target.Name, fmt.Sprintf("engine %s (%s) removed from %s by %s", target.Name, target.Kind, host.Name, p.Actor()))
	return nil
}

// EngineMetrics returns one target's samples from since onwards, averaged into buckets of step when step is
// positive, with the tier they were read from, chosen exactly as Metrics chooses one.
func (s *Service) EngineMetrics(ctx context.Context, p model.Principal, host model.Host, name string, since time.Time, step time.Duration) ([]model.EngineSample, model.Tier, error) {
	org := s.org(p)
	target, err := org.EngineTargetByName(ctx, host.ID, name)
	if err != nil {
		return nil, "", err
	}
	tier := s.tierFor(since)
	samples, err := org.EngineSamples(ctx, target.ID, since, step, tier)
	return samples, tier, err
}
