package store_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// TestRemovalTakesTheRowsUnderIt removes what an earlier release deployed, and says of every table whether it changed.
func TestRemovalTakesTheRowsUnderIt(t *testing.T) {
	t.Parallel()
	application := []string{"applications", "tags", "variables", "deployments", "domains"}
	base := append([]string{"previews", "preview_settings", "application_tasks"}, application...)
	database := []string{"databases", "backups"}
	metrics := []string{"backup_schedules", "engine_targets", "postgresql_samples", "postgresql_samples_5m",
		"postgresql_samples_1h"}
	for _, tc := range []struct {
		name    string
		remove  func(context.Context, *store.OrgStore, storetest.Earlier) error
		left    func(storetest.Earlier) []string // the applications that stay
		changed []string
	}{
		{"an application with previews", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteApplication(ctx, e.One.Application)
		}, func(e storetest.Earlier) []string { return []string{e.Two.Application} }, base},
		{"the environment it is in", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteEnvironment(ctx, e.One.Environment)
		}, func(e storetest.Earlier) []string { return []string{e.Two.Application} },
			slices.Concat(base, database, metrics, []string{"environments", "cloud_servers"})},
		{"the application that holds a live preview", func(
			ctx context.Context, o *store.OrgStore, e storetest.Earlier,
		) error {
			return o.DeleteApplication(ctx, e.Preview.Application)
		}, func(e storetest.Earlier) []string {
			return []string{e.One.Application, e.Two.Application, e.RemovingPreview.Application}
		}, slices.Concat(application, []string{"previews"})},
		{"the application that holds a preview on its way out", func(
			ctx context.Context, o *store.OrgStore, e storetest.Earlier,
		) error {
			return o.DeleteApplication(ctx, e.RemovingPreview.Application)
		}, func(e storetest.Earlier) []string {
			return []string{e.One.Application, e.Two.Application, e.Preview.Application}
		}, []string{"applications", "previews"}},
		{"the environment the previews are in", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteEnvironment(ctx, e.PreviewEnvironment)
		}, func(e storetest.Earlier) []string { return []string{e.One.Application, e.Two.Application} },
			slices.Concat(application, []string{"previews", "environments"})},
		{"the project with previews", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteProject(ctx, e.One.Project)
		}, func(e storetest.Earlier) []string { return []string{e.Two.Application} },
			slices.Concat(base, database, metrics, []string{"projects", "environments", "cloud_servers"})},
		{"an application without", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteApplication(ctx, e.Two.Application)
		}, func(e storetest.Earlier) []string {
			return []string{e.One.Application, e.Preview.Application, e.RemovingPreview.Application}
		}, application},
		{"a project without", func(ctx context.Context, o *store.OrgStore, e storetest.Earlier) error {
			return o.DeleteProject(ctx, e.Two.Project)
		}, func(e storetest.Earlier) []string {
			return []string{e.One.Application, e.Preview.Application, e.RemovingPreview.Application}
		}, slices.Concat(application, database, []string{"projects", "environments"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			st, orgID, org, rows := earlierStore(t)
			other, err := st.AddOrganization(ctx, "other")
			if err != nil {
				t.Fatal(err)
			}
			before := storetest.Rows(t, st)
			if err := tc.remove(ctx, st.Org(other.ID), rows); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("another organization removing it = %v, want ErrNotFound", err)
			}
			for table, digest := range storetest.Rows(t, st) {
				if before[table] != digest {
					t.Errorf("another organization changed %s", table)
				}
			}
			if err := tc.remove(ctx, org, rows); err != nil {
				t.Fatalf("remove: %v", err)
			}
			for table, digest := range storetest.Rows(t, st) {
				if changed := before[table] != digest; changed != slices.Contains(tc.changed, table) {
					t.Errorf("%s changed = %v, want %v", table, changed, !changed)
				}
			}
			apps, err := org.ListApplications(ctx, store.ApplicationFilter{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range apps {
				got = append(got, a.ID)
			}
			want := tc.left(rows)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("applications left = %v, want %v", got, want)
			}
			for _, q := range []string{
				`SELECT count(*) FROM tags WHERE org_id = $1 AND (
					kind = 'application' AND target_id NOT IN (SELECT id FROM applications)
					OR kind = 'environment' AND target_id NOT IN (SELECT id FROM environments)
					OR kind = 'project' AND target_id NOT IN (SELECT id FROM projects))`,
				`SELECT count(*) FROM variables WHERE org_id = $1 AND (
					scope = 'application' AND scope_id NOT IN (SELECT id FROM applications)
					OR scope = 'environment' AND scope_id NOT IN (SELECT id FROM environments)
					OR scope = 'project' AND scope_id NOT IN (SELECT id FROM projects))`,
				`SELECT count(*) FROM previews WHERE org_id = $1 AND base_application_id NOT IN (SELECT id FROM applications)`,
			} {
				if n := count(t, st, q, orgID); n != 0 {
					t.Errorf("%d rows are left that name what was removed: %s", n, q)
				}
			}
		})
	}
}
