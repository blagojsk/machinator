package hub

import (
	"context"
	"sort"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// composeServiceLabel is the label Docker Compose sets on a container naming the service it runs.
const composeServiceLabel = "com.docker.compose.service"

// stackState is the state of a set of containers: running when every one is, stopped when none is, partial
// otherwise. Anything but running counts as not running, except a container that finished with exit code 0, which
// counts for nothing.
func stackState(containers []model.Container) model.StackState {
	containers = unfinished(containers)
	running := 0
	for _, c := range containers {
		if c.State == containerRunning {
			running++
		}
	}
	switch {
	case running == 0:
		return model.StackStopped
	case running == len(containers):
		return model.StackRunning
	default:
		return model.StackPartial
	}
}

// stackServicesNotRunning names the services of containers that are not running, sorted and distinct.
func stackServicesNotRunning(containers []model.Container) []string {
	var out []string
	for _, c := range unfinished(containers) {
		if c.State != containerRunning {
			out = append(out, serviceName(c))
		}
	}
	return distinctSorted(out)
}

func serviceName(c model.Container) string {
	if service := c.Labels[composeServiceLabel]; service != "" {
		return service
	}
	return c.Name
}

func distinctSorted(names []string) []string {
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for i, n := range names {
		if i == 0 || n != names[i-1] {
			out = append(out, n)
		}
	}
	return out
}

// Stacks groups a host's containers by the compose project label into stacks, sorted by project. The owner is read
// from the id the project name ends with, against the application and database ids machinator deployed on the
// host; nil sets make every stack discovered. It is pure, as DiscoverApplications is: nothing is read or called, so
// HostID is left for the caller to fill.
func Stacks(containers []model.Container, ownApplicationIDs, ownDatabaseIDs map[string]bool) []model.Stack {
	byProject := make(map[string][]model.Container)
	for _, c := range containers {
		project := c.Labels[composeProjectLabel]
		if project == "" || model.IsVerifyContainer(c.Name) {
			continue
		}
		byProject[project] = append(byProject[project], c)
	}
	out := make([]model.Stack, 0, len(byProject))
	for project, members := range byProject {
		sort.Slice(members, func(i, j int) bool { return members[i].Name < members[j].Name })
		services := make([]string, 0, len(members))
		environment := ""
		for _, c := range members {
			services = append(services, serviceName(c))
			if environment == "" {
				environment = c.Labels[composeProjectLabel+environmentSuffix]
			}
		}
		owner := model.StackOwnerDiscovered
		if id, ok := composeProjectTrailingID(project); ok {
			switch {
			case ownApplicationIDs[id]:
				owner = model.StackOwnerApplication
			case ownDatabaseIDs[id]:
				owner = model.StackOwnerDatabase
			}
		}
		out = append(out, model.Stack{
			Project: project, Environment: environment, Owner: owner, State: stackState(members),
			Services: distinctSorted(services), Containers: members,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}

// Stacks lists a host's stacks, every owner included, from the stored container snapshot.
func (s *Service) Stacks(ctx context.Context, p model.Principal, hostID string) ([]model.Stack, error) {
	org := s.org(p)
	containers, err := org.Containers(ctx, hostID, "")
	if err != nil {
		return nil, err
	}
	apps, dbs, err := s.ownIDs(ctx, p, hostID)
	if err != nil {
		return nil, err
	}
	stacks := Stacks(containers, apps, dbs)
	if len(stacks) == 0 {
		return stacks, nil
	}
	online, err := s.hostOnline(ctx, p, hostID)
	if err != nil {
		return nil, err
	}
	for i := range stacks {
		stacks[i].HostID = hostID
		stacks[i].Health = ApplicationHealth(stacks[i].Containers, nil, !online)
	}
	return stacks, nil
}

// Stack returns one stack of a host by its compose project name, or store.ErrNotFound when the snapshot holds none.
func (s *Service) Stack(ctx context.Context, p model.Principal, hostID, project string) (model.Stack, error) {
	stacks, err := s.Stacks(ctx, p, hostID)
	if err != nil {
		return model.Stack{}, err
	}
	for _, stack := range stacks {
		if stack.Project == project {
			return stack, nil
		}
	}
	return model.Stack{}, store.ErrNotFound
}

// ownIDs returns the ids of the applications and of the managed databases the organization runs on the host.
func (s *Service) ownIDs(ctx context.Context, p model.Principal, hostID string) (apps, dbs map[string]bool, err error) {
	org := s.org(p)
	ownApps, err := org.ApplicationsOnHost(ctx, hostID)
	if err != nil {
		return nil, nil, err
	}
	ownDatabases, err := org.DatabasesOnHost(ctx, hostID)
	if err != nil {
		return nil, nil, err
	}
	apps = make(map[string]bool, len(ownApps))
	for _, a := range ownApps {
		apps[a.ID] = true
	}
	dbs = make(map[string]bool, len(ownDatabases))
	for _, d := range ownDatabases {
		dbs[d.ID] = true
	}
	return apps, dbs, nil
}
