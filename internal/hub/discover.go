package hub

import (
	"cmp"
	"context"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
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

// DiscoveredApplications returns the applications on a host that machinator did not deploy: the ones an existing
// deployment tool's labels group its containers into, an application and a managed database of machinator's own
// excluded, and the systemd services the hub was told are applications.
func (s *Service) DiscoveredApplications(ctx context.Context, p model.Principal, hostID string) ([]model.DiscoveredApplication, error) {
	host, err := s.org(p).HostByID(ctx, hostID)
	if err != nil {
		return nil, err
	}
	apps, err := s.org(p).ApplicationsOnHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	byHost, err := s.discoverOnHosts(ctx, s.org(p), []model.Host{host}, apps)
	return byHost[host.ID], err
}

// discoverOnHosts is DiscoveredApplications for several hosts, keyed by host id, in a constant number of reads. Every
// host given has an entry. apps holds at least every application deployed to one of them.
func (s *Service) discoverOnHosts(ctx context.Context, org *store.OrgStore, hosts []model.Host, apps []model.Application) (map[string][]model.DiscoveredApplication, error) {
	ids := make([]string, 0, len(hosts))
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	containers, err := org.ContainersOnHosts(ctx, ids)
	if err != nil {
		return nil, err
	}
	var units map[string][]model.Unit
	if len(s.appUnits) > 0 {
		if units, err = org.UnitsOnHosts(ctx, ids); err != nil {
			return nil, err
		}
	}
	databases, err := org.ListDatabases(ctx, "")
	if err != nil {
		return nil, err
	}
	own := make(map[string]map[string]bool, len(hosts))
	for _, h := range hosts {
		own[h.ID] = make(map[string]bool)
	}
	for _, a := range apps {
		for _, h := range a.Hosts {
			if own[h] != nil {
				own[h][a.ID] = true
			}
		}
	}
	for _, d := range databases {
		if own[d.HostID] != nil {
			own[d.HostID][d.ID] = true
		}
	}
	out := make(map[string][]model.DiscoveredApplication, len(hosts))
	for _, h := range hosts {
		found := DiscoverApplications(containers[h.ID], s.appLabels, own[h.ID])
		for i := range found {
			found[i].Health = ApplicationHealth(found[i].Containers, nil, !h.Online)
		}
		found = append(found, discoverUnits(units[h.ID], s.appUnits, !h.Online)...)
		sortDiscovered(found)
		out[h.ID] = found
	}
	return out, nil
}

// ApplicationCounts says how many applications each host runs, keyed by host id: the deployed ones the principal
// reaches and the discovered ones, which is what the host's page lists.
func (s *Service) ApplicationCounts(ctx context.Context, p model.Principal, hosts []model.Host) (map[string]int, error) {
	apps, err := s.org(p).ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		return nil, err
	}
	discovered, err := s.discoverOnHosts(ctx, s.org(p), hosts, apps)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(hosts))
	for id, found := range discovered {
		counts[id] = len(found)
	}
	for _, a := range reachableApplications(p, apps) {
		for _, h := range a.Hosts {
			counts[h]++
		}
	}
	return counts, nil
}

// discoverUnits returns one application per service that matches a glob, named after the unit. A unit systemd only
// knows by name, because another one mentions it, is not one.
func discoverUnits(units []model.Unit, globs []string, offline bool) []model.DiscoveredApplication {
	var out []model.DiscoveredApplication
	for _, u := range units {
		name, service := strings.CutSuffix(u.Name, ".service")
		if !service || u.LoadState == "not-found" || !slices.ContainsFunc(globs, func(g string) bool {
			ok, _ := path.Match(g, u.Name)
			return ok
		}) {
			continue
		}
		out = append(out, model.DiscoveredApplication{
			Name: name, Source: model.SourceSystemd, Health: unitHealth(u, offline), Containers: []model.Container{}, Unit: &u,
		})
	}
	return out
}

// unitHealth derives a service's health from its own state. A unit that restarts, starts or stops is degraded.
func unitHealth(u model.Unit, offline bool) model.ApplicationHealth {
	if offline {
		return model.ApplicationUnknown
	}
	switch u.ActiveState {
	case "active", "reloading", "refreshing":
		return model.ApplicationHealthy
	case "activating", "deactivating", "maintenance":
		return model.ApplicationDegraded
	}
	return model.ApplicationDown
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
	sortDiscovered(out)
	return out
}

// sortDiscovered orders applications by name, then environment, then source.
func sortDiscovered(apps []model.DiscoveredApplication) {
	slices.SortFunc(apps, func(a, b model.DiscoveredApplication) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Environment, b.Environment), cmp.Compare(a.Source, b.Source))
	})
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
