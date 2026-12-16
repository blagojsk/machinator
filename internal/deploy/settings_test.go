package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// settingsSpec is a compose deploy of one application, with whatever
// settings a case is about. Everything but the settings is what
// TestDeployClonesOnFirstDeploy already exercises.
func settingsSpec(appID string, settings model.RuntimeSettings) model.DeploySpec {
	return model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: "https://example.com/acme/web.git", Ref: "main", Path: "compose.yml"},
		Variables:       map[string]string{},
		Settings:        settings,
	}
}

// oneService is the settings of a single service, which every rendering case
// below is about.
func oneService(s model.ServiceSettings) model.RuntimeSettings {
	return model.RuntimeSettings{Services: map[string]model.ServiceSettings{"web": s}}
}

// renderSettings deploys with the settings and returns the override file the
// deploy wrote, so a case asserts on the bytes a host would actually get.
func renderSettings(t *testing.T, settings model.RuntimeSettings) string {
	t.Helper()
	root := t.TempDir()
	const appID = "a1b2c3d4"
	spec := settingsSpec(appID, settings)
	dir := filepath.Join(root, appID)

	fake := newFakeRunner()
	fake.respond("ps --format json", "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), "deadbeef\n", nil)

	if _, err := New(fake, root).Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, SettingsFile))
	if err != nil {
		t.Fatalf("read %s: %v", SettingsFile, err)
	}
	return string(body)
}

func TestSettingsOverridePerField(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		settings model.RuntimeSettings
		want     []string
		absent   []string
	}{
		{
			name:     "restart",
			settings: oneService(model.ServiceSettings{Restart: model.RestartUnlessStop}),
			want:     []string{"services:", "  web:", `    restart: "unless-stopped"`},
		},
		{
			name:     "cpus",
			settings: oneService(model.ServiceSettings{CPUs: 0.5}),
			want:     []string{"    cpus: 0.5"},
		},
		{
			name:     "memory",
			settings: oneService(model.ServiceSettings{Memory: 536870912}),
			want:     []string{"    mem_limit: 536870912"},
		},
		{
			name:     "ports",
			settings: oneService(model.ServiceSettings{Ports: []string{"8080:80", "8443:443/tcp"}}),
			want:     []string{"    ports:\n", `      - "8080:80"`, `      - "8443:443/tcp"`},
		},
		{
			name:     "bind mount declares no volume",
			settings: oneService(model.ServiceSettings{Volumes: []string{"/srv/data:/var/lib/data:ro"}}),
			want:     []string{`      - "/srv/data:/var/lib/data:ro"`},
			// A path is not a named volume and must not be declared as one.
			absent: []string{"\nvolumes:\n"},
		},
		{
			name:     "named volume is declared at the top level",
			settings: oneService(model.ServiceSettings{Volumes: []string{"data:/var/lib/data"}}),
			want:     []string{`      - "data:/var/lib/data"`, "volumes:\n  data: {}\n"},
		},
		{
			name:     "labels",
			settings: oneService(model.ServiceSettings{Labels: map[string]string{"b.owner": "team", "a.tier": "web"}}),
			// Sorted, so the same settings are the same bytes every time.
			want: []string{"    labels:\n      \"a.tier\": \"web\"\n      \"b.owner\": \"team\"\n"},
		},
		{
			name: "healthcheck is argv under CMD",
			settings: oneService(model.ServiceSettings{Healthcheck: &model.Healthcheck{
				Test:            []string{"curl", "-f", "http://localhost/"},
				IntervalSeconds: 30,
				TimeoutSeconds:  5,
				Retries:         3,
			}}),
			want: []string{
				`      test: ["CMD", "curl", "-f", "http://localhost/"]`,
				`      interval: "30s"`,
				`      timeout: "5s"`,
				"      retries: 3",
			},
		},
		{
			name: "extra is written last, as JSON",
			settings: oneService(model.ServiceSettings{
				Restart: model.RestartAlways,
				Extra:   map[string]any{"user": "1000:1000", "security_opt": []any{"no-new-privileges:true"}},
			}),
			want: []string{
				`    restart: "always"`,
				`    security_opt: ["no-new-privileges:true"]`,
				`    user: "1000:1000"`,
			},
		},
		{
			name: "two services are rendered in sorted order",
			settings: model.RuntimeSettings{Services: map[string]model.ServiceSettings{
				"worker": {Restart: model.RestartAlways},
				"api":    {Restart: model.RestartNo},
			}},
			want: []string{"  api:\n    restart: \"no\"\n  worker:\n    restart: \"always\"\n"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := renderSettings(t, tt.settings)
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("override is missing %q\n%s", want, got)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(got, absent) {
					t.Errorf("override should not contain %q\n%s", absent, got)
				}
			}
		})
	}
}

func TestDeployPassesSettingsFileToEveryComposeCall(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "c3d4e5f6"
	spec := settingsSpec(appID, oneService(model.ServiceSettings{Restart: model.RestartAlways}))
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, "compose.yml")
	settingsPath := filepath.Join(dir, SettingsFile)
	const project = "acme-prod-web-c3d4e5f6"
	files := []string{composePath, settingsPath}

	fake := newFakeRunner()
	fake.respond("ps --format json", "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), "deadbeef\n", nil)

	if _, err := New(fake, root).Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	for _, sub := range [][]string{
		{"pull"},
		{"up", "-d", "--remove-orphans"},
		{"ps", "--format", "json"},
	} {
		if !hasCall(fake.calls, "docker", composeArgs(project, files, sub...)) {
			t.Errorf("no docker compose %v with both -f files\ncalls: %+v", sub, fake.calls)
		}
	}
}

func TestRollbackPassesSettingsAndOverride(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "d4e5f6a7"
	dir := filepath.Join(root, appID)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatalf("seed checkout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("seed compose file: %v", err)
	}
	spec := settingsSpec(appID, oneService(model.ServiceSettings{Memory: 1 << 20}))
	spec.Commit = "abcdef1234567890abcdef1234567890abcdef12"
	spec.ImageSet = map[string]string{"web": "nginx@sha256:one"}

	composePath := filepath.Join(dir, "compose.yml")
	settingsPath := filepath.Join(dir, SettingsFile)
	overridePath := filepath.Join(dir, OverrideFile)
	const project = "acme-prod-web-d4e5f6a7"
	// The settings first, the rollback's digest pin last: the pin is the
	// most specific thing said about the application and wins.
	files := []string{composePath, settingsPath, overridePath}

	fake := newFakeRunner()
	fake.respond("ps --format json", "[]", nil)

	if _, err := New(fake, root).Rollback(context.Background(), spec, nil); err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}
	if !hasCall(fake.calls, "docker", composeArgs(project, files, "up", "-d", "--remove-orphans")) {
		t.Fatalf("rollback did not pass all three -f files\ncalls: %+v", fake.calls)
	}
	if hasPull(fake.calls) {
		t.Error("a rollback must not pull")
	}
	for _, path := range []string{settingsPath, overridePath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was not written: %v", filepath.Base(path), err)
		}
	}
}

func TestDeployRemovesSettingsFileWhenSettingsAreCleared(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const appID = "e5f6a7b8"
	dir := filepath.Join(root, appID)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatalf("seed checkout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("seed compose file: %v", err)
	}
	settingsPath := filepath.Join(dir, SettingsFile)
	if err := os.WriteFile(settingsPath, []byte("services:\n  web:\n    restart: \"always\"\n"), 0o644); err != nil {
		t.Fatalf("seed settings file: %v", err)
	}

	fake := newFakeRunner()
	fake.respond("ps --format json", "[]", nil)
	fake.respond("rev-parse HEAD", "deadbeef\n", nil)

	if _, err := New(fake, root).Deploy(context.Background(), settingsSpec(appID, model.RuntimeSettings{}), nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Errorf("settings file still present after a deploy with none: %v", err)
	}
	composePath := filepath.Join(dir, "compose.yml")
	if !hasCall(fake.calls, "docker", composeArgs("acme-prod-web-e5f6a7b8", []string{composePath}, "pull")) {
		t.Errorf("compose was still passed a settings file\ncalls: %+v", fake.calls)
	}
}

func TestDeployRefusesInvalidSettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		settings model.RuntimeSettings
	}{
		{"port", oneService(model.ServiceSettings{Ports: []string{"nope"}})},
		{"volume", oneService(model.ServiceSettings{Volumes: []string{"./data:/var/lib/data"}})},
		{"healthcheck", oneService(model.ServiceSettings{Healthcheck: &model.Healthcheck{Test: []string{"CMD-SHELL", "x"}}})},
		{"service name", model.RuntimeSettings{Services: map[string]model.ServiceSettings{"-web": {}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			fake := newFakeRunner()
			_, err := New(fake, root).Deploy(context.Background(), settingsSpec("f6a7b8c9", tt.settings), nil)
			if err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			if len(fake.calls) != 0 {
				t.Errorf("refused settings still ran %d commands: %+v", len(fake.calls), fake.calls)
			}
		})
	}
}
