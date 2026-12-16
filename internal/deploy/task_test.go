package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// taskSpec is a run of one stored task against an application already
// deployed on this host.
func taskSpec(appID string, argv []string) model.TaskSpec {
	return model.TaskSpec{
		TaskID:          "11223344",
		Name:            "migrate",
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: "https://example.com/acme/web.git", Ref: "main", Path: "compose.yml"},
		Service:         "api",
		Argv:            argv,
	}
}

// seedCheckout puts an application's compose file where a deploy would have
// left it, so a task has a project to reach into.
func seedCheckout(t *testing.T, root, appID string, withSettings bool) string {
	t.Helper()
	dir := filepath.Join(root, appID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seed checkout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("seed compose file: %v", err)
	}
	if withSettings {
		body := []byte("services:\n  api:\n    restart: \"always\"\n")
		if err := os.WriteFile(filepath.Join(dir, SettingsFile), body, 0o644); err != nil {
			t.Fatalf("seed settings file: %v", err)
		}
	}
	return dir
}

func TestRunTaskExecsInTheApplicationsService(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "a1b2c3d4"
	dir := seedCheckout(t, root, appID, false)
	composePath := filepath.Join(dir, "compose.yml")

	fake := newFakeRunner()
	fake.respond("exec -T api", "12 rows\n", nil)

	out, err := New(fake, root).RunTask(context.Background(), taskSpec(appID, []string{"rails", "db:migrate"}))
	if err != nil {
		t.Fatalf("RunTask() error = %v", err)
	}
	if out != "12 rows\n" {
		t.Errorf("output = %q, want the command's own", out)
	}
	want := composeArgs("acme-prod-web-a1b2c3d4", []string{composePath}, "exec", "-T", "api", "rails", "db:migrate")
	assertCalls(t, fake.calls, []wantCall{{"docker", want}})
}

func TestRunTaskPassesTheSettingsOverrideWhenThereIsOne(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "b2c3d4e5"
	dir := seedCheckout(t, root, appID, true)
	files := []string{filepath.Join(dir, "compose.yml"), filepath.Join(dir, SettingsFile)}

	fake := newFakeRunner()
	if _, err := New(fake, root).RunTask(context.Background(), taskSpec(appID, []string{"whoami"})); err != nil {
		t.Fatalf("RunTask() error = %v", err)
	}
	want := composeArgs("acme-prod-web-b2c3d4e5", files, "exec", "-T", "api", "whoami")
	assertCalls(t, fake.calls, []wantCall{{"docker", want}})
}

func TestRunTaskUsesTheApplicationNameForAnImageApplication(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "c3d4e5f6"
	dir := seedCheckout(t, root, appID, false)

	spec := taskSpec(appID, []string{"whoami"})
	spec.Kind = model.KindImage
	spec.Service = "" // an image application has exactly one, named after it

	fake := newFakeRunner()
	if _, err := New(fake, root).RunTask(context.Background(), spec); err != nil {
		t.Fatalf("RunTask() error = %v", err)
	}
	want := composeArgs("acme-prod-web-c3d4e5f6", []string{filepath.Join(dir, "compose.yml")},
		"exec", "-T", "web", "whoami")
	assertCalls(t, fake.calls, []wantCall{{"docker", want}})
}

func TestRunTaskRefusesBeforeRunningAnything(t *testing.T) {
	t.Parallel()
	const appID = "d4e5f6a7"
	tests := []struct {
		name    string
		mutate  func(*model.TaskSpec)
		deploy  bool // seed a checkout first
		wantErr string
	}{
		{
			name:    "an argv that is empty",
			mutate:  func(s *model.TaskSpec) { s.Argv = nil },
			deploy:  true,
			wantErr: "no command",
		},
		{
			name:    "a program that would be read as a flag",
			mutate:  func(s *model.TaskSpec) { s.Argv = []string{"--version"} },
			deploy:  true,
			wantErr: "flag",
		},
		{
			name:    "an argument carrying a newline",
			mutate:  func(s *model.TaskSpec) { s.Argv = []string{"echo", "one\ntwo"} },
			deploy:  true,
			wantErr: "newline",
		},
		{
			name:    "a service name that is not one",
			mutate:  func(s *model.TaskSpec) { s.Service = "-api" },
			deploy:  true,
			wantErr: "service",
		},
		{
			name:    "an application id that is not one",
			mutate:  func(s *model.TaskSpec) { s.ApplicationID = "../../etc" },
			deploy:  false,
			wantErr: "application id",
		},
		{
			name:    "a compose path that climbs out of the checkout",
			mutate:  func(s *model.TaskSpec) { s.Source.Path = "../compose.yml" },
			deploy:  true,
			wantErr: "compose file",
		},
		{
			name:    "an application that was never deployed here",
			mutate:  func(s *model.TaskSpec) {},
			deploy:  false,
			wantErr: "not deployed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tt.deploy {
				seedCheckout(t, root, appID, false)
			}
			spec := taskSpec(appID, []string{"whoami"})
			tt.mutate(&spec)

			fake := newFakeRunner()
			_, err := New(fake, root).RunTask(context.Background(), spec)
			if err == nil {
				t.Fatal("RunTask() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to mention %q", err, tt.wantErr)
			}
			if len(fake.calls) != 0 {
				t.Errorf("a refused task still ran %d commands: %+v", len(fake.calls), fake.calls)
			}
		})
	}
}
