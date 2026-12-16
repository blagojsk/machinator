package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// placementFixture holds two projects of one organization, an environment in
// each, and a project of another organization.
type placementFixture struct {
	*cloudFixture
	shop, billing         model.Project
	shopProd, billingProd model.Environment
	foreign               model.Project
}

func newPlacementFixture(t *testing.T) *placementFixture {
	t.Helper()
	ctx := context.Background()
	f := &placementFixture{cloudFixture: newCloudFixture(t)}
	var err error
	if f.shop, err = f.org.AddProject(ctx, "shop", ""); err != nil {
		t.Fatal(err)
	}
	if f.billing, err = f.org.AddProject(ctx, "billing", ""); err != nil {
		t.Fatal(err)
	}
	f.shopProd = f.production(t, f.shop)
	f.billingProd = f.production(t, f.billing)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if f.foreign, err = f.st.Org(other.ID).AddProject(ctx, "shop", ""); err != nil {
		t.Fatal(err)
	}
	return f
}

// production finds the environment every new project starts with.
func (f *placementFixture) production(t *testing.T, p model.Project) model.Environment {
	t.Helper()
	envs, err := f.org.ListEnvironments(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Name == "production" {
			return e
		}
	}
	t.Fatalf("project %s has no production environment", p.Name)
	return model.Environment{}
}

func (f *placementFixture) add(t *testing.T, name, project, environment string) (model.CloudServer, error) {
	t.Helper()
	return f.org.AddCloudServer(context.Background(), model.CloudServer{
		Provider: model.Hetzner, Name: name, Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
		ProjectID: project, EnvironmentID: environment,
	})
}

func (f *placementFixture) count(t *testing.T) int {
	t.Helper()
	servers, err := f.org.ListCloudServers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(servers)
}

func TestAddCloudServerPlacement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newPlacementFixture(t)

	t.Run("a placement round trips through every read", func(t *testing.T) {
		created, err := f.add(t, "placed", f.shop.ID, f.shopProd.ID)
		if err != nil {
			t.Fatalf("AddCloudServer: %v", err)
		}
		if created.ProjectID != f.shop.ID || created.EnvironmentID != f.shopProd.ID {
			t.Errorf("returned placement = %q/%q", created.ProjectID, created.EnvironmentID)
		}
		byID, err := f.org.CloudServerByID(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		byName, err := f.org.CloudServerByName(ctx, "placed")
		if err != nil {
			t.Fatal(err)
		}
		listed, err := f.org.ListCloudServers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		inFlight, err := f.st.Across().CloudServersInFlightAcrossOrganizations(ctx)
		if err != nil {
			t.Fatal(err)
		}
		reads := map[string]model.CloudServer{"by id": byID, "by name": byName}
		for _, s := range listed {
			if s.ID == created.ID {
				reads["list"] = s
			}
		}
		for _, s := range inFlight {
			if s.ID == created.ID {
				reads["in flight"] = s
			}
		}
		if len(reads) != 4 {
			t.Fatalf("only %d reads found the server", len(reads))
		}
		for name, got := range reads {
			if got.ProjectID != f.shop.ID || got.EnvironmentID != f.shopProd.ID {
				t.Errorf("%s: placement = %q/%q", name, got.ProjectID, got.EnvironmentID)
			}
		}
	})

	t.Run("a project alone is stored without an environment", func(t *testing.T) {
		created, err := f.add(t, "project-only", f.shop.ID, "")
		if err != nil {
			t.Fatalf("AddCloudServer: %v", err)
		}
		got, _ := f.org.CloudServerByID(ctx, created.ID)
		if got.ProjectID != f.shop.ID || got.EnvironmentID != "" {
			t.Errorf("placement = %q/%q", got.ProjectID, got.EnvironmentID)
		}
	})

	t.Run("no placement is unchanged", func(t *testing.T) {
		created, err := f.add(t, "unplaced", "", "")
		if err != nil {
			t.Fatalf("AddCloudServer: %v", err)
		}
		got, _ := f.org.CloudServerByID(ctx, created.ID)
		if got.ProjectID != "" || got.EnvironmentID != "" {
			t.Errorf("placement = %q/%q", got.ProjectID, got.EnvironmentID)
		}
	})

	refusals := []struct {
		name, project, environment string
	}{
		{"another organization's project", f.foreign.ID, ""},
		{"an environment of another project", f.shop.ID, f.billingProd.ID},
		{"an environment alone", "", f.shopProd.ID},
		{"an unknown project", "deadbeef", ""},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is not found and writes no row", func(t *testing.T) {
			before := f.count(t)
			if _, err := f.add(t, "refused", tt.project, tt.environment); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("AddCloudServer = %v, want ErrNotFound", err)
			}
			if after := f.count(t); after != before {
				t.Errorf("rows %d -> %d, want no row written", before, after)
			}
		})
	}
}

func TestDeletingAProjectOrEnvironmentUnplacesItsServers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, status := range []model.CloudServerStatus{model.CloudServerRunning, model.CloudServerDeleted} {
		t.Run("project delete, "+string(status), func(t *testing.T) {
			f := newPlacementFixture(t)
			created, err := f.add(t, "web", f.shop.ID, f.shopProd.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == model.CloudServerDeleted {
				err = f.org.MarkCloudServerDeleted(ctx, created.ID)
			} else {
				err = f.org.SetCloudServerStatus(ctx, created.ID, status, "203.0.113.4")
			}
			if err != nil {
				t.Fatal(err)
			}
			before, _ := f.org.CloudServerByID(ctx, created.ID)
			if err := f.org.DeleteProject(ctx, f.shop.ID); err != nil {
				t.Fatalf("DeleteProject: %v", err)
			}
			got, err := f.org.CloudServerByID(ctx, created.ID)
			if err != nil {
				t.Fatalf("the server is gone: %v", err)
			}
			if got.ProjectID != "" || got.EnvironmentID != "" {
				t.Errorf("placement = %q/%q, want none", got.ProjectID, got.EnvironmentID)
			}
			before.ProjectID, before.EnvironmentID = "", ""
			if got != before {
				t.Errorf("another column changed: %+v, was %+v", got, before)
			}
		})
	}

	t.Run("environment delete keeps the project", func(t *testing.T) {
		f := newPlacementFixture(t)
		created, err := f.add(t, "web", f.shop.ID, f.shopProd.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.org.DeleteEnvironment(ctx, f.shopProd.ID); err != nil {
			t.Fatalf("DeleteEnvironment: %v", err)
		}
		got, _ := f.org.CloudServerByID(ctx, created.ID)
		if got.ProjectID != f.shop.ID || got.EnvironmentID != "" {
			t.Errorf("placement = %q/%q, want the project alone", got.ProjectID, got.EnvironmentID)
		}
	})
}
