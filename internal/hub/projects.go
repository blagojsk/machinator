package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Projects, environments, applications and tags. Every read takes a
// [model.Principal] and reaches the store through the handle built from it,
// exactly as the reads in reads.go do; every write records an action event
// naming the principal, because removing one of these changes what the hub
// holds and who did it is the point of the event log.

// ListProjects returns the organization's projects.
func (s *Service) ListProjects(ctx context.Context, p model.Principal) ([]model.Project, error) {
	projects, err := s.org(p).ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	kept := make([]model.Project, 0, len(projects))
	for _, project := range projects {
		if p.Reach.Reaches(project.ID) {
			kept = append(kept, project)
		}
	}
	return kept, nil
}

// ResolveProject finds a project by id or, failing that, by name. It is the
// one place either is turned into a project, for the same reason ResolveHost
// is: a second implementation would eventually accept a different both.
func (s *Service) ResolveProject(ctx context.Context, p model.Principal, idOrName string) (model.Project, error) {
	project, err := s.org(p).ProjectByID(ctx, idOrName)
	if errors.Is(err, store.ErrNotFound) {
		project, err = s.org(p).ProjectByName(ctx, idOrName)
		if err != nil {
			return model.Project{}, fmt.Errorf("project %q: %w", idOrName, err)
		}
	}
	if err != nil {
		return model.Project{}, err
	}
	if err := reaches(p, project.ID); err != nil {
		return model.Project{}, fmt.Errorf("project %q: %w", idOrName, err)
	}
	return project, nil
}

// DeleteProject removes a project with everything under it, and the hub's rows alone: a container, a route or a DNS
// record one of them named stays. The project is read first, so the event can name it.
func (s *Service) DeleteProject(ctx context.Context, p model.Principal, id string) error {
	if err := mayOperate(p, id); err != nil {
		return err
	}
	project, err := s.org(p).ProjectByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteProject(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, project.Name, fmt.Sprintf("project %s removed by %s", project.Name, p.Actor()))
	return nil
}

// ListEnvironments returns a project's environments; an empty projectID
// returns the organization's environments across every project.
func (s *Service) ListEnvironments(ctx context.Context, p model.Principal, projectID string) ([]model.Environment, error) {
	envs, err := s.org(p).ListEnvironments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	kept := make([]model.Environment, 0, len(envs))
	for _, env := range envs {
		if p.Reach.Reaches(env.ProjectID) {
			kept = append(kept, env)
		}
	}
	return kept, nil
}

// ResolveEnvironment finds an environment inside one project, by id or by
// name. The project is part of the question because a name is unique per
// project and not per organization.
func (s *Service) ResolveEnvironment(ctx context.Context, p model.Principal, projectID, idOrName string) (model.Environment, error) {
	if err := reaches(p, projectID); err != nil {
		return model.Environment{}, err
	}
	env, err := s.org(p).EnvironmentByID(ctx, idOrName)
	if err == nil {
		// An id from another project is not this project's environment, and
		// saying so here is what keeps a path that names both consistent.
		if env.ProjectID != projectID {
			return model.Environment{}, fmt.Errorf("environment %q: %w", idOrName, store.ErrNotFound)
		}
		return env, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Environment{}, err
	}
	env, err = s.org(p).EnvironmentByName(ctx, projectID, idOrName)
	if err != nil {
		return model.Environment{}, fmt.Errorf("environment %q: %w", idOrName, err)
	}
	return env, nil
}

// DeleteEnvironment removes an environment and its applications. See DeleteProject for what stays.
func (s *Service) DeleteEnvironment(ctx context.Context, p model.Principal, id string) error {
	env, err := s.org(p).EnvironmentByID(ctx, id)
	if err != nil {
		return err
	}
	if err := mayOperate(p, env.ProjectID); err != nil {
		return err
	}
	if err := s.org(p).DeleteEnvironment(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, env.Name, fmt.Sprintf("environment %s removed by %s", env.Name, p.Actor()))
	return nil
}

// ListApplications returns the organization's applications, narrowed by
// whatever the filter names.
func (s *Service) ListApplications(ctx context.Context, p model.Principal, f store.ApplicationFilter) ([]model.Application, error) {
	apps, err := s.org(p).ListApplications(ctx, f)
	if err != nil {
		return nil, err
	}
	apps = reachableApplications(p, apps)
	return apps, s.fillApplicationHealth(ctx, p, apps)
}

// reachableApplications leaves out the applications of projects the principal does not reach.
func reachableApplications(p model.Principal, apps []model.Application) []model.Application {
	if p.Reach.All() {
		return apps
	}
	kept := make([]model.Application, 0, len(apps))
	for _, app := range apps {
		if p.Reach.Reaches(app.ProjectID) {
			kept = append(kept, app)
		}
	}
	return kept
}

// ApplicationsOnHost returns the applications that run on one host.
func (s *Service) ApplicationsOnHost(ctx context.Context, p model.Principal, hostID string) ([]model.Application, error) {
	apps, err := s.org(p).ApplicationsOnHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	apps = reachableApplications(p, apps)
	return apps, s.fillApplicationHealth(ctx, p, apps)
}

// ResolveApplication finds an application inside one environment, by id or by
// name.
func (s *Service) ResolveApplication(ctx context.Context, p model.Principal, environmentID, idOrName string) (model.Application, error) {
	app, err := s.org(p).ApplicationByID(ctx, idOrName)
	if err == nil {
		if app.EnvironmentID != environmentID {
			return model.Application{}, fmt.Errorf("application %q: %w", idOrName, store.ErrNotFound)
		}
	} else {
		if !errors.Is(err, store.ErrNotFound) {
			return model.Application{}, err
		}
		app, err = s.org(p).ApplicationByName(ctx, environmentID, idOrName)
		if err != nil {
			return model.Application{}, fmt.Errorf("application %q: %w", idOrName, err)
		}
	}
	if err := reaches(p, app.ProjectID); err != nil {
		return model.Application{}, fmt.Errorf("application %q: %w", idOrName, err)
	}
	return s.withApplicationHealth(ctx, p, app, nil)
}

// DeleteApplication removes an application, its tags and its variables. See DeleteProject for what stays.
func (s *Service) DeleteApplication(ctx context.Context, p model.Principal, id string) error {
	app, err := s.org(p).ApplicationByID(ctx, id)
	if err != nil {
		return err
	}
	if err := mayOperate(p, app.ProjectID); err != nil {
		return err
	}
	if err := s.org(p).DeleteApplication(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("application %s removed by %s", app.Name, p.Actor()))
	return nil
}

// Tags returns the organization's tags, narrowed by whatever the filter
// names.
func (s *Service) Tags(ctx context.Context, p model.Principal, f store.TagFilter) ([]model.Tag, error) {
	tags, err := s.org(p).Tags(ctx, f)
	if err != nil || p.Reach.All() {
		return tags, err
	}
	var envs map[string]string
	var apps map[string]string
	kept := make([]model.Tag, 0, len(tags))
	for _, tag := range tags {
		var project string
		switch tag.Kind {
		case model.TagHost:
			kept = append(kept, tag)
			continue
		case model.TagProject:
			project = tag.TargetID
		case model.TagEnvironment:
			if envs == nil {
				all, err := s.org(p).ListEnvironments(ctx, "")
				if err != nil {
					return nil, err
				}
				envs = make(map[string]string, len(all))
				for _, env := range all {
					envs[env.ID] = env.ProjectID
				}
			}
			project = envs[tag.TargetID]
		case model.TagApplication:
			if apps == nil {
				if apps, err = s.applicationProjects(ctx, p); err != nil {
					return nil, err
				}
			}
			project = apps[tag.TargetID]
		}
		if p.Reach.Reaches(project) {
			kept = append(kept, tag)
		}
	}
	return kept, nil
}

// SetTag attaches a tag to a target and records who attached it. The target
// is checked first: a tag carries no foreign key, so this is the only thing
// standing between a typo and a label on nothing.
func (s *Service) SetTag(ctx context.Context, p model.Principal, kind model.TagKind, targetID, tag string) error {
	subject, err := s.tagTarget(ctx, p, kind, targetID)
	if err != nil {
		return err
	}
	if err := s.org(p).SetTag(ctx, kind, targetID, tag); err != nil {
		return err
	}
	s.action(ctx, p, subject, fmt.Sprintf("tag %s added to %s %s by %s", tag, kind, subject, p.Actor()))
	return nil
}

// UnsetTag removes a tag from a target and records who removed it.
func (s *Service) UnsetTag(ctx context.Context, p model.Principal, kind model.TagKind, targetID, tag string) error {
	subject, err := s.tagTarget(ctx, p, kind, targetID)
	if err != nil {
		return err
	}
	if err := s.org(p).UnsetTag(ctx, kind, targetID, tag); err != nil {
		return err
	}
	s.action(ctx, p, subject, fmt.Sprintf("tag %s removed from %s %s by %s", tag, kind, subject, p.Actor()))
	return nil
}

// tagTarget resolves what a tag is being attached to and returns its name.
// The organization's own boundary does the rest: a target another
// organization holds is not found, so a tag cannot be written against it.
func (s *Service) tagTarget(ctx context.Context, p model.Principal, kind model.TagKind, targetID string) (string, error) {
	switch kind {
	case model.TagProject:
		project, err := s.ResolveProject(ctx, p, targetID)
		if err == nil {
			err = mayOperate(p, project.ID)
		}
		return project.Name, err
	case model.TagEnvironment:
		env, err := s.org(p).EnvironmentByID(ctx, targetID)
		if err == nil {
			err = mayOperate(p, env.ProjectID)
		}
		return env.Name, err
	case model.TagApplication:
		app, err := s.org(p).ApplicationByID(ctx, targetID)
		if err == nil {
			err = mayOperate(p, app.ProjectID)
		}
		return app.Name, err
	case model.TagHost:
		if err := refuseRestrictedToken(p); err != nil {
			return "", err
		}
		host, err := s.ResolveHost(ctx, p, targetID)
		return host.Name, err
	}
	return "", fmt.Errorf("%q is not a tag kind", kind)
}

// action records one write as an event that names its actor. Every write in
// this file goes through it, which is what makes "who
// changed this?" one query rather than a habit each method has to keep.
func (s *Service) action(ctx context.Context, p model.Principal, subject, message string) {
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  subject,
		Message:  message,
		Severity: model.Info,
		Actor:    p.Actor(),
	})
}
