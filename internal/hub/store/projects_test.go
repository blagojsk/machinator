package store_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestProjectLookups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org, rows := earlierStore(t)

	t.Run("list", func(t *testing.T) {
		got, err := org.ListProjects(ctx)
		if err != nil || len(got) != 2 || got[0].Name != "ledger" || got[1].Name != "shop" {
			t.Fatalf("ListProjects = %+v, %v, want ledger and shop", got, err)
		}
	})
	t.Run("by id", func(t *testing.T) {
		got, err := org.ProjectByID(ctx, rows.One.Project)
		if err != nil || got.Name != "shop" || got.Description != "deployed by an earlier release" {
			t.Fatalf("ProjectByID = %+v, %v", got, err)
		}
	})
	t.Run("by name", func(t *testing.T) {
		got, err := org.ProjectByName(ctx, "shop")
		if err != nil || got.ID != rows.One.Project {
			t.Fatalf("ProjectByName = %+v, %v", got, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := org.ProjectByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("ProjectByID(nope) = %v, want ErrNotFound", err)
		}
	})
	t.Run("environments, sorted by name", func(t *testing.T) {
		envs, err := org.ListEnvironments(ctx, rows.One.Project)
		if err != nil {
			t.Fatalf("ListEnvironments: %v", err)
		}
		var got []string
		for _, e := range envs {
			got = append(got, e.Name)
		}
		if !slices.Equal(got, []string{"preview", "production", "staging"}) {
			t.Errorf("environments = %v, want preview, production and staging", got)
		}
		env, err := org.EnvironmentByName(ctx, rows.One.Project, "production")
		if err != nil || env.ID != rows.One.Environment {
			t.Errorf("EnvironmentByName = %+v, %v", env, err)
		}
	})
}

// TestApplicationsAndHosts covers the whole of what an application is: it
// belongs to one environment, it names hosts, and a host's applications are
// found through that array.
func TestApplicationsAndHosts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org, rows := earlierStore(t)
	web, err := org.HostByName(ctx, "web-1")
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	relay, err := org.HostByName(ctx, "relay-1")
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}

	t.Run("every column round trips", func(t *testing.T) {
		got, err := org.ApplicationByID(ctx, rows.One.Application)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if got.ProjectID != rows.One.Project || got.EnvironmentID != rows.One.Environment ||
			got.Name != "storefront" || got.Kind != "compose" || !slices.Equal(got.Hosts, []string{web.ID}) ||
			got.SourceID != rows.GitSource || got.PreviewOf != "" || got.Source["ref"] != "main" ||
			got.Source["url"] != "https://example.test/acme/shop.git" ||
			got.Settings.Services["web"].Memory != 268435456 {
			t.Errorf("application = %+v", got)
		}
		got, err = org.ApplicationByName(ctx, rows.Two.Environment, "api")
		if err != nil {
			t.Fatalf("ApplicationByName: %v", err)
		}
		if got.ID != rows.Two.Application || got.BaseDir != "services/api" ||
			!slices.Equal(got.WatchPaths, []string{"services/api"}) || got.RegistryID != rows.Registry ||
			got.BuildHostID != relay.ID {
			t.Errorf("application = %+v", got)
		}
	})

	t.Run("a preview names its base", func(t *testing.T) {
		got, err := org.ApplicationByID(ctx, rows.Preview.Application)
		if err != nil || got.PreviewOf != rows.One.Application {
			t.Errorf("preview_of = %q, %v, want %q", got.PreviewOf, err, rows.One.Application)
		}
	})

	for _, tc := range []struct {
		name, host string
		want       []string
	}{
		{"on the host they name", web.ID, []string{rows.One.Application, rows.Two.Application}},
		{"on another", relay.ID, []string{rows.Preview.Application, rows.RemovingPreview.Application}},
		{"on none", "nope", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apps, err := org.ApplicationsOnHost(ctx, tc.host)
			if err != nil {
				t.Fatalf("ApplicationsOnHost: %v", err)
			}
			if got := applicationIDs(apps); !slices.Equal(got, slices.Sorted(slices.Values(tc.want))) {
				t.Errorf("applications = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("filtered by environment", func(t *testing.T) {
		apps, err := org.ListApplications(ctx, store.ApplicationFilter{EnvironmentID: rows.One.Environment})
		if err != nil || !slices.Equal(applicationIDs(apps), []string{rows.One.Application}) {
			t.Errorf("ListApplications = %+v, %v, want the one in production", apps, err)
		}
	})
}

// applicationIDs is the sorted ids of a listing.
func applicationIDs(apps []model.Application) []string {
	var ids []string
	for _, a := range apps {
		ids = append(ids, a.ID)
	}
	slices.Sort(ids)
	return ids
}

func TestTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	project := storetest.Project(t, st, orgID, "shop")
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
	st, _, _, rows := earlierStore(t)
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := st.Org(other.ID)

	tests := []struct {
		name string
		call func() error
	}{
		{"project by id", func() error { _, err := b.ProjectByID(ctx, rows.One.Project); return err }},
		{"project by name", func() error { _, err := b.ProjectByName(ctx, "shop"); return err }},
		{"environment", func() error { _, err := b.EnvironmentByID(ctx, rows.One.Environment); return err }},
		{"application", func() error { _, err := b.ApplicationByID(ctx, rows.One.Application); return err }},
		{"delete project", func() error { return b.DeleteProject(ctx, rows.One.Project) }},
		{"delete application", func() error { return b.DeleteApplication(ctx, rows.One.Application) }},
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
		theirs := storetest.Project(t, st, other.ID, "shop")
		if got, err := b.ProjectByName(ctx, "shop"); err != nil || got.ID != theirs.ID {
			t.Errorf("ProjectByName in the other organization = %+v, %v, want its own", got, err)
		}
	})
}
