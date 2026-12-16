package store_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fullSettings is one service's worth of every knob RuntimeSettings models,
// which is what the round-trip tests below push through the settings column
// and read back.
func fullSettings() model.RuntimeSettings {
	return model.RuntimeSettings{
		Services: map[string]model.ServiceSettings{
			"web": {
				Healthcheck: &model.Healthcheck{
					Test: []string{"/bin/check", "--quiet"}, IntervalSeconds: 30, TimeoutSeconds: 5, Retries: 3,
				},
				Restart: model.RestartOnFailure,
				CPUs:    1.5,
				Memory:  536870912,
				Ports:   []string{"8080:80", "8443:443/tcp"},
				Volumes: []string{"data:/var/lib/data", "/srv/shop:/srv/shop:ro"},
				Labels:  map[string]string{"team": "payments"},
				Extra:   map[string]any{"stop_grace_period": "30s"},
			},
		},
	}
}

// TestApplicationSettingsRoundTrip is the promise AddApplication makes for
// settings: what is set is what ApplicationByID and ListApplications read
// back, identically.
func TestApplicationSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")
	settings := fullSettings()

	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
		Settings: settings,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if !reflect.DeepEqual(app.Settings, settings) {
		t.Errorf("AddApplication settings = %+v, want %+v", app.Settings, settings)
	}

	t.Run("ApplicationByID", func(t *testing.T) {
		got, err := org.ApplicationByID(ctx, app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if !reflect.DeepEqual(got.Settings, settings) {
			t.Errorf("settings = %+v, want %+v", got.Settings, settings)
		}
	})

	t.Run("ListApplications", func(t *testing.T) {
		apps, err := org.ListApplications(ctx, store.ApplicationFilter{})
		if err != nil {
			t.Fatalf("ListApplications: %v", err)
		}
		if len(apps) != 1 || !reflect.DeepEqual(apps[0].Settings, settings) {
			t.Errorf("settings = %+v, want %+v", apps[0].Settings, settings)
		}
	})
}

// TestApplicationSettingsDefaultEmpty is the column's own default: an
// application created with no settings reads back with none, and
// Settings.Empty says so.
func TestApplicationSettingsDefaultEmpty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")

	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if !app.Settings.Empty() {
		t.Errorf("AddApplication settings = %+v, want empty", app.Settings)
	}

	got, err := org.ApplicationByID(ctx, app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if !got.Settings.Empty() {
		t.Errorf("settings = %+v, want empty", got.Settings)
	}
}

// TestSetApplicationSettings is the wholesale replacement SetApplicationSettings
// promises: a second call replaces what a first one wrote, and an empty
// RuntimeSettings clears it back out.
func TestSetApplicationSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	settings := fullSettings()
	updated, err := org.SetApplicationSettings(ctx, app.ID, settings)
	if err != nil {
		t.Fatalf("SetApplicationSettings: %v", err)
	}
	if !reflect.DeepEqual(updated.Settings, settings) {
		t.Errorf("settings = %+v, want %+v", updated.Settings, settings)
	}
	got, err := org.ApplicationByID(ctx, app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if !reflect.DeepEqual(got.Settings, settings) {
		t.Errorf("settings = %+v, want %+v", got.Settings, settings)
	}

	t.Run("a second call replaces them wholesale", func(t *testing.T) {
		replacement := model.RuntimeSettings{
			Services: map[string]model.ServiceSettings{"web": {Restart: model.RestartAlways}},
		}
		if _, err := org.SetApplicationSettings(ctx, app.ID, replacement); err != nil {
			t.Fatalf("SetApplicationSettings: %v", err)
		}
		got, err := org.ApplicationByID(ctx, app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if !reflect.DeepEqual(got.Settings, replacement) {
			t.Errorf("settings = %+v, want %+v", got.Settings, replacement)
		}
	})

	t.Run("an empty settings clears them", func(t *testing.T) {
		if _, err := org.SetApplicationSettings(ctx, app.ID, model.RuntimeSettings{}); err != nil {
			t.Fatalf("SetApplicationSettings: %v", err)
		}
		got, err := org.ApplicationByID(ctx, app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if !got.Settings.Empty() {
			t.Errorf("settings = %+v, want empty", got.Settings)
		}
	})
}

// TestSetApplicationSettingsInvalid is the refusal: a setting that does not
// validate is an error and never reaches the row.
func TestSetApplicationSettingsInvalid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	original := fullSettings()
	if _, err := org.SetApplicationSettings(ctx, app.ID, original); err != nil {
		t.Fatalf("SetApplicationSettings: %v", err)
	}

	invalid := model.RuntimeSettings{
		Services: map[string]model.ServiceSettings{"web": {Ports: []string{"nope"}}},
	}
	if _, err := org.SetApplicationSettings(ctx, app.ID, invalid); !errors.Is(err, model.ErrInvalidSettings) {
		t.Errorf("SetApplicationSettings(invalid) = %v, want ErrInvalidSettings", err)
	}

	got, err := org.ApplicationByID(ctx, app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if !reflect.DeepEqual(got.Settings, original) {
		t.Errorf("settings changed after a refused write: %+v, want %+v", got.Settings, original)
	}
}

// TestSetApplicationSettingsAcrossOrganizations is the boundary: an id
// another organization holds is not found, the same answer a foreign
// application gets everywhere else.
func TestSetApplicationSettingsAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, a := storetest.OrgFixture(t)
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := st.Org(other.ID)

	project, env := projectWithProduction(t, a, "shop")
	app, err := a.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	if _, err := b.SetApplicationSettings(ctx, app.ID, fullSettings()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetApplicationSettings across organizations = %v, want ErrNotFound", err)
	}
}

// TestUpdateApplicationKeepsSettings is a deliberate contract, spelled out in
// UpdateApplication's own doc comment: it replaces name, kind, source and
// hosts wholesale but never touches settings, so a caller that does not send
// them -- or one written before settings existed -- cannot erase them.
func TestUpdateApplicationKeepsSettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	settings := fullSettings()
	if _, err := org.SetApplicationSettings(ctx, app.ID, settings); err != nil {
		t.Fatalf("SetApplicationSettings: %v", err)
	}

	app.Name = "storefront-renamed"
	if _, err := org.UpdateApplication(ctx, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}

	got, err := org.ApplicationByID(ctx, app.ID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if got.Name != "storefront-renamed" {
		t.Errorf("Name = %q, want storefront-renamed", got.Name)
	}
	if !reflect.DeepEqual(got.Settings, settings) {
		t.Errorf("UpdateApplication erased settings: %+v, want %+v", got.Settings, settings)
	}
}

// applicationFixture is a project, its production environment and one
// application in it, which is what every task test below needs before it can
// add a task.
func applicationFixture(t *testing.T, org *store.OrgStore, name string) model.Application {
	t.Helper()
	ctx := context.Background()
	project, env := projectWithProduction(t, org, name)
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: name, Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return app
}

// TestAddApplicationTask is the whole shape one call stores: a name, a
// service, an argv, a schedule and whether it runs, under an id AddApplication
// assigns.
func TestAddApplicationTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")

	task, err := org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: app.ID, Name: "backup", Service: "web",
		Argv: []string{"/bin/backup", "--full"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	if len(task.ID) != 8 {
		t.Errorf("ID = %q, want 8 hex characters", task.ID)
	}
	if task.OrgID != org.OrgID() {
		t.Errorf("OrgID = %q, want %q", task.OrgID, org.OrgID())
	}
	if task.ApplicationID != app.ID || task.Name != "backup" || task.Service != "web" ||
		task.Schedule != "every 15m" || !task.Enabled {
		t.Errorf("task = %+v", task)
	}
	if len(task.Argv) != 2 || task.Argv[0] != "/bin/backup" || task.Argv[1] != "--full" {
		t.Errorf("Argv = %v", task.Argv)
	}
	if task.CreatedAt.IsZero() {
		t.Error("CreatedAt was not set")
	}
	if !task.LastRunAt.IsZero() {
		t.Errorf("LastRunAt = %v, want the zero time for a task that has never run", task.LastRunAt)
	}
	if task.LastStatus != "" {
		t.Errorf("LastStatus = %q, want empty", task.LastStatus)
	}

	t.Run("a second task with the same name on the same application is refused", func(t *testing.T) {
		if _, err := org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/other"}, Schedule: "every 1h", Enabled: true,
		}); err == nil {
			t.Error("a duplicate task name on the same application was accepted")
		}
	})

	t.Run("the same name on another application is free", func(t *testing.T) {
		other := applicationFixture(t, org, "warehouse")
		if _, err := org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: other.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
		}); err != nil {
			t.Errorf("AddApplicationTask on another application: %v", err)
		}
	})
}

// TestAddApplicationTaskInvalid is the refusal ApplicationTask.Validate makes
// before a row is ever written.
func TestAddApplicationTaskInvalid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")

	tests := []struct {
		name string
		task model.ApplicationTask
	}{
		{"a schedule nothing can parse", model.ApplicationTask{
			ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "sometimes", Enabled: true,
		}},
		{"an empty argv", model.ApplicationTask{
			ApplicationID: app.ID, Name: "backup", Argv: nil, Schedule: "every 15m", Enabled: true,
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := org.AddApplicationTask(ctx, tc.task); !errors.Is(err, model.ErrInvalidTask) {
				t.Errorf("AddApplicationTask(%s) = %v, want ErrInvalidTask", tc.name, err)
			}
		})
	}
}

// TestListApplicationTasks covers both ends of the listing: sorted by name,
// and an empty, non-nil slice for an application with none.
func TestListApplicationTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")

	t.Run("none yet", func(t *testing.T) {
		tasks, err := org.ListApplicationTasks(ctx, app.ID)
		if err != nil {
			t.Fatalf("ListApplicationTasks: %v", err)
		}
		if tasks == nil || len(tasks) != 0 {
			t.Errorf("tasks = %#v, want an empty, non-nil slice", tasks)
		}
	})

	for _, name := range []string{"zzz-last", "aaa-first", "mmm-middle"} {
		if _, err := org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID, Name: name, Argv: []string{"/bin/true"}, Schedule: "every 15m", Enabled: true,
		}); err != nil {
			t.Fatalf("AddApplicationTask(%s): %v", name, err)
		}
	}

	tasks, err := org.ListApplicationTasks(ctx, app.ID)
	if err != nil {
		t.Fatalf("ListApplicationTasks: %v", err)
	}
	if len(tasks) != 3 || tasks[0].Name != "aaa-first" || tasks[1].Name != "mmm-middle" || tasks[2].Name != "zzz-last" {
		got := make([]string, len(tasks))
		for i, tk := range tasks {
			got[i] = tk.Name
		}
		t.Errorf("names = %v, want [aaa-first mmm-middle zzz-last]", got)
	}
}

// TestApplicationTaskByIDAndDelete covers the single-row lookup, its
// ErrNotFound for a missing id, DeleteApplicationTask, and the cascade that
// takes a task with its application.
func TestApplicationTaskByIDAndDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")
	task, err := org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := org.ApplicationTaskByID(ctx, task.ID)
		if err != nil || got.Name != "backup" {
			t.Fatalf("ApplicationTaskByID = %+v, %v", got, err)
		}
	})

	t.Run("missing", func(t *testing.T) {
		if _, err := org.ApplicationTaskByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationTaskByID(nope) = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		if err := org.DeleteApplicationTask(ctx, task.ID); err != nil {
			t.Fatalf("DeleteApplicationTask: %v", err)
		}
		if _, err := org.ApplicationTaskByID(ctx, task.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationTaskByID after delete = %v, want ErrNotFound", err)
		}
	})

	t.Run("deleting the application deletes its tasks", func(t *testing.T) {
		task2, err := org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID, Name: "backup-2", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
		})
		if err != nil {
			t.Fatalf("AddApplicationTask: %v", err)
		}
		if err := org.DeleteApplication(ctx, app.ID); err != nil {
			t.Fatalf("DeleteApplication: %v", err)
		}
		if _, err := org.ApplicationTaskByID(ctx, task2.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationTaskByID after the application was deleted = %v, want ErrNotFound", err)
		}
	})
}

// TestClaimApplicationTask is the compare-and-swap ClaimApplicationTask's own
// doc comment describes: a claim with the last_run_at just read succeeds and
// moves it forward, the same claim repeated with the stale value it replaced
// finds nothing, and a disabled task cannot be claimed at all.
func TestClaimApplicationTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")
	task, err := org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	if !task.LastRunAt.IsZero() {
		t.Fatalf("a new task already has a last run: %v", task.LastRunAt)
	}

	firstRun := time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)
	claimed, err := org.ClaimApplicationTask(ctx, task.ID, task.LastRunAt, firstRun)
	if err != nil {
		t.Fatalf("ClaimApplicationTask: %v", err)
	}
	if !claimed.LastRunAt.Equal(firstRun) {
		t.Errorf("LastRunAt = %v, want %v", claimed.LastRunAt, firstRun)
	}

	t.Run("claiming again with the value just read moves it forward", func(t *testing.T) {
		secondRun := firstRun.Add(time.Minute)
		claimed2, err := org.ClaimApplicationTask(ctx, task.ID, claimed.LastRunAt, secondRun)
		if err != nil {
			t.Fatalf("ClaimApplicationTask: %v", err)
		}
		if !claimed2.LastRunAt.Equal(secondRun) {
			t.Errorf("LastRunAt = %v, want %v", claimed2.LastRunAt, secondRun)
		}

		t.Run("claiming with the now-stale value is refused", func(t *testing.T) {
			if _, err := org.ClaimApplicationTask(ctx, task.ID, firstRun, secondRun.Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("ClaimApplicationTask with a stale last run = %v, want ErrNotFound", err)
			}
		})
	})

	t.Run("a disabled task cannot be claimed", func(t *testing.T) {
		disabled, err := org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID, Name: "off", Argv: []string{"/bin/true"}, Schedule: "every 15m", Enabled: false,
		})
		if err != nil {
			t.Fatalf("AddApplicationTask: %v", err)
		}
		if _, err := org.ClaimApplicationTask(ctx, disabled.ID, disabled.LastRunAt, firstRun); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ClaimApplicationTask(disabled) = %v, want ErrNotFound", err)
		}
	})
}

// TestFinishApplicationTask is what a run leaves behind: the status
// ApplicationTaskByID reads back.
func TestFinishApplicationTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	app := applicationFixture(t, org, "shop")
	task, err := org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	if err := org.FinishApplicationTask(ctx, task.ID, model.TaskSucceeded, ""); err != nil {
		t.Fatalf("FinishApplicationTask: %v", err)
	}
	got, err := org.ApplicationTaskByID(ctx, task.ID)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if got.LastStatus != model.TaskSucceeded {
		t.Errorf("LastStatus = %q, want %q", got.LastStatus, model.TaskSucceeded)
	}

	t.Run("a later run overwrites it", func(t *testing.T) {
		if err := org.FinishApplicationTask(ctx, task.ID, model.TaskFailed, ""); err != nil {
			t.Fatalf("FinishApplicationTask: %v", err)
		}
		got, err := org.ApplicationTaskByID(ctx, task.ID)
		if err != nil {
			t.Fatalf("ApplicationTaskByID: %v", err)
		}
		if got.LastStatus != model.TaskFailed {
			t.Errorf("LastStatus = %q, want %q", got.LastStatus, model.TaskFailed)
		}
	})
}

// TestListAllApplicationTasks is the fleet-wide read: every task of one
// organization, whichever application it belongs to, and none of another
// organization's.
func TestListAllApplicationTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, orgA := storetest.OrgFixture(t)
	appA1 := applicationFixture(t, orgA, "shop")
	projectA2, envA2 := projectWithProduction(t, orgA, "warehouse")
	appA2, err := orgA.AddApplication(ctx, model.Application{
		ProjectID: projectA2.ID, EnvironmentID: envA2.ID, Name: "warehouse", Kind: model.KindImage,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if _, err := orgA.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appA1.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	}); err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	if _, err := orgA.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appA2.ID, Name: "sync", Argv: []string{"/bin/sync"}, Schedule: "every 1h", Enabled: true,
	}); err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := st.Org(other.ID)
	appB := applicationFixture(t, orgB, "shop-b")
	if _, err := orgB.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appB.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	}); err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	got, err := orgA.ListAllApplicationTasks(ctx)
	if err != nil {
		t.Fatalf("ListAllApplicationTasks: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListAllApplicationTasks = %+v, want 2 tasks of this organization's own applications", got)
	}
	for _, tk := range got {
		if tk.OrgID != orgA.OrgID() {
			t.Errorf("task %s belongs to organization %q", tk.ID, tk.OrgID)
		}
	}
}

// TestEnabledApplicationTasksAcrossOrganizations is the sweep's own read:
// every enabled task of every organization, and none of the disabled ones.
func TestEnabledApplicationTasksAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, orgA := storetest.OrgFixture(t)
	appA := applicationFixture(t, orgA, "shop")
	enabledA, err := orgA.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appA.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}
	disabledA, err := orgA.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appA.ID, Name: "off", Argv: []string{"/bin/true"}, Schedule: "every 15m", Enabled: false,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := st.Org(other.ID)
	appB := applicationFixture(t, orgB, "shop-b")
	enabledB, err := orgB.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: appB.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	got, err := st.Across().EnabledApplicationTasksAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("EnabledApplicationTasksAcrossOrganizations: %v", err)
	}
	seen := map[string]bool{}
	for _, tk := range got {
		seen[tk.ID] = true
		if !tk.Enabled {
			t.Errorf("task %s is disabled, want only enabled tasks", tk.ID)
		}
	}
	if !seen[enabledA.ID] {
		t.Error("the first organization's enabled task was not returned")
	}
	if !seen[enabledB.ID] {
		t.Error("the other organization's enabled task was not returned")
	}
	if seen[disabledA.ID] {
		t.Error("a disabled task was returned")
	}
}

// TestApplicationTasksDoNotCrossOrganizations is the boundary, at the layer
// that has to hold it: one organization's handle finds nothing of another's
// task.
func TestApplicationTasksDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, a := storetest.OrgFixture(t)
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := st.Org(other.ID)

	app := applicationFixture(t, a, "shop")
	task, err := a.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: app.ID, Name: "backup", Argv: []string{"/bin/backup"}, Schedule: "every 15m", Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddApplicationTask: %v", err)
	}

	t.Run("by id", func(t *testing.T) {
		if _, err := b.ApplicationTaskByID(ctx, task.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplicationTaskByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("delete", func(t *testing.T) {
		if err := b.DeleteApplicationTask(ctx, task.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteApplicationTask = %v, want ErrNotFound", err)
		}
	})
}
