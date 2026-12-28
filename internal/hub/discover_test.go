package hub

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

func labeledContainer(name string, labels map[string]string) model.Container {
	return model.Container{ID: name + "-id", Name: name, State: "running", Labels: labels}
}

func TestDiscoverApplications(t *testing.T) {
	tests := []struct {
		name         string
		containers   []model.Container
		appLabelKeys []string
		ownIDs       map[string]bool
		want         []model.DiscoveredApplication
	}{
		{
			name:       "no containers",
			containers: nil,
			want:       []model.DiscoveredApplication{},
		},
		{
			name: "no labels stays undiscovered",
			containers: []model.Container{
				labeledContainer("web", nil),
				labeledContainer("db", map[string]string{}),
			},
			want: []model.DiscoveredApplication{},
		},
		{
			name: "grouped by the compose project label",
			containers: []model.Container{
				labeledContainer("web-1", map[string]string{
					"com.docker.compose.project": "storefront",
					"com.docker.compose.service": "web",
				}),
				labeledContainer("db-1", map[string]string{
					"com.docker.compose.project": "storefront",
					"com.docker.compose.service": "db",
				}),
				labeledContainer("other", map[string]string{
					"com.docker.compose.project": "otherstack",
				}),
			},
			want: []model.DiscoveredApplication{
				{
					Name: "otherstack", Environment: "", Source: "compose", State: model.StackRunning,
					Containers: []model.Container{
						labeledContainer("other", map[string]string{"com.docker.compose.project": "otherstack"}),
					},
				},
				{
					Name: "storefront", Environment: "", Source: "compose", State: model.StackRunning,
					Containers: []model.Container{
						labeledContainer("web-1", map[string]string{
							"com.docker.compose.project": "storefront",
							"com.docker.compose.service": "web",
						}),
						labeledContainer("db-1", map[string]string{
							"com.docker.compose.project": "storefront",
							"com.docker.compose.service": "db",
						}),
					},
				},
			},
		},
		{
			name: "the compose project's own environment refinement",
			containers: []model.Container{
				labeledContainer("web-1", map[string]string{
					"com.docker.compose.project":             "storefront",
					"com.docker.compose.project.environment": "production",
				}),
			},
			want: []model.DiscoveredApplication{
				{
					Name: "storefront", Environment: "production", Source: "compose", State: model.StackRunning,
					Containers: []model.Container{
						labeledContainer("web-1", map[string]string{
							"com.docker.compose.project":             "storefront",
							"com.docker.compose.project.environment": "production",
						}),
					},
				},
			},
		},
		{
			name: "a custom label key from MACHINATOR_HUB_APP_LABELS",
			containers: []model.Container{
				labeledContainer("api", map[string]string{
					"deploy.app":             "billing",
					"deploy.app.environment": "staging",
				}),
			},
			appLabelKeys: []string{"deploy.app"},
			want: []model.DiscoveredApplication{
				{
					Name: "billing", Environment: "staging", Source: "deploy.app",
					Containers: []model.Container{
						labeledContainer("api", map[string]string{
							"deploy.app":             "billing",
							"deploy.app.environment": "staging",
						}),
					},
				},
			},
		},
		{
			name: "a machinator-deployed container is excluded",
			containers: []model.Container{
				labeledContainer("app", map[string]string{
					"com.docker.compose.project": "shop-production-storefront-1a2b3c4d",
				}),
				labeledContainer("other", map[string]string{
					"com.docker.compose.project": "unrelated",
				}),
			},
			ownIDs: map[string]bool{"1a2b3c4d": true},
			want: []model.DiscoveredApplication{
				{
					Name: "unrelated", Environment: "", Source: "compose", State: model.StackRunning,
					Containers: []model.Container{
						labeledContainer("other", map[string]string{"com.docker.compose.project": "unrelated"}),
					},
				},
			},
		},
		{
			name: "a compose row carries its stack's state and a label-key row none",
			containers: []model.Container{
				{ID: "a", Name: "a", State: "running", Labels: map[string]string{
					"com.docker.compose.project": "shop", "deploy.app": "billing"}},
				{ID: "b", Name: "b", State: "exited", Labels: map[string]string{"com.docker.compose.project": "shop"}},
				{ID: "c", Name: "c", State: "exited", Labels: map[string]string{"deploy.app": "ledger"}},
			},
			appLabelKeys: []string{"deploy.app"},
			want: []model.DiscoveredApplication{
				{Name: "ledger", Source: "deploy.app", Containers: []model.Container{
					{ID: "c", Name: "c", State: "exited", Labels: map[string]string{"deploy.app": "ledger"}},
				}},
				{Name: "shop", Source: "compose", State: model.StackPartial, Containers: []model.Container{
					{ID: "a", Name: "a", State: "running", Labels: map[string]string{
						"com.docker.compose.project": "shop", "deploy.app": "billing"}},
					{ID: "b", Name: "b", State: "exited", Labels: map[string]string{"com.docker.compose.project": "shop"}},
				}},
			},
		},
		{
			name: "a compose project id that is not one of ours is discovered normally",
			containers: []model.Container{
				labeledContainer("app", map[string]string{
					"com.docker.compose.project": "shop-production-storefront-deadbeef",
				}),
			},
			ownIDs: map[string]bool{"1a2b3c4d": true},
			want: []model.DiscoveredApplication{
				{
					Name: "shop-production-storefront-deadbeef", Environment: "", Source: "compose", State: model.StackRunning,
					Containers: []model.Container{
						labeledContainer("app", map[string]string{
							"com.docker.compose.project": "shop-production-storefront-deadbeef",
						}),
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DiscoverApplications(tt.containers, tt.appLabelKeys, tt.ownIDs)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("DiscoverApplications() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestServiceDiscoveredApplications drives DiscoveredApplications over a
// real store: a container carrying a custom app-label key is discovered; one
// whose compose project carries an application this organization actually
// deployed to the host is excluded; one whose compose project carries a
// managed database this organization actually runs on the host is excluded
// too; and one whose compose project only looks like a machinator deploy --
// an id naming neither -- is discovered normally. None of this is told to
// DiscoverApplications directly -- Service reads the exclusion set from
// ApplicationsOnHost and DatabasesOnHost itself.
func TestServiceDiscoveredApplications(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.AppLabels = []string{"deploy.app"} })
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	project, err := f.AddProject(ctx, p, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := f.AddApplication(ctx, p, model.Application{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		Name:          "storefront",
		Kind:          model.KindCompose,
		Hosts:         []string{host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	// AddDatabase, not CreateDatabase: this test cares about the row
	// DatabasesOnHost reads, not about the deploy CreateDatabase would queue.
	db, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID: project.ID, EnvironmentID: env.ID, HostID: host.ID,
		Name: "cache", Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	dbProject, err := model.ComposeProject(project.Name, env.Name, model.DatabaseService, db.ID)
	if err != nil {
		t.Fatalf("ComposeProject: %v", err)
	}

	r := report()
	r.Containers = []model.Container{
		{ID: "own", Name: "own", State: containerRunning, Labels: map[string]string{
			"com.docker.compose.project": "shop-production-storefront-" + app.ID,
		}},
		{ID: "owndb", Name: "owndb", State: containerRunning, Labels: map[string]string{
			"com.docker.compose.project": dbProject,
		}},
		{ID: "billing", Name: "billing", State: containerRunning, Labels: map[string]string{
			"deploy.app": "billing",
		}},
		{ID: "unmanaged-db", Name: "unmanaged-db", State: containerRunning, Labels: map[string]string{
			"com.docker.compose.project": "shop-production-db-deadbeef",
		}},
		{ID: "bare", Name: "bare", State: containerRunning},
	}
	f.ingest(t, host, r)
	f.events.take()

	discovered, err := f.DiscoveredApplications(ctx, p, host.ID)
	if err != nil {
		t.Fatalf("DiscoveredApplications: %v", err)
	}
	want := []model.DiscoveredApplication{
		{Name: "billing", Environment: "", Source: "deploy.app", Health: model.ApplicationHealthy, Containers: []model.Container{
			{ID: "billing", Name: "billing", State: containerRunning, Labels: map[string]string{"deploy.app": "billing"}},
		}},
		{Name: "shop-production-db-deadbeef", Environment: "", Source: "compose", State: model.StackRunning,
			Health: model.ApplicationHealthy, Containers: []model.Container{
				{ID: "unmanaged-db", Name: "unmanaged-db", State: containerRunning, Labels: map[string]string{
					"com.docker.compose.project": "shop-production-db-deadbeef",
				}},
			}},
	}
	if !reflect.DeepEqual(discovered, want) {
		t.Errorf("DiscoveredApplications() = %+v, want %+v", discovered, want)
	}
}

func TestDiscoverUnits(t *testing.T) {
	service := func(name, load, active string) model.Unit {
		return model.Unit{Name: name, LoadState: load, ActiveState: active}
	}
	units := []model.Unit{
		service("shop-api.service", "loaded", "active"),
		service("shop-worker.service", "loaded", "failed"),
		service("shop-gone.service", "not-found", "inactive"),
		service("shop-nightly.timer", "loaded", "active"),
		service("backup.service", "loaded", "active"),
	}
	names := func(apps []model.DiscoveredApplication) []string {
		out := []string{}
		for _, a := range apps {
			out = append(out, a.Name)
		}
		return out
	}
	for _, tt := range []struct {
		name  string
		globs []string
		want  []string
	}{
		{"no glob is no application", nil, []string{}},
		{"loaded services that match", []string{"shop-*"}, []string{"shop-api", "shop-worker"}},
		{"any glob may match", []string{"backup.service", "shop-api.service"}, []string{"shop-api", "backup"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := names(discoverUnits(units, tt.globs, false)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("discoverUnits = %v, want %v", got, tt.want)
			}
		})
	}
	got := discoverUnits(units[:1], []string{"shop-api.service"}, false)
	want := []model.DiscoveredApplication{{Name: "shop-api", Source: model.SourceSystemd, Health: model.ApplicationHealthy,
		Containers: []model.Container{}, Unit: &units[0]}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("discoverUnits = %+v, want %+v", got, want)
	}
}

func TestUnitHealth(t *testing.T) {
	for state, want := range map[string]model.ApplicationHealth{
		"active": model.ApplicationHealthy, "reloading": model.ApplicationHealthy, "refreshing": model.ApplicationHealthy,
		"activating": model.ApplicationDegraded, "deactivating": model.ApplicationDegraded,
		"maintenance": model.ApplicationDegraded, "failed": model.ApplicationDown, "inactive": model.ApplicationDown,
	} {
		t.Run(state, func(t *testing.T) {
			if got := unitHealth(model.Unit{ActiveState: state}, false); got != want {
				t.Errorf("health = %s, want %s", got, want)
			}
			if got := unitHealth(model.Unit{ActiveState: state}, true); got != model.ApplicationUnknown {
				t.Errorf("on an offline host: health = %s, want unknown", got)
			}
		})
	}
}

// TestOverviewCountsWhatTheHostLists: the overview, the counts and the host's own list agree, a managed database is in
// none of them, and an application of a project the caller does not reach is not counted.
func TestOverviewCountsWhatTheHostLists(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.AppUnits = []string{"shop-*.service"} })
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	ctx := context.Background()
	p := f.principal("claude")
	host, empty := f.addHost(t, "web-1"), f.addHost(t, "web-2")
	project, err := f.AddProject(ctx, p, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := f.AddApplication(ctx, p, model.Application{ProjectID: project.ID, EnvironmentID: env.ID,
		Name: "storefront", Kind: model.KindCompose, Hosts: []string{host.ID}})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{ProjectID: project.ID, EnvironmentID: env.ID, HostID: host.ID,
		Name: "cache", Engine: model.EnginePostgreSQL, Version: "18-alpine"}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	labelled := func(id, project string) model.Container {
		return model.Container{ID: id, Name: id, State: containerRunning, Labels: map[string]string{composeProjectLabel: project}}
	}
	r := report()
	r.Units = []model.Unit{unit("shop-api.service", "active", "running"), unit("nginx.service", "active", "running")}
	r.Containers = []model.Container{labelled("own", "shop-production-storefront-"+app.ID),
		labelled("owndb", "shop-production-db-"+db.ID), labelled("blog", "blog")}
	f.ingest(t, host, r)

	discovered, err := f.DiscoveredApplications(ctx, p, host.ID)
	if err != nil || len(discovered) != 2 || discovered[0].Name != "blog" || discovered[1].Name != "shop-api" {
		t.Fatalf("DiscoveredApplications = %+v, %v, want blog and shop-api", discovered, err)
	}
	overview, err := f.FleetOverview(ctx, p)
	if err != nil || len(overview.Hosts) != 2 || overview.Hosts[0].Discovered != 2 || overview.Hosts[1].Discovered != 0 {
		t.Errorf("FleetOverview = %+v, %v, want 2 discovered and 0", overview.Hosts, err)
	}
	hosts, err := f.ListHosts(ctx, p)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	limited := p
	limited.Reach = model.Reach{}
	for name, tt := range map[string]struct {
		p    model.Principal
		want int
	}{"every project": {p, 3}, "no project": {limited, 2}} {
		t.Run(name, func(t *testing.T) {
			counts, err := f.ApplicationCounts(ctx, tt.p, hosts)
			if err != nil || counts[host.ID] != tt.want || counts[empty.ID] != 0 {
				t.Errorf("ApplicationCounts = %v, %v, want %d and 0", counts, err, tt.want)
			}
		})
	}
}

func TestServicesOfAnOfflineHostAreUnknown(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.AppUnits, c.OfflineAfter = []string{"shop-api.service"}, time.Minute })
	ctx := context.Background()
	host := f.addHost(t, "web-1")
	r := report()
	r.Units = []model.Unit{unit("shop-api.service", "active", "running")}
	f.ingest(t, host, r)
	health := func() model.ApplicationHealth {
		t.Helper()
		got, err := f.DiscoveredApplications(ctx, f.principal(""), host.ID)
		if err != nil || len(got) != 1 {
			t.Fatalf("DiscoveredApplications = %+v, %v, want one", got, err)
		}
		return got[0].Health
	}
	if got := health(); got != model.ApplicationHealthy {
		t.Errorf("online: health = %s, want healthy", got)
	}
	f.clock.advance(time.Hour)
	f.checkOffline(ctx)
	if got := health(); got != model.ApplicationUnknown {
		t.Errorf("offline: health = %s, want unknown", got)
	}
}

// TestApplicationCountsReadInBulk: the overview's counts take a constant number of statements, however many hosts.
func TestApplicationCountsReadInBulk(t *testing.T) {
	f, counter := newCountedFixture(t)
	f.appUnits = []string{"shop-api.service"}
	ctx := context.Background()
	p := f.principal("claude")
	counted := func(want int) int {
		t.Helper()
		hosts, err := f.ListHosts(ctx, p)
		if err != nil {
			t.Fatalf("ListHosts: %v", err)
		}
		before := counter.total()
		counts, err := f.ApplicationCounts(ctx, p, hosts)
		made := counter.total() - before
		sum := 0
		for _, n := range counts {
			sum += n
		}
		if err != nil || sum != want {
			t.Fatalf("ApplicationCounts = %v, %v, want %d in all", counts, err, want)
		}
		return made
	}
	add := func(name string) {
		r := report()
		r.Units = []model.Unit{unit("shop-api.service", "active", "running")}
		f.ingest(t, f.addHost(t, name), r)
	}
	add("web-0")
	one := counted(1)
	for i := 1; i < 10; i++ {
		add(fmt.Sprintf("web-%d", i))
	}
	if ten := counted(10); ten != one {
		t.Errorf("counting on ten hosts made %d statements, on one %d, want the same", ten, one)
	}
}
