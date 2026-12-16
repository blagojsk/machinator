package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestProjectStartsWithTwoEnvironments is the promise AddProject makes: a
// project never exists without production and staging.
func TestProjectStartsWithTwoEnvironments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)

	project, err := org.AddProject(ctx, "shop", "the storefront")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	envs, err := org.ListEnvironments(ctx, project.ID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	got := make([]string, 0, len(envs))
	for _, e := range envs {
		got = append(got, e.Name)
	}
	// ListEnvironments sorts by name, so production comes before staging.
	if len(got) != 2 || got[0] != "production" || got[1] != "staging" {
		t.Errorf("environments = %v, want [production staging]", got)
	}
	if _, err := org.AddProject(ctx, "shop", ""); err == nil {
		t.Error("a second project named shop was created")
	}
}

func TestProjectLookupsAndUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, err := org.AddProject(ctx, "shop", "the storefront")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := org.ProjectByID(ctx, project.ID)
		if err != nil || got.Name != "shop" {
			t.Fatalf("ProjectByID = %+v, %v", got, err)
		}
	})
	t.Run("by name", func(t *testing.T) {
		got, err := org.ProjectByName(ctx, "shop")
		if err != nil || got.ID != project.ID {
			t.Fatalf("ProjectByName = %+v, %v", got, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := org.ProjectByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("ProjectByID(nope) = %v, want ErrNotFound", err)
		}
	})
	t.Run("update", func(t *testing.T) {
		updated, err := org.UpdateProject(ctx, project.ID, "store", "renamed")
		if err != nil {
			t.Fatalf("UpdateProject: %v", err)
		}
		if updated.Name != "store" || updated.Description != "renamed" {
			t.Errorf("UpdateProject = %+v", updated)
		}
	})
}

// TestApplicationsAndHosts covers the whole of what an application is: it
// belongs to one environment, it names hosts, and a host's applications are
// found through that array.
func TestApplicationsAndHosts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	web, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	db, _, err := org.AddHost(ctx, "db-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project, prod := projectWithProduction(t, org, "shop")

	app, err := org.AddApplication(ctx, model.Application{
		ProjectID:     project.ID,
		EnvironmentID: prod.ID,
		Name:          "storefront",
		Kind:          model.KindCompose,
		Source:        model.SourceOf(model.KindCompose, "github.com/acme/shop"),
		Hosts:         []string{web.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	t.Run("source round trips", func(t *testing.T) {
		got, err := org.ApplicationByID(ctx, app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if got.Source["ref"] != "github.com/acme/shop" || got.Source["kind"] != "compose" {
			t.Errorf("source = %v", got.Source)
		}
	})

	t.Run("on the host it names", func(t *testing.T) {
		apps, err := org.ApplicationsOnHost(ctx, web.ID)
		if err != nil {
			t.Fatalf("ApplicationsOnHost: %v", err)
		}
		if len(apps) != 1 || apps[0].ID != app.ID {
			t.Fatalf("applications on web-1 = %+v", apps)
		}
	})

	t.Run("not on a host it does not", func(t *testing.T) {
		apps, err := org.ApplicationsOnHost(ctx, db.ID)
		if err != nil {
			t.Fatalf("ApplicationsOnHost: %v", err)
		}
		if len(apps) != 0 {
			t.Fatalf("applications on db-1 = %+v, want none", apps)
		}
	})

	t.Run("update replaces hosts", func(t *testing.T) {
		app.Hosts = []string{db.ID}
		if _, err := org.UpdateApplication(ctx, app); err != nil {
			t.Fatalf("UpdateApplication: %v", err)
		}
		onWeb, err := org.ApplicationsOnHost(ctx, web.ID)
		if err != nil {
			t.Fatalf("ApplicationsOnHost: %v", err)
		}
		if len(onWeb) != 0 {
			t.Errorf("web-1 still runs %+v", onWeb)
		}
	})

	t.Run("unknown kind is refused", func(t *testing.T) {
		_, err := org.AddApplication(ctx, model.Application{
			ProjectID: project.ID, EnvironmentID: prod.ID, Name: "other", Kind: "helm",
		})
		if err == nil {
			t.Fatal("an unknown kind was accepted")
		}
	})

	t.Run("names are unique per environment", func(t *testing.T) {
		staging, err := org.EnvironmentByName(ctx, project.ID, "staging")
		if err != nil {
			t.Fatalf("EnvironmentByName: %v", err)
		}
		// The same name in the other environment is fine; in the same one it
		// is not.
		if _, err := org.AddApplication(ctx, model.Application{
			ProjectID: project.ID, EnvironmentID: staging.ID, Name: "storefront", Kind: model.KindImage,
		}); err != nil {
			t.Fatalf("AddApplication in staging: %v", err)
		}
		if _, err := org.AddApplication(ctx, model.Application{
			ProjectID: project.ID, EnvironmentID: staging.ID, Name: "storefront", Kind: model.KindImage,
		}); err == nil {
			t.Error("a duplicate name in one environment was accepted")
		}
	})
}

// TestDeleteProjectTakesEverythingWithIt is what the cascade and the two
// explicit deletes beside it are for: nothing is left pointing at a project
// that is gone.
func TestDeleteProjectTakesEverythingWithIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	project, prod := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: prod.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if err := org.SetTag(ctx, model.TagApplication, app.ID, "payments"); err != nil {
		t.Fatalf("SetTag: %v", err)
	}
	set(t, org, model.Variable{Scope: model.ApplicationScope, ScopeID: app.ID, Name: "URL", Value: "x"})

	if err := org.DeleteProject(ctx, project.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	apps, err := org.ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		t.Fatalf("ListApplications: %v", err)
	}
	if len(apps) != 0 {
		t.Errorf("applications left behind: %+v", apps)
	}
	tags, err := org.Tags(ctx, store.TagFilter{})
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	if len(tags) != 0 {
		t.Errorf("tags left behind: %+v", tags)
	}
	vars, err := org.ListVariables(ctx, store.VariableFilter{})
	if err != nil {
		t.Fatalf("ListVariables: %v", err)
	}
	if len(vars) != 0 {
		t.Errorf("variables left behind: %+v", vars)
	}
}

func TestTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, _ := projectWithProduction(t, org, "shop")
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	for _, tag := range []struct {
		kind   model.TagKind
		target string
		tag    string
	}{
		{model.TagProject, project.ID, "payments"},
		{model.TagHost, host.ID, "payments"},
		{model.TagHost, host.ID, "eu-west"},
	} {
		if err := org.SetTag(ctx, tag.kind, tag.target, tag.tag); err != nil {
			t.Fatalf("SetTag(%s): %v", tag.tag, err)
		}
	}

	t.Run("setting twice is not an error", func(t *testing.T) {
		if err := org.SetTag(ctx, model.TagProject, project.ID, "payments"); err != nil {
			t.Fatalf("SetTag again: %v", err)
		}
	})

	t.Run("by tag, across kinds", func(t *testing.T) {
		tags, err := org.Tags(ctx, store.TagFilter{Tag: "payments"})
		if err != nil {
			t.Fatalf("Tags: %v", err)
		}
		if len(tags) != 2 {
			t.Fatalf("tags = %+v, want the project and the host", tags)
		}
	})

	t.Run("by kind", func(t *testing.T) {
		tags, err := org.Tags(ctx, store.TagFilter{Kind: model.TagHost})
		if err != nil {
			t.Fatalf("Tags: %v", err)
		}
		if len(tags) != 2 {
			t.Fatalf("host tags = %+v, want two", tags)
		}
	})

	t.Run("unset", func(t *testing.T) {
		if err := org.UnsetTag(ctx, model.TagHost, host.ID, "eu-west"); err != nil {
			t.Fatalf("UnsetTag: %v", err)
		}
		if err := org.UnsetTag(ctx, model.TagHost, host.ID, "eu-west"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("UnsetTag twice = %v, want ErrNotFound", err)
		}
	})
}

// TestProjectsDoNotCrossOrganizations is the boundary, at the layer that has
// to hold it: one organization's handle finds nothing of another's.
func TestProjectsDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, a := storetest.OrgFixture(t)
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := st.Org(other.ID)

	project, prod := projectWithProduction(t, a, "shop")
	app, err := a.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: prod.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	tests := []struct {
		name string
		call func() error
	}{
		{"project by id", func() error { _, err := b.ProjectByID(ctx, project.ID); return err }},
		{"project by name", func() error { _, err := b.ProjectByName(ctx, "shop"); return err }},
		{"environment", func() error { _, err := b.EnvironmentByID(ctx, prod.ID); return err }},
		{"application", func() error { _, err := b.ApplicationByID(ctx, app.ID); return err }},
		{"delete project", func() error { return b.DeleteProject(ctx, project.ID) }},
		{"delete application", func() error { return b.DeleteApplication(ctx, app.ID) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s = %v, want ErrNotFound", tc.name, err)
			}
		})
	}

	t.Run("listing sees nothing", func(t *testing.T) {
		projects, err := b.ListProjects(ctx)
		if err != nil {
			t.Fatalf("ListProjects: %v", err)
		}
		if len(projects) != 0 {
			t.Errorf("the other organization sees %+v", projects)
		}
	})

	// The same name in another organization is not taken: that is what
	// "unique per organization" means, and a hosted hub depends on it.
	t.Run("the same name is free", func(t *testing.T) {
		if _, err := b.AddProject(ctx, "shop", ""); err != nil {
			t.Errorf("AddProject in the other organization: %v", err)
		}
	})
}

// projectWithProduction creates a project and returns it with its production
// environment, which is what most of these tests want next.
func projectWithProduction(t *testing.T, org *store.OrgStore, name string) (model.Project, model.Environment) {
	t.Helper()
	ctx := context.Background()
	project, err := org.AddProject(ctx, name, "")
	if err != nil {
		t.Fatalf("AddProject(%s): %v", name, err)
	}
	env, err := org.EnvironmentByName(ctx, project.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName(production): %v", err)
	}
	return project, env
}
