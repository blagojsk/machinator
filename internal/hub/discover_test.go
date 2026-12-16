package hub

import (
	"context"
	"reflect"
	"testing"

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
