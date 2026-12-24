package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Projects, environments, applications and tags. Every read takes a
// [model.Principal] and reaches the store through the handle built from it,
// exactly as the reads in reads.go do; every write records an action event
// naming the principal, because creating or removing one of these changes
// what the hub holds and who did it is the point of the event log.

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

// AddProject creates a project, with the two environments every project
// starts with, and records who created it.
func (s *Service) AddProject(ctx context.Context, p model.Principal, name, description string) (model.Project, error) {
	if err := requireOwnerOrAdmin(p); err != nil {
		return model.Project{}, err
	}
	created, err := s.org(p).AddProject(ctx, name, description)
	if err != nil {
		return model.Project{}, err
	}
	s.action(ctx, p, created.Name, fmt.Sprintf("project %s added by %s", created.Name, p.Actor()))
	return created, nil
}

// UpdateProject renames a project or changes its description.
func (s *Service) UpdateProject(ctx context.Context, p model.Principal, id, name, description string) (model.Project, error) {
	if err := mayOperate(p, id); err != nil {
		return model.Project{}, err
	}
	updated, err := s.org(p).UpdateProject(ctx, id, name, description)
	if err != nil {
		return model.Project{}, err
	}
	s.action(ctx, p, updated.Name, fmt.Sprintf("project %s updated by %s", updated.Name, p.Actor()))
	return updated, nil
}

// DeleteProject removes a project with everything under it. The project and
// its applications' domains are read first, both so the event can name the
// project after the delete has left nothing to ask, and so every host one of
// those domains named can be sent its route set again once they are gone.
func (s *Service) DeleteProject(ctx context.Context, p model.Principal, id string) error {
	if err := mayOperate(p, id); err != nil {
		return err
	}
	project, err := s.org(p).ProjectByID(ctx, id)
	if err != nil {
		return err
	}
	domains, err := s.domainsUnder(ctx, p, store.ApplicationFilter{ProjectID: id})
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteProject(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, project.Name, fmt.Sprintf("project %s removed by %s", project.Name, p.Actor()))
	s.reconfigureAffectedHosts(ctx, p, domains)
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

// AddEnvironment adds an environment to a project and records who added it.
func (s *Service) AddEnvironment(ctx context.Context, p model.Principal, projectID, name string) (model.Environment, error) {
	if err := mayOperate(p, projectID); err != nil {
		return model.Environment{}, err
	}
	env, err := s.org(p).AddEnvironment(ctx, projectID, name)
	if err != nil {
		return model.Environment{}, err
	}
	s.action(ctx, p, env.Name, fmt.Sprintf("environment %s added by %s", env.Name, p.Actor()))
	return env, nil
}

// UpdateEnvironment renames an environment.
func (s *Service) UpdateEnvironment(ctx context.Context, p model.Principal, id, name string) (model.Environment, error) {
	if err := s.mayOperateEnvironment(ctx, p, id); err != nil {
		return model.Environment{}, err
	}
	env, err := s.org(p).UpdateEnvironment(ctx, id, name)
	if err != nil {
		return model.Environment{}, err
	}
	s.action(ctx, p, env.Name, fmt.Sprintf("environment %s updated by %s", env.Name, p.Actor()))
	return env, nil
}

// DeleteEnvironment removes an environment and its applications, and sends
// every host one of their domains named its route set again -- see
// DeleteProject.
func (s *Service) DeleteEnvironment(ctx context.Context, p model.Principal, id string) error {
	env, err := s.org(p).EnvironmentByID(ctx, id)
	if err != nil {
		return err
	}
	if err := mayOperate(p, env.ProjectID); err != nil {
		return err
	}
	domains, err := s.domainsUnder(ctx, p, store.ApplicationFilter{EnvironmentID: id})
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteEnvironment(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, env.Name, fmt.Sprintf("environment %s removed by %s", env.Name, p.Actor()))
	s.reconfigureAffectedHosts(ctx, p, domains)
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

// Application returns one application by id, without the environment its
// path would otherwise have to name. It is what a page or an endpoint
// holding a deployment uses: the deployment names the application and
// nothing above it, and an application another organization holds is not
// found here exactly as it is not found anywhere else.
func (s *Service) Application(ctx context.Context, p model.Principal, id string) (model.Application, error) {
	app, err := s.org(p).ApplicationByID(ctx, id)
	if err == nil {
		err = reaches(p, app.ProjectID)
	}
	return s.withApplicationHealth(ctx, p, app, err)
}

// AddApplication creates an application in one environment. a.Hosts arrives
// as whatever a caller typed -- ids or names -- and is resolved here, so what
// the row holds is always ids and a host in another organization is a 404
// rather than a stored string nothing points at.
func (s *Service) AddApplication(ctx context.Context, p model.Principal, a model.Application) (model.Application, error) {
	if err := s.mayOperateEnvironment(ctx, p, a.EnvironmentID); err != nil {
		return model.Application{}, err
	}
	a, err := s.resolveApplicationFields(ctx, p, a)
	if err != nil {
		return model.Application{}, err
	}
	created, err := s.org(p).AddApplication(ctx, a)
	if err != nil {
		return model.Application{}, err
	}
	s.action(ctx, p, created.Name, fmt.Sprintf("application %s added by %s", created.Name, p.Actor()))
	return s.withApplicationHealth(ctx, p, created, nil)
}

// UpdateApplication replaces an application's name, kind, source and hosts.
func (s *Service) UpdateApplication(ctx context.Context, p model.Principal, a model.Application) (model.Application, error) {
	if err := s.mayOperateApplication(ctx, p, a.ID); err != nil {
		return model.Application{}, err
	}
	a, err := s.resolveApplicationFields(ctx, p, a)
	if err != nil {
		return model.Application{}, err
	}
	updated, err := s.org(p).UpdateApplication(ctx, a)
	if err != nil {
		return model.Application{}, err
	}
	s.action(ctx, p, updated.Name, fmt.Sprintf("application %s updated by %s", updated.Name, p.Actor()))
	return s.withApplicationHealth(ctx, p, updated, nil)
}

// DeleteApplication removes an application, its tags and its variables, and
// sends every host one of its domains named its route set again -- see
// DeleteProject.
func (s *Service) DeleteApplication(ctx context.Context, p model.Principal, id string) error {
	app, err := s.org(p).ApplicationByID(ctx, id)
	if err != nil {
		return err
	}
	if err := mayOperate(p, app.ProjectID); err != nil {
		return err
	}
	domains, err := s.org(p).Domains(ctx, id)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteApplication(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("application %s removed by %s", app.Name, p.Actor()))
	s.reconfigureAffectedHosts(ctx, p, domains)
	return nil
}

// domainsUnder returns every domain of every application f matches, for a
// cascading delete above an application: an environment or a project has no
// domains of its own, only its applications do.
func (s *Service) domainsUnder(ctx context.Context, p model.Principal, f store.ApplicationFilter) ([]model.Domain, error) {
	apps, err := s.org(p).ListApplications(ctx, f)
	if err != nil {
		return nil, err
	}
	var domains []model.Domain
	for _, app := range apps {
		ds, err := s.org(p).Domains(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		domains = append(domains, ds...)
	}
	return domains, nil
}

// resolveApplicationFields turns everything a caller may have named rather
// than identified into what the row holds, and refuses the paths a deploy
// would refuse later. It runs on the way into both writes, so an application
// created through the API and one created through MCP are checked the same.
//
// The git source, the registry and the build host are resolved here for the
// same reason the hosts are: a name is what a person types, an id is what the
// row means, and one in another organization must be a 404 rather than a
// foreign key error or a string nothing points at.
func (s *Service) resolveApplicationFields(ctx context.Context, p model.Principal, a model.Application) (model.Application, error) {
	hosts, err := s.resolveHosts(ctx, p, a.Hosts)
	if err != nil {
		return model.Application{}, err
	}
	a.Hosts = hosts
	if a.SourceID != "" {
		src, err := s.ResolveGitSource(ctx, p, a.SourceID)
		if err != nil {
			return model.Application{}, err
		}
		a.SourceID = src.ID
	}
	if a.RegistryID != "" {
		reg, err := s.ResolveRegistry(ctx, p, a.RegistryID)
		if err != nil {
			return model.Application{}, err
		}
		a.RegistryID = reg.ID
	}
	if a.BuildHostID != "" {
		host, err := s.ResolveHost(ctx, p, a.BuildHostID)
		if err != nil {
			return model.Application{}, err
		}
		a.BuildHostID = host.ID
	}
	if err := checkBuildFields(a); err != nil {
		return model.Application{}, err
	}
	if a.BaseDir != "" && !model.ValidRepositoryPath(a.BaseDir) {
		return model.Application{}, model.Refused(
			fmt.Errorf("base directory %q is not a path inside the repository", a.BaseDir))
	}
	paths := make([]string, 0, len(a.WatchPaths))
	for _, watch := range a.WatchPaths {
		if watch == "" {
			continue
		}
		if !model.ValidRepositoryPath(watch) {
			return model.Application{}, model.Refused(fmt.Errorf("watch path %q is not a path inside the repository", watch))
		}
		paths = append(paths, watch)
	}
	a.WatchPaths = paths
	return a, nil
}

// checkBuildFields refuses the two arrangements a build could not come out
// of, and the build paths a deploy would refuse later.
//
// A build host with no registry is the first: the image is built on one
// machine and run on another, and a registry is the only way it travels --
// refusing here is a sentence about the application, where letting it through
// would be a deploy that built something with nowhere to put it.
//
// A build host that is also one of the application's own hosts is the second.
// A deploy of a built application writes one row on the builder and one per
// target host, and which row is which is decided by the host it names; one
// host in both roles would be one row for two jobs.
func checkBuildFields(a model.Application) error {
	if a.BuildHostID != "" && a.RegistryID == "" {
		return fmt.Errorf("%s builds on another host and has nowhere to push the image: %w",
			a.Name, ErrBuildHostNeedsRegistry)
	}
	for _, host := range a.Hosts {
		if host == a.BuildHostID {
			return fmt.Errorf("%s builds on a host it also runs on: %w", a.Name, ErrBuildHostIsTarget)
		}
	}
	source := model.DeploySourceOf(a.Source)
	for _, path := range []struct{ what, value string }{
		{"dockerfile", source.Dockerfile},
		{"build context", source.Context},
		{"build directory", source.BuildDir},
	} {
		if path.value != "" && !model.ValidRepositoryPath(path.value) {
			return model.Refused(fmt.Errorf("%s %q is not a path inside the repository", path.what, path.value))
		}
	}
	if source.Builder != "" && !model.ValidImageReference(source.Builder) {
		return model.Refused(fmt.Errorf("builder %q is not an image reference", source.Builder))
	}
	return nil
}

// resolveHosts turns whatever a caller named -- ids, names, or a mixture --
// into host ids, through the one resolver every path uses.
func (s *Service) resolveHosts(ctx context.Context, p model.Principal, named []string) ([]string, error) {
	ids := make([]string, 0, len(named))
	seen := make(map[string]bool, len(named))
	for _, name := range named {
		if name == "" {
			continue
		}
		host, err := s.ResolveHost(ctx, p, name)
		if err != nil {
			return nil, err
		}
		if seen[host.ID] {
			continue
		}
		seen[host.ID] = true
		ids = append(ids, host.ID)
	}
	return ids, nil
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
// this file and in variables.go goes through it, which is what makes "who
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

// mayOperateEnvironment resolves an environment's project and asks mayOperate of it.
func (s *Service) mayOperateEnvironment(ctx context.Context, p model.Principal, environmentID string) error {
	project, err := s.projectOfEnvironment(ctx, p, environmentID)
	if err != nil {
		return err
	}
	return mayOperate(p, project)
}

// mayOperateApplication resolves an application's project and asks mayOperate of it.
func (s *Service) mayOperateApplication(ctx context.Context, p model.Principal, applicationID string) error {
	project, err := s.projectOfApplication(ctx, p, applicationID)
	if err != nil {
		return err
	}
	return mayOperate(p, project)
}
