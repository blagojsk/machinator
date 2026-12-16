package hub

import (
	"context"
	"regexp"
	"sort"

	"github.com/blagojsk/machinator/internal/model"
)

// composeProjectLabel is the label Docker Compose sets on every container it
// brings up, naming the project it belongs to. environmentSuffix and
// serviceSuffix are appended to a naming label's own key to find its
// optional refinements -- "com.docker.compose.project" becomes
// "com.docker.compose.project.environment" for compose, and an operator's
// own custom label "deploy.app" becomes "deploy.app.environment" the same
// way.
const (
	composeProjectLabel = "com.docker.compose.project"
	environmentSuffix   = ".environment"
)

// composeProjectTrailingID extracts the id a machinator-owned compose
// project name ends with -- an application's, built by internal/deploy's
// composeProject as "<project>-<environment>-<application>-<application
// id>", or a managed database's, built by [model.ComposeProject] as
// "<project>-<environment>-db-<database id>" -- from a
// com.docker.compose.project label's value. ok is false when the value does
// not end with what either would have put there.
var composeProjectIDPattern = regexp.MustCompile(`-([0-9a-f]{8})$`)

func composeProjectTrailingID(project string) (string, bool) {
	m := composeProjectIDPattern.FindStringSubmatch(project)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// DiscoveredApplications groups a host's containers into the applications an
// existing deployment tool already manages, from the labels it leaves on
// them, excluding whatever machinator itself deployed there -- an
// application and a managed database alike.
func (s *Service) DiscoveredApplications(ctx context.Context, p model.Principal, hostID string) ([]model.DiscoveredApplication, error) {
	org := s.org(p)
	containers, err := org.Containers(ctx, hostID, "")
	if err != nil {
		return nil, err
	}
	ownApps, err := org.ApplicationsOnHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	ownDatabases, err := org.DatabasesOnHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	ownIDs := make(map[string]bool, len(ownApps)+len(ownDatabases))
	for _, a := range ownApps {
		ownIDs[a.ID] = true
	}
	for _, d := range ownDatabases {
		ownIDs[d.ID] = true
	}
	online, err := s.hostOnline(ctx, p, hostID)
	if err != nil {
		return nil, err
	}
	discovered := DiscoverApplications(containers, s.appLabels, ownIDs)
	for i := range discovered {
		discovered[i].Health = ApplicationHealth(discovered[i].Containers, nil, !online)
	}
	return discovered, nil
}

// DiscoverApplications groups containers into the applications an existing
// deployment tool has already labeled, by the compose project label first
// and then, for a container that carries neither it nor a machinator-owned
// one, the label keys named in appLabelKeys, in order -- each container
// classified by the first rule that matches it. A container whose compose
// project label carries one of ownIDs -- an application's or a managed
// database's -- is a machinator deploy, not a discovery, and is skipped:
// the deploys spec is where that id lands in the project name. The
// result is sorted by name, then environment, then source, so it reads the
// same way every time.
//
// A container matching neither rule is not discovered: it stays a bare
// container, exactly as it was before this ran, on the page or tool that
// lists a host's raw containers.
func DiscoverApplications(containers []model.Container, appLabelKeys []string, ownIDs map[string]bool) []model.DiscoveredApplication {
	type key struct {
		name, environment, source string
	}
	groups := make(map[key]*model.DiscoveredApplication)
	order := make([]key, 0)
	for _, c := range containers {
		if project := c.Labels[composeProjectLabel]; project != "" {
			if id, ok := composeProjectTrailingID(project); ok && ownIDs[id] {
				continue
			}
		}
		name, environment, source, ok := classifyContainer(c, appLabelKeys)
		if !ok {
			continue
		}
		k := key{name, environment, source}
		g, exists := groups[k]
		if !exists {
			g = &model.DiscoveredApplication{Name: name, Environment: environment, Source: source, Containers: []model.Container{}}
			groups[k] = g
			order = append(order, k)
		}
		g.Containers = append(g.Containers, c)
	}
	out := make([]model.DiscoveredApplication, 0, len(order))
	for _, k := range order {
		g := *groups[k]
		if g.Source == "compose" {
			g.State = stackState(g.Containers)
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		if out[i].Environment != out[j].Environment {
			return out[i].Environment < out[j].Environment
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// classifyContainer decides which discovered application, if any, a
// container belongs to: the compose project label naming it, or else the
// first of appLabelKeys the container carries. environment is read from the
// same key's own ".environment" refinement, empty when the container
// carries none.
func classifyContainer(c model.Container, appLabelKeys []string) (name, environment, source string, ok bool) {
	if project := c.Labels[composeProjectLabel]; project != "" {
		return project, c.Labels[composeProjectLabel+environmentSuffix], "compose", true
	}
	for _, k := range appLabelKeys {
		if k == "" {
			continue
		}
		if name := c.Labels[k]; name != "" {
			return name, c.Labels[k+environmentSuffix], k, true
		}
	}
	return "", "", "", false
}
