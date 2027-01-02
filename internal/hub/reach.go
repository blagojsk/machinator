package hub

import (
	"context"
	"fmt"
	"slices"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The refusals of a principal that does not reach every project. Both wrap ErrForbidden, and the API answers them
// with their own sentence, since "forbidden" alone would send a caller looking for a scope.
var (
	// ErrTokenRestricted is the refusal of an organization-scoped write to a token restricted to one project.
	ErrTokenRestricted = fmt.Errorf("%w: token is restricted to a project", ErrForbidden)
	// ErrNeedsEveryProject is the refusal of a write that reaches every project to a principal that does not.
	ErrNeedsEveryProject = fmt.Errorf("%w: this needs access to every project", ErrForbidden)
)

// reaches answers store.ErrNotFound, the door's 404, for a project the principal does not reach.
func reaches(p model.Principal, projectID string) error {
	if p.Reach.Reaches(projectID) {
		return nil
	}
	return fmt.Errorf("project %q: %w", projectID, store.ErrNotFound)
}

// mayOperate is reaches plus the effective role: a principal that reaches every project acts under its scopes, and
// any other needs operator or above in the project, or gets ErrForbidden.
func mayOperate(p model.Principal, projectID string) error {
	if err := reaches(p, projectID); err != nil {
		return err
	}
	if p.Reach.All() {
		return nil
	}
	switch p.Reach.RoleIn(projectID) {
	case model.RoleOwner, model.RoleAdmin, model.RoleOperator:
		return nil
	}
	return fmt.Errorf("%w: your role in this project does not allow it", ErrForbidden)
}

// refuseRestrictedToken is the first line of every organization-scoped write: a token restricted to a project
// writes only what hangs off that project.
func refuseRestrictedToken(p model.Principal) error {
	if p.Token != nil && p.Token.ProjectID != "" {
		return ErrTokenRestricted
	}
	return nil
}

// requireEveryProject refuses a principal that does not reach every project: a restricted token with its own
// message, any other with the general one.
func requireEveryProject(p model.Principal) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	if !p.Reach.All() {
		return ErrNeedsEveryProject
	}
	return nil
}

// requireOwnerOrAdmin is requireEveryProject for the operations that also name a person's role: a person needs owner
// or admin, and a token that reaches every project passes on its scopes.
func requireOwnerOrAdmin(p model.Principal) error {
	if err := requireEveryProject(p); err != nil {
		return err
	}
	if p.Token == nil && p.Role != model.RoleOwner && p.Role != model.RoleAdmin {
		return fmt.Errorf("%w: this needs the owner or admin role", ErrForbidden)
	}
	return nil
}

// applicationProjects is the project of every application of the organization by application id, from one read of
// the applications, for the lists that carry an application id and no project.
func (s *Service) applicationProjects(ctx context.Context, p model.Principal) (map[string]string, error) {
	apps, err := s.org(p).ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(apps))
	for _, a := range apps {
		out[a.ID] = a.ProjectID
	}
	return out, nil
}

// ErrNeedsContainerProject is the refusal of a door that reads inside a container to a principal that does not
// reach the container's project. The container is in a listing the caller can read, so it
// is a 403 and not a 404.
var ErrNeedsContainerProject = fmt.Errorf("%w: this needs access to the container's project", ErrForbidden)

// everyProject is what a stream records when only a principal that reaches every project may read it.
const everyProject = "*"

// containerReach decides whether p may read inside a container, and returns what a stream opened for it records: the
// container's project, or everyProject for a container machinator did not deploy. The owner is resolved for every
// principal, one that reaches everything included.
func (s *Service) containerReach(ctx context.Context, p model.Principal, host model.Host,
	container string) (string, error) {
	project, err := s.containerProject(ctx, p, host, container)
	if err != nil {
		return "", err
	}
	return reachOfProject(p, project)
}

// reachOfProject is the decision of containerReach once the container's project is known, "" being a container that
// belongs to no project.
func reachOfProject(p model.Principal, project string) (string, error) {
	if project == "" {
		if !p.Reach.All() {
			return "", ErrNeedsEveryProject
		}
		return everyProject, nil
	}
	if !p.Reach.Reaches(project) {
		return "", ErrNeedsContainerProject
	}
	return project, nil
}

// containerProject is the project of the application or managed database a container belongs to, read from the
// compose project label in the host's stored snapshot, or "" for a container that belongs to neither or is not in it.
func (s *Service) containerProject(ctx context.Context, p model.Principal, host model.Host, container string) (string, error) {
	containers, err := s.org(p).Containers(ctx, host.ID, "")
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(containers, func(c model.Container) bool { return c.Name == container || c.ID == container })
	if i < 0 {
		return "", nil
	}
	projects, err := s.containerProjects(ctx, p, host, containers[i:i+1])
	if err != nil {
		return "", err
	}
	return projects[containers[i].Name], nil
}

// containerProjects is containerProject for a whole listing of the host's containers, by container name, from one
// read of the host's applications and at most one of its managed databases, and none where no container carries a
// compose project label that names one.
func (s *Service) containerProjects(ctx context.Context, p model.Principal, host model.Host,
	containers []model.Container) (map[string]string, error) {
	org := s.org(p)
	ids := make(map[string]string, len(containers))
	for _, c := range containers {
		if id, ok := composeProjectTrailingID(c.Labels[composeProjectLabel]); ok {
			ids[c.Name] = id
		}
	}
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	apps, err := org.ApplicationsOnHost(ctx, host.ID)
	if err != nil {
		return nil, err
	}
	projectOf := make(map[string]string, len(apps))
	for _, a := range apps {
		projectOf[a.ID] = a.ProjectID
	}
	var databases map[string]string
	for name, id := range ids {
		if project, ok := projectOf[id]; ok {
			out[name] = project
			continue
		}
		if databases == nil {
			dbs, err := org.DatabasesOnHost(ctx, host.ID)
			if err != nil {
				return nil, err
			}
			databases = make(map[string]string, len(dbs))
			for _, d := range dbs {
				databases[d.ID] = d.ProjectID
			}
		}
		out[name] = databases[id]
	}
	return out, nil
}

// mayReadScope reports whether p may be handed what a stream opened under scope carries: the organization's own (""),
// every project's, or one project's.
func mayReadScope(p model.Principal, scope string) bool {
	switch scope {
	case "":
		return true
	case everyProject:
		return p.Reach.All()
	}
	return p.Reach.Reaches(scope)
}

// ContainerRights is what a principal may do inside one container.
type ContainerRights struct{ Read bool }

// ContainerAccess reports what p may do inside each of the given containers of host, by name: read its logs. A page
// draws its links from it, and the doors ask again. The host's containers are resolved to their projects once, not
// once per container.
func (s *Service) ContainerAccess(ctx context.Context, p model.Principal, host model.Host,
	containers []ContainerStatus) (map[string]ContainerRights, error) {
	listed := make([]model.Container, len(containers))
	for i, c := range containers {
		listed[i] = c.Container
	}
	projects, err := s.containerProjects(ctx, p, host, listed)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ContainerRights, len(containers))
	for _, c := range containers {
		_, err := reachOfProject(p, projects[c.Name])
		out[c.Name] = ContainerRights{Read: err == nil}
	}
	return out, nil
}
