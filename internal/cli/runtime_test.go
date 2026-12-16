package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// runtimeApp reads back the one application on org by id, the way a deploy
// would read it before rendering an override: through the store, never
// through what a command printed.
func runtimeApp(t *testing.T, dsn, orgName, id string) model.Application {
	t.Helper()
	_, org := openOrgStore(t, dsn, orgName)
	app, err := org.ApplicationByID(context.Background(), id)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	return app
}

// TestAppSettingsSetStoresFields covers `app settings set` with every flag
// given once: every field lands in the stored service, read back through the
// store rather than through what the command printed.
func TestAppSettingsSetStoresFields(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "web",
		"--restart", "always", "--cpus", "0.5", "--memory", "512m",
		"--port", "8080:80", "--volume", "data:/var/lib/data", "--label", "owner=team",
		"--health-test", "curl", "--health-test", "-f", "--health-test", "http://localhost/",
		"--health-interval", "30", "--health-retries", "3",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app settings set: exit %d, stderr: %s", code, stderr)
	}

	got := runtimeApp(t, dsn, "default", app.ID)
	if names := got.Settings.ServiceNames(); len(names) != 1 || names[0] != "web" {
		t.Fatalf("services = %v, want exactly [web]", names)
	}
	svc := got.Settings.Services["web"]
	if svc.Restart != model.RestartAlways {
		t.Errorf("restart = %q, want %q", svc.Restart, model.RestartAlways)
	}
	if svc.CPUs != 0.5 {
		t.Errorf("cpus = %v, want 0.5", svc.CPUs)
	}
	if want := uint64(512 * 1024 * 1024); svc.Memory != want {
		t.Errorf("memory = %d, want %d", svc.Memory, want)
	}
	if want := []string{"8080:80"}; !reflect.DeepEqual(svc.Ports, want) {
		t.Errorf("ports = %v, want %v", svc.Ports, want)
	}
	if want := []string{"data:/var/lib/data"}; !reflect.DeepEqual(svc.Volumes, want) {
		t.Errorf("volumes = %v, want %v", svc.Volumes, want)
	}
	if want := map[string]string{"owner": "team"}; !reflect.DeepEqual(svc.Labels, want) {
		t.Errorf("labels = %v, want %v", svc.Labels, want)
	}
	if svc.Healthcheck == nil {
		t.Fatal("healthcheck is nil")
	}
	if want := []string{"curl", "-f", "http://localhost/"}; !reflect.DeepEqual(svc.Healthcheck.Test, want) {
		t.Errorf("healthcheck test = %v, want %v", svc.Healthcheck.Test, want)
	}
	if svc.Healthcheck.IntervalSeconds != 30 {
		t.Errorf("healthcheck interval = %d, want 30", svc.Healthcheck.IntervalSeconds)
	}
	if svc.Healthcheck.Retries != 3 {
		t.Errorf("healthcheck retries = %d, want 3", svc.Healthcheck.Retries)
	}
	if svc.Healthcheck.TimeoutSeconds != 0 {
		t.Errorf("healthcheck timeout = %d, want 0 (never given)", svc.Healthcheck.TimeoutSeconds)
	}
}

// TestAppSettingsShow covers `app settings show`: nothing set prints "no
// runtime settings", and once a service is set, its values are printed.
func TestAppSettingsShow(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	code, stdout, stderr := runCLI(t, "app", "settings", "show", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app settings show (none): exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "no runtime settings") {
		t.Errorf("app settings show with nothing set printed:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "web",
		"--restart", "always", "--cpus", "0.5", "--memory", "512m",
		"--port", "8080:80", "--health-test", "curl", "--health-test", "-f",
		"--health-test", "http://localhost/", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app settings set: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "app", "settings", "show", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app settings show: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"web", "always", "0.5", "536870912", "8080:80", "curl -f http://localhost/"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("app settings show did not mention %q:\n%s", want, stdout)
		}
	}
}

// TestAppSettingsSetMerge covers setting a second service: the first
// service's settings survive, because a service argument replaces only that
// service, not the whole object.
func TestAppSettingsSetMerge(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	if code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "web",
		"--restart", "always", "--database-url", dsn); code != exitOK {
		t.Fatalf("set web: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "worker",
		"--restart", "on-failure", "--database-url", dsn); code != exitOK {
		t.Fatalf("set worker: exit %d, stderr: %s", code, stderr)
	}

	got := runtimeApp(t, dsn, "default", app.ID)
	if names := got.Settings.ServiceNames(); !reflect.DeepEqual(names, []string{"web", "worker"}) {
		t.Fatalf("services = %v, want [web worker]", names)
	}
	if r := got.Settings.Services["web"].Restart; r != model.RestartAlways {
		t.Errorf("web restart = %q, want %q (a merge should not have touched it)", r, model.RestartAlways)
	}
	if r := got.Settings.Services["worker"].Restart; r != model.RestartOnFailure {
		t.Errorf("worker restart = %q, want %q", r, model.RestartOnFailure)
	}
}

// TestAppSettingsSetClear covers `--clear`: it removes only the named
// service, leaving any other service's settings alone.
func TestAppSettingsSetClear(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	for _, svc := range []string{"web", "worker"} {
		if code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
			"--project", "shop", "--env", "production", "--service", svc,
			"--restart", "always", "--database-url", dsn); code != exitOK {
			t.Fatalf("set %s: exit %d, stderr: %s", svc, code, stderr)
		}
	}

	code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "web", "--clear",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("clear web: exit %d, stderr: %s", code, stderr)
	}

	got := runtimeApp(t, dsn, "default", app.ID)
	if names := got.Settings.ServiceNames(); !reflect.DeepEqual(names, []string{"worker"}) {
		t.Fatalf("services = %v, want [worker]", names)
	}
}

// TestAppSettingsSetFile covers `--file`: it replaces the whole settings
// object, including a service a previous flag-driven call had set.
func TestAppSettingsSetFile(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	if code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--service", "web",
		"--restart", "always", "--database-url", dsn); code != exitOK {
		t.Fatalf("set web: exit %d, stderr: %s", code, stderr)
	}

	whole := model.RuntimeSettings{Services: map[string]model.ServiceSettings{
		"api": {Restart: model.RestartOnFailure, CPUs: 1},
	}}
	body, err := json.Marshal(whole)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("write settings file: %v", err)
	}

	code, _, stderr := runCLI(t, "app", "settings", "set", "storefront",
		"--project", "shop", "--env", "production", "--file", path, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("set --file: exit %d, stderr: %s", code, stderr)
	}

	got := runtimeApp(t, dsn, "default", app.ID)
	if !reflect.DeepEqual(got.Settings, whole) {
		t.Errorf("settings = %+v, want %+v", got.Settings, whole)
	}
}

// TestAppSettingsSetRefusals covers what `app settings set` refuses before
// ever reaching the store, plus the one refusal the store itself makes: none
// of them leave a mark on the application's settings.
func TestAppSettingsSetRefusals(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "invalid port",
			args:     []string{"--service", "web", "--port", "not-a-port"},
			wantCode: exitError,
			wantErr:  "port",
		},
		{
			name:     "invalid label",
			args:     []string{"--service", "web", "--label", "no-equals-sign"},
			wantCode: exitUsage,
			wantErr:  "--label",
		},
		{
			name:     "invalid memory",
			args:     []string{"--service", "web", "--memory", "12x"},
			wantCode: exitUsage,
			wantErr:  "--memory",
		},
		{
			name:     "neither service nor file",
			args:     []string{"--restart", "always"},
			wantCode: exitUsage,
			wantErr:  "--service is required unless --file",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
			_, org := openOrgStore(t, dsn, "default")
			app := oneApplication(t, org)

			args := append([]string{"app", "settings", "set", "storefront",
				"--project", "shop", "--env", "production"}, tc.args...)
			args = append(args, "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tc.wantCode, stderr)
			}
			if code == exitOK {
				t.Fatalf("expected a non-nil error")
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.wantErr)
			}

			got := runtimeApp(t, dsn, "default", app.ID)
			if !got.Settings.Empty() {
				t.Errorf("settings = %+v, want nothing written", got.Settings)
			}
		})
	}
}

// TestAppTaskAddStoresArgv covers `app task add`: the argv after -- lands on
// the stored task exactly, in order, and every other field is stored too.
func TestAppTaskAddStoresArgv(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	code, stdout, stderr := runCLI(t, "app", "task", "add", "backup",
		"--app", "storefront", "--project", "shop", "--env", "production",
		"--service", "web", "--schedule", "every 15m", "--database-url", dsn,
		"--", "pg_dump", "-U", "postgres")
	if code != exitOK {
		t.Fatalf("app task add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "task backup added to storefront (id ") {
		t.Errorf("app task add printed:\n%s", stdout)
	}
	id := parenID(t, stdout)

	task, err := org.ApplicationTaskByID(context.Background(), id)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if task.ApplicationID != app.ID {
		t.Errorf("application_id = %q, want %q", task.ApplicationID, app.ID)
	}
	if task.Name != "backup" {
		t.Errorf("name = %q, want %q", task.Name, "backup")
	}
	if task.Service != "web" {
		t.Errorf("service = %q, want %q", task.Service, "web")
	}
	if want := []string{"pg_dump", "-U", "postgres"}; !reflect.DeepEqual(task.Argv, want) {
		t.Errorf("argv = %v, want %v", task.Argv, want)
	}
	if task.Schedule != "every 15m" {
		t.Errorf("schedule = %q, want %q", task.Schedule, "every 15m")
	}
	if !task.Enabled {
		t.Error("enabled = false, want true")
	}
}

// TestAppTaskAddDisabled covers `--disabled`: the task is stored with
// Enabled false.
func TestAppTaskAddDisabled(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")

	code, stdout, stderr := runCLI(t, "app", "task", "add", "backup",
		"--app", "storefront", "--project", "shop", "--env", "production",
		"--schedule", "every 15m", "--disabled", "--database-url", dsn,
		"--", "pg_dump")
	if code != exitOK {
		t.Fatalf("app task add --disabled: exit %d, stderr: %s", code, stderr)
	}
	id := parenID(t, stdout)

	task, err := org.ApplicationTaskByID(context.Background(), id)
	if err != nil {
		t.Fatalf("ApplicationTaskByID: %v", err)
	}
	if task.Enabled {
		t.Error("enabled = true, want false")
	}
}

// TestAppTaskAddRefusals covers what `app task add` refuses: a missing
// --schedule, a schedule nothing can parse, and no argv after --. None of
// them store a task.
func TestAppTaskAddRefusals(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "missing schedule",
			args:     []string{"--", "pg_dump"},
			wantCode: exitUsage,
			wantErr:  "--schedule is required",
		},
		{
			name:     "unparseable schedule",
			args:     []string{"--schedule", "sometimes", "--", "pg_dump"},
			wantCode: exitError,
			wantErr:  "schedule",
		},
		{
			name:     "no argv after --",
			args:     []string{"--schedule", "every 15m", "--"},
			wantCode: exitUsage,
			wantErr:  "after --",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
			_, org := openOrgStore(t, dsn, "default")
			app := oneApplication(t, org)

			args := append([]string{"app", "task", "add", "backup",
				"--app", "storefront", "--project", "shop", "--env", "production",
				"--database-url", dsn}, tc.args...)
			code, _, stderr := runCLI(t, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tc.wantCode, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.wantErr)
			}

			tasks, err := org.ListApplicationTasks(context.Background(), app.ID)
			if err != nil {
				t.Fatalf("ListApplicationTasks: %v", err)
			}
			if len(tasks) != 0 {
				t.Errorf("tasks = %+v, want none stored", tasks)
			}
		})
	}
}

// TestAppTaskList covers `app task list`: no tasks prints a line saying so,
// and once one exists its id, name, schedule and command are all printed.
func TestAppTaskList(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	code, stdout, stderr := runCLI(t, "app", "task", "list", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app task list (none): exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "no tasks on storefront") {
		t.Errorf("app task list with nothing added printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "app", "task", "add", "backup",
		"--app", "storefront", "--project", "shop", "--env", "production",
		"--schedule", "every 15m", "--database-url", dsn, "--", "pg_dump", "-U", "postgres")
	if code != exitOK {
		t.Fatalf("app task add: exit %d, stderr: %s", code, stderr)
	}
	id := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "task", "list", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app task list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{id, "backup", "every 15m", "pg_dump -U postgres"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("app task list did not mention %q:\n%s", want, stdout)
		}
	}
}

// TestAppTaskRemove covers `app task remove`: it resolves a task by name or
// by id, and removing one that does not exist is an error.
func TestAppTaskRemove(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	if code, _, stderr := runCLI(t, "app", "task", "add", "backup",
		"--app", "storefront", "--project", "shop", "--env", "production",
		"--schedule", "every 15m", "--database-url", dsn, "--", "pg_dump"); code != exitOK {
		t.Fatalf("app task add backup: exit %d, stderr: %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "app", "task", "add", "cleanup",
		"--app", "storefront", "--project", "shop", "--env", "production",
		"--schedule", "every 15m", "--database-url", dsn, "--", "rm", "-rf", "/tmp/cache")
	if code != exitOK {
		t.Fatalf("app task add cleanup: exit %d, stderr: %s", code, stderr)
	}
	cleanupID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "task", "remove", "backup",
		"--app", "storefront", "--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app task remove by name: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "task backup removed from storefront") {
		t.Errorf("app task remove printed:\n%s", stdout)
	}

	tasks, err := org.ListApplicationTasks(context.Background(), app.ID)
	if err != nil {
		t.Fatalf("ListApplicationTasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Name != "cleanup" {
		t.Fatalf("tasks = %+v, want only cleanup", tasks)
	}

	code, _, stderr = runCLI(t, "app", "task", "remove", cleanupID,
		"--app", "storefront", "--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app task remove by id: exit %d, stderr: %s", code, stderr)
	}

	tasks, err = org.ListApplicationTasks(context.Background(), app.ID)
	if err != nil {
		t.Fatalf("ListApplicationTasks: %v", err)
	}
	if len(tasks) != 0 {
		t.Fatalf("tasks = %+v, want none left", tasks)
	}

	code, _, stderr = runCLI(t, "app", "task", "remove", "nope",
		"--app", "storefront", "--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a task that does not exist: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "no task") {
		t.Errorf("stderr does not say there is no such task:\n%s", stderr)
	}
}
