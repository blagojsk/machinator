package deploy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeCall is one invocation the fakeRunner recorded, in the order it ran.
type fakeCall struct {
	name string
	args []string
}

// fakeMatch is one canned response, tried in registration order against the
// joined argv of a call.
type fakeMatch struct {
	substr string
	output string
	err    error
}

// fakeRunner is a Runner driven by canned responses matched on a substring
// of the joined "name args..." line; a call matching none of them gets
// empty output and no error, so a test only has to program the calls it
// cares about. A git clone additionally does what the real command does to
// the filesystem -- creates the destination directory, a .git marker, and
// the compose file the executor stats right afterward -- because deploy.go
// has no other way to tell a fake clone from a real one.
type fakeRunner struct {
	calls       []fakeCall
	matches     []fakeMatch
	composePath string // relative path written into a cloned checkout; "" disables the clone side effect
	envs        [][]string
	// stdins is what each call was given on standard input, in the same
	// order as calls: "" for every one but a `docker login`, which is the
	// whole reason the seam has a second method.
	stdins []string
	// cleans marks the calls made through RunClean, and envFiles holds what each --env-file held while its
	// command ran, in order: the path itself is recorded as ENVFILE, since a directory of its own is made per run.
	cleans   []bool
	envFiles []string
}

// gitVerb is the subcommand of a git argv, past any -c pair.
func gitVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++
			continue
		}
		return args[i]
	}
	return ""
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{composePath: model.DefaultComposePath}
}

func (f *fakeRunner) respond(substr, output string, err error) {
	f.matches = append(f.matches, fakeMatch{substr: substr, output: output, err: err})
}

func (f *fakeRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	return f.RunStdin(ctx, env, "", name, args...)
}

func (f *fakeRunner) RunClean(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	out, err := f.RunStdin(ctx, env, "", name, args...)
	f.cleans[len(f.cleans)-1] = true
	return out, err
}

func (f *fakeRunner) RunStdin(_ context.Context, env []string, stdin string, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, fakeCall{name: name, args: append([]string(nil), args...)})
	f.cleans = append(f.cleans, false)
	for i, a := range args {
		if a == "--env-file" && i+1 < len(args) {
			body, _ := os.ReadFile(args[i+1])
			f.envFiles = append(f.envFiles, string(body))
			f.calls[len(f.calls)-1].args[i+1] = "ENVFILE"
		}
	}
	f.envs = append(f.envs, append([]string(nil), env...))
	f.stdins = append(f.stdins, stdin)

	if name == "git" && gitVerb(args) == "clone" && f.composePath != "" {
		dest := args[len(args)-1]
		composeFile := filepath.Join(dest, filepath.FromSlash(f.composePath))
		if err := os.MkdirAll(filepath.Dir(composeFile), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(composeFile, []byte("services: {}\n"), 0o644); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Join(dest, ".git"), 0o755); err != nil {
			return nil, err
		}
	}

	joined := strings.Join(append([]string{name}, args...), " ")
	for _, m := range f.matches {
		if strings.Contains(joined, m.substr) {
			return []byte(m.output), m.err
		}
	}
	return nil, nil
}

// gitKey and dockerKey build the same "name args..." line fakeRunner.Run
// joins a call into, so a test can register a response, or spell out a
// wanted call, without retyping the join.
func gitKey(args ...string) string    { return strings.Join(append([]string{"git"}, args...), " ") }
func dockerKey(args ...string) string { return strings.Join(append([]string{"docker"}, args...), " ") }

// composeArgs builds the argv a docker compose invocation carries, in the
// order (*Deployer).compose assembles it: the project, every -f in order,
// then the subcommand.
func composeArgs(project string, files []string, sub ...string) []string {
	args := []string{"compose", "-p", project}
	for _, f := range files {
		args = append(args, "-f", f)
	}
	return append(args, sub...)
}

type wantCall struct {
	name string
	args []string
}

func equalArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func assertCalls(t *testing.T, got []fakeCall, want []wantCall) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("calls = %d, want %d\ngot:  %+v\nwant: %+v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].name != want[i].name || !equalArgs(got[i].args, want[i].args) {
			t.Fatalf("call[%d] = %s %v, want %s %v", i, got[i].name, got[i].args, want[i].name, want[i].args)
		}
	}
}

func hasCall(calls []fakeCall, name string, args []string) bool {
	for _, c := range calls {
		if c.name == name && equalArgs(c.args, args) {
			return true
		}
	}
	return false
}

func containsClone(calls []fakeCall) bool {
	for _, c := range calls {
		if c.name == "git" && len(c.args) > 0 && c.args[0] == "clone" {
			return true
		}
	}
	return false
}

func hasPull(calls []fakeCall) bool {
	for _, c := range calls {
		if c.name == "docker" && len(c.args) > 0 && c.args[len(c.args)-1] == "pull" {
			return true
		}
	}
	return false
}

func equalImageSet(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestDeployClonesOnFirstDeploy(t *testing.T) {
	root := t.TempDir()
	const appID = "a1b2c3d4"
	url, ref, path := "https://example.com/acme/web.git", "main", "compose.yml"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-a1b2c3d4"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, path)

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), "deadbeef1234567890abcdef1234567890abcdef\n", nil)

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	want := []wantCall{
		{"git", []string{"clone", "--depth", "1", "--branch", ref, url, dir}},
		{"docker", composeArgs(project, []string{composePath}, "pull")},
		{"docker", composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")},
		{"docker", composeArgs(project, []string{composePath}, "ps", "--format", "json")},
		{"git", []string{"-C", dir, "rev-parse", "HEAD"}},
	}
	assertCalls(t, fake.calls, want)

	if want := "deadbeef1234567890abcdef1234567890abcdef"; result.Commit != want {
		t.Errorf("Commit = %q, want %q", result.Commit, want)
	}
}

func TestDeployFetchesOnSecondDeploy(t *testing.T) {
	root := t.TempDir()
	const appID = "b2c3d4e5"
	dir := filepath.Join(root, appID)
	path := "compose.yml"
	composePath := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatalf("seed checkout: %v", err)
	}
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("seed compose file: %v", err)
	}

	url, ref := "https://example.com/acme/web.git", "main"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-b2c3d4e5"

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	want := []wantCall{
		{"git", []string{"-C", dir, "remote", "set-url", "origin", url}},
		{"git", []string{"-C", dir, "fetch", "--depth", "1", "origin", ref}},
		{"git", []string{"-C", dir, "checkout", "--force", "FETCH_HEAD"}},
		{"docker", composeArgs(project, []string{composePath}, "pull")},
		{"docker", composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")},
		{"docker", composeArgs(project, []string{composePath}, "ps", "--format", "json")},
		{"git", []string{"-C", dir, "rev-parse", "HEAD"}},
	}
	assertCalls(t, fake.calls, want)
	if containsClone(fake.calls) {
		t.Fatal("a second deploy of an existing checkout must never clone")
	}
}

func TestDeployEnvFile(t *testing.T) {
	t.Run("writes sorted quoted variables at 0600", func(t *testing.T) {
		root := t.TempDir()
		const appID = "c3d4e5f6"
		spec := model.DeploySpec{
			ApplicationID:   appID,
			ApplicationName: "web",
			Project:         "acme",
			Environment:     "prod",
			Kind:            model.KindImage,
			Source:          model.DeploySource{Image: "nginx:1.27"},
			Variables: map[string]string{
				"PLAIN":        "value",
				"WITH_NEWLINE": "line1\nline2",
				"WITH_QUOTE":   `qu"ote`,
				"WITH_SPACE":   "has space",
			},
		}
		const project = "acme-prod-web-c3d4e5f6"
		dir := filepath.Join(root, appID)
		composePath := filepath.Join(dir, model.DefaultComposePath)

		fake := newFakeRunner()
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

		d := New(fake, root)
		if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}

		envPath := filepath.Join(dir, EnvFile)
		data, err := os.ReadFile(envPath)
		if err != nil {
			t.Fatalf("read %s: %v", EnvFile, err)
		}
		want := "PLAIN=value\n" +
			`WITH_NEWLINE="line1\nline2"` + "\n" +
			`WITH_QUOTE="qu\"ote"` + "\n" +
			`WITH_SPACE="has space"` + "\n"
		if string(data) != want {
			t.Errorf(".env = %q, want %q", string(data), want)
		}
		info, err := os.Stat(envPath)
		if err != nil {
			t.Fatalf("stat %s: %v", EnvFile, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf(".env mode = %o, want 0600", perm)
		}
	})

	t.Run("chmods an existing env file to 0600", func(t *testing.T) {
		root := t.TempDir()
		const appID = "d4e5f6a7"
		dir := filepath.Join(root, appID)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("seed dir: %v", err)
		}
		envPath := filepath.Join(dir, EnvFile)
		if err := os.WriteFile(envPath, []byte("OLD=1\n"), 0o644); err != nil {
			t.Fatalf("seed .env: %v", err)
		}

		spec := model.DeploySpec{
			ApplicationID:   appID,
			ApplicationName: "web",
			Project:         "acme",
			Environment:     "prod",
			Kind:            model.KindImage,
			Source:          model.DeploySource{Image: "nginx:1.27"},
			Variables:       map[string]string{"NEW": "2"},
		}
		const project = "acme-prod-web-d4e5f6a7"
		composePath := filepath.Join(dir, model.DefaultComposePath)

		fake := newFakeRunner()
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

		d := New(fake, root)
		if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}

		info, err := os.Stat(envPath)
		if err != nil {
			t.Fatalf("stat %s: %v", EnvFile, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf(".env mode = %o, want 0600 even though it started at 0644", perm)
		}
		data, err := os.ReadFile(envPath)
		if err != nil {
			t.Fatalf("read %s: %v", EnvFile, err)
		}
		if want := "NEW=2\n"; string(data) != want {
			t.Errorf(".env = %q, want %q", string(data), want)
		}
	})
}

func TestDeployRefusesInvalidRef(t *testing.T) {
	tests := []struct {
		name string
		ref  string
	}{
		{"flag-like", "--upload-pack=evil"},
		{"space", "a b"},
		{"path climb", "../x"},
		{"leading dash", "-x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			d := New(fake, root)
			spec := model.DeploySpec{
				ApplicationID:   "6d14c5d6",
				ApplicationName: "web",
				Project:         "acme",
				Environment:     "prod",
				Kind:            model.KindCompose,
				Source:          model.DeploySource{URL: "https://example.com/x.git", Ref: tt.ref, Path: "compose.yml"},
			}
			if _, err := d.Deploy(context.Background(), spec, nil); err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an invalid ref must never run anything", len(fake.calls))
			}
		})
	}
}

func TestDeployRefusesInvalidSourceURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{"plain http", "http://x/y.git"},
		{"git protocol", "git://x/y"},
		{"bare path", "/etc/passwd"},
		{"flag-like", "--foo"},
		{"empty", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			d := New(fake, root)
			spec := model.DeploySpec{
				ApplicationID:   "7e25d6e7",
				ApplicationName: "web",
				Project:         "acme",
				Environment:     "prod",
				Kind:            model.KindCompose,
				Source:          model.DeploySource{URL: tt.url, Ref: "main", Path: "compose.yml"},
			}
			if _, err := d.Deploy(context.Background(), spec, nil); err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an invalid url must never run anything", len(fake.calls))
			}
		})
	}
}

func TestDeployRefusesInvalidComposePath(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"climbs out", "../../etc/passwd"},
		{"absolute", "/etc/passwd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			d := New(fake, root)
			spec := model.DeploySpec{
				ApplicationID:   "8f36e7f8",
				ApplicationName: "web",
				Project:         "acme",
				Environment:     "prod",
				Kind:            model.KindCompose,
				Source:          model.DeploySource{URL: "https://example.com/x.git", Ref: "main", Path: tt.path},
			}
			if _, err := d.Deploy(context.Background(), spec, nil); err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an invalid compose path must never run anything", len(fake.calls))
			}
		})
	}
}

func TestDeployRefusesInvalidProjectName(t *testing.T) {
	tests := []struct {
		name            string
		project         string
		applicationName string
	}{
		{"upper-case project", "MyProject", "web"},
		{"upper-case application", "acme", "Web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			d := New(fake, root)
			spec := model.DeploySpec{
				ApplicationID:   "9047f8a9",
				ApplicationName: tt.applicationName,
				Project:         tt.project,
				Environment:     "prod",
				Kind:            model.KindCompose,
				Source:          model.DeploySource{URL: "https://example.com/x.git", Ref: "main", Path: "compose.yml"},
			}
			_, err := d.Deploy(context.Background(), spec, nil)
			if err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			// Named, so that a valid id going bad could not make this pass
			// for the wrong reason.
			if !strings.Contains(err.Error(), "compose project name") {
				t.Errorf("error = %q, want it to name the compose project name", err)
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an unusable compose project name must never run anything", len(fake.calls))
			}
		})
	}
}

// The application id is what keeps two applications from sharing a compose
// project, and what names the directory a checkout lives in. Anything that is
// not one is refused before a command runs.
func TestDeployRefusesInvalidApplicationID(t *testing.T) {
	for _, id := range []string{"", "app", "A1B2C3D4", "a1b2c3d", "a1b2c3d4e", "../etc", "a1b2c3d/"} {
		t.Run(id, func(t *testing.T) {
			fake := newFakeRunner()
			d := New(fake, t.TempDir())
			spec := model.DeploySpec{
				ApplicationID:   id,
				ApplicationName: "web",
				Project:         "acme",
				Environment:     "prod",
				Kind:            model.KindCompose,
				Source:          model.DeploySource{URL: "https://example.com/x.git", Ref: "main", Path: "compose.yml"},
			}
			_, err := d.Deploy(context.Background(), spec, nil)
			if err == nil {
				t.Fatal("Deploy() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), "is not an id") {
				t.Errorf("error = %q, want it to name the application id", err)
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an id that is not one must never run anything", len(fake.calls))
			}
		})
	}
}

func TestDeployImageKind(t *testing.T) {
	root := t.TempDir()
	const appID = "e5f6a7b8"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindImage,
		Source:          model.DeploySource{Image: "nginx:1.27"},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-e5f6a7b8"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, model.DefaultComposePath)

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read compose file: %v", err)
	}
	want := "services:\n  web:\n    image: \"nginx:1.27\"\n    restart: unless-stopped\n"
	if string(data) != want {
		t.Errorf("compose.yml = %q, want %q", string(data), want)
	}

	wantCalls := []wantCall{
		{"docker", composeArgs(project, []string{composePath}, "pull")},
		{"docker", composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")},
		{"docker", composeArgs(project, []string{composePath}, "ps", "--format", "json")},
	}
	assertCalls(t, fake.calls, wantCalls)

	if result.Commit != "" {
		t.Errorf("Commit = %q, want empty: an image application has no repository", result.Commit)
	}
}

func TestDeployImageSet(t *testing.T) {
	t.Run("compose ps as a json array", func(t *testing.T) {
		root := t.TempDir()
		const appID = "f6a7b8c9"
		spec := imageKindSpec(appID)
		const project = "acme-prod-app-f6a7b8c9"
		dir := filepath.Join(root, appID)
		composePath := filepath.Join(dir, model.DefaultComposePath)

		fake := newFakeRunner()
		psOut := `[{"Service":"web","Image":"registry.example/web:v1"},{"Service":"worker","Image":"registry.example/worker:v2"}]`
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), psOut, nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", "registry.example/web:v1"),
			`["someother/other@sha256:zzzz9999","registry.example/web@sha256:aaaa1111"]`, nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", "registry.example/worker:v2"),
			`["registry.example/worker@sha256:bbbb2222"]`, nil)

		d := New(fake, root)
		result, err := d.Deploy(context.Background(), spec, nil)
		if err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}
		want := map[string]string{
			"web":    "registry.example/web@sha256:aaaa1111",
			"worker": "registry.example/worker@sha256:bbbb2222",
		}
		if !equalImageSet(result.ImageSet, want) {
			t.Errorf("ImageSet = %v, want %v", result.ImageSet, want)
		}
	})

	t.Run("compose ps as one object per line", func(t *testing.T) {
		root := t.TempDir()
		const appID = "07b8c9d0"
		spec := imageKindSpec(appID)
		const project = "acme-prod-app-07b8c9d0"
		dir := filepath.Join(root, appID)
		composePath := filepath.Join(dir, model.DefaultComposePath)

		fake := newFakeRunner()
		psOut := `{"Service":"api","Image":"registry.example/api:v3"}` + "\n" +
			`{"Service":"db","Image":"registry.example/db:v4"}` + "\n"
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), psOut, nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", "registry.example/api:v3"),
			`["registry.example/api@sha256:cccc3333"]`, nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", "registry.example/db:v4"),
			`["registry.example/db@sha256:dddd4444"]`, nil)

		d := New(fake, root)
		result, err := d.Deploy(context.Background(), spec, nil)
		if err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}
		want := map[string]string{
			"api": "registry.example/api@sha256:cccc3333",
			"db":  "registry.example/db@sha256:dddd4444",
		}
		if !equalImageSet(result.ImageSet, want) {
			t.Errorf("ImageSet = %v, want %v", result.ImageSet, want)
		}
	})

	t.Run("empty repo digests falls back to the image id", func(t *testing.T) {
		root := t.TempDir()
		const appID = "18c9d0e1"
		spec := imageKindSpec(appID)
		const project = "acme-prod-app-18c9d0e1"
		dir := filepath.Join(root, appID)
		composePath := filepath.Join(dir, model.DefaultComposePath)

		fake := newFakeRunner()
		psOut := `[{"Service":"app","Image":"localbuild:dev"}]`
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), psOut, nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", "localbuild:dev"), "[]", nil)
		fake.respond(dockerKey("image", "inspect", "--format", "{{.Id}}", "localbuild:dev"), "sha256:cccc3333\n", nil)

		d := New(fake, root)
		result, err := d.Deploy(context.Background(), spec, nil)
		if err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}
		want := map[string]string{"app": "sha256:cccc3333"}
		if !equalImageSet(result.ImageSet, want) {
			t.Errorf("ImageSet = %v, want %v", result.ImageSet, want)
		}
	})
}

// imageKindSpec is the fixed image-kind spec every TestDeployImageSet
// subtest deploys; only the ps and inspect responses differ between them.
func imageKindSpec(appID string) model.DeploySpec {
	return model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "app",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindImage,
		Source:          model.DeploySource{Image: "placeholder:latest"},
		Variables:       map[string]string{},
	}
}

func TestRollbackOverride(t *testing.T) {
	root := t.TempDir()
	const appID = "29d0e1f2"
	url, ref, path := "https://example.com/acme/web.git", "main", "compose.yml"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-29d0e1f2"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, path)

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("setup Deploy() error = %v", err)
	}
	fake.calls = nil // isolate the rollback's own calls from the setup deploy's

	const commit = "0123456789abcdef0123456789abcdef01234567"
	imageSet := map[string]string{
		"web": "myrepo/web@sha256:1111",
		"api": "myrepo/api@sha256:2222",
	}
	rollbackSpec := spec
	rollbackSpec.ImageSet = imageSet
	rollbackSpec.Commit = commit
	overridePath := filepath.Join(dir, OverrideFile)

	// The fetch for the rollback's own commit is allowed to fail -- the
	// checkout right after it is what deploy.go actually depends on.
	fake.respond(gitKey("-C", dir, "fetch", "--depth", "1", "origin", commit), "", errors.New("could not find commit"))
	fake.respond(dockerKey(composeArgs(project, []string{composePath, overridePath}, "ps", "--format", "json")...), "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), commit+"\n", nil)

	result, err := d.Rollback(context.Background(), rollbackSpec, nil)
	if err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}

	data, err := os.ReadFile(overridePath)
	if err != nil {
		t.Fatalf("read %s: %v", OverrideFile, err)
	}
	want := "# Written by machinator: the image set of the deployment being rolled back to.\n" +
		"services:\n" +
		"  api:\n    image: \"myrepo/api@sha256:2222\"\n" +
		"  web:\n    image: \"myrepo/web@sha256:1111\"\n"
	if string(data) != want {
		t.Errorf("%s = %q, want %q", OverrideFile, string(data), want)
	}

	wantCalls := []wantCall{
		{"git", []string{"-C", dir, "remote", "set-url", "origin", url}},
		{"git", []string{"-C", dir, "fetch", "--depth", "1", "origin", ref}},
		{"git", []string{"-C", dir, "checkout", "--force", "FETCH_HEAD"}},
		{"git", []string{"-C", dir, "fetch", "--depth", "1", "origin", commit}},
		{"git", []string{"-C", dir, "checkout", "--force", commit}},
		{"docker", composeArgs(project, []string{composePath, overridePath}, "up", "-d", "--remove-orphans")},
		{"docker", composeArgs(project, []string{composePath, overridePath}, "ps", "--format", "json")},
		{"git", []string{"-C", dir, "rev-parse", "HEAD"}},
	}
	assertCalls(t, fake.calls, wantCalls)

	if hasPull(fake.calls) {
		t.Error("a rollback must not pull: it runs the images already named by digest")
	}
	if !hasCall(fake.calls, "git", []string{"-C", dir, "checkout", "--force", commit}) {
		t.Error("rollback did not check out the commit it is rolling back to")
	}
	if result.Commit != commit {
		t.Errorf("Commit = %q, want %q", result.Commit, commit)
	}
}

func TestRollbackRefusesInvalidCommit(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRunner()
	d := New(fake, root)
	spec := model.DeploySpec{
		ApplicationID:   "b269babb",
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: "https://example.com/x.git", Ref: "main", Path: "compose.yml"},
		Commit:          "short",
	}
	if _, err := d.Rollback(context.Background(), spec, nil); err == nil {
		t.Fatal("Rollback() error = nil, want a refusal")
	}
	if len(fake.calls) != 0 {
		t.Fatalf("calls = %d, want 0: an invalid commit must never run anything", len(fake.calls))
	}
}

func TestDeployRemovesRollbackOverride(t *testing.T) {
	root := t.TempDir()
	const appID = "3ae1f2a3"
	dir := filepath.Join(root, appID)
	path := "compose.yml"
	composePath := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatalf("seed checkout: %v", err)
	}
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("seed compose file: %v", err)
	}
	overridePath := filepath.Join(dir, OverrideFile)
	if err := os.WriteFile(overridePath, []byte("leftover: true\n"), 0o644); err != nil {
		t.Fatalf("seed override file: %v", err)
	}

	url, ref := "https://example.com/acme/web.git", "main"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-3ae1f2a3"

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	if _, err := os.Stat(overridePath); !os.IsNotExist(err) {
		t.Fatalf("%s still exists after a plain deploy: stat error = %v", OverrideFile, err)
	}
	for _, c := range fake.calls {
		if c.name != "docker" {
			continue
		}
		for _, a := range c.args {
			if a == overridePath {
				t.Fatalf("compose call %v still references the rollback override", c.args)
			}
		}
	}
}

func TestDeployBuildLogOnSuccess(t *testing.T) {
	root := t.TempDir()
	const appID = "4bf2a3b4"
	url, ref, path := "https://example.com/acme/web.git", "main", "compose.yml"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-4bf2a3b4"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, path)

	fake := newFakeRunner()
	fake.respond(gitKey("clone", "--depth", "1", "--branch", ref, url, dir), "Cloning into 'app-log'...\ndone\n", nil)
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "pull")...), "Pulling web ... done\n", nil)
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	log := result.Log
	cloneLine := "$ " + gitKey("clone", "--depth", "1", "--branch", ref, url, dir)
	composeLine := "$ " + dockerKey(composeArgs(project, []string{composePath}, "pull")...)
	cloneIdx, composeIdx := strings.Index(log, cloneLine), strings.Index(log, composeLine)
	if cloneIdx < 0 || composeIdx < 0 || cloneIdx > composeIdx {
		t.Fatalf("log does not show %q before %q:\n%s", cloneLine, composeLine, log)
	}
	if !strings.Contains(log, "Cloning into 'app-log'...") {
		t.Errorf("log missing the clone command's own output:\n%s", log)
	}
	if !strings.Contains(log, "Pulling web ... done") {
		t.Errorf("log missing the pull command's own output:\n%s", log)
	}
}

func TestDeployBuildLogOnFailingStep(t *testing.T) {
	root := t.TempDir()
	const appID = "5c03b4c5"
	url, ref, path := "https://example.com/acme/web.git", "main", "compose.yml"
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: url, Ref: ref, Path: path},
		Variables:       map[string]string{},
	}
	const project = "acme-prod-web-5c03b4c5"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, path)

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")...),
		"Error response from daemon: port already in use\n", errors.New("exit status 1"))

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err == nil {
		t.Fatal("Deploy() error = nil, want the up failure")
	}

	log := result.Log
	cloneLine := "$ " + gitKey("clone", "--depth", "1", "--branch", ref, url, dir)
	pullLine := "$ " + dockerKey(composeArgs(project, []string{composePath}, "pull")...)
	upLine := "$ " + dockerKey(composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")...)
	for _, want := range []string{cloneLine, pullLine, upLine} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	if !strings.Contains(log, "Error response from daemon: port already in use") {
		t.Errorf("log missing the failing step's own output:\n%s", log)
	}
	if strings.Contains(log, "ps --format json") {
		t.Errorf("log runs past the failed step into ps:\n%s", log)
	}
	if strings.Contains(log, "rev-parse") {
		t.Errorf("log runs past the failed step into rev-parse:\n%s", log)
	}
}

// TestDeployGeneratedCompose covers the file the hub writes itself -- a
// managed database. Nothing is cloned and no image compose is invented: the
// spec's own bytes are the compose file, and the directory is the compose
// project name rather than the id, so a database id that happens to match an
// application id cannot land in that application's checkout.
func TestDeployGeneratedCompose(t *testing.T) {
	root := t.TempDir()
	const databaseID = "0a1b2c3d"
	const compose = "services:\n  db:\n    image: \"postgres:18-alpine\"\n"
	spec := model.DeploySpec{
		ApplicationID:   databaseID,
		ApplicationName: "db",
		Project:         "acme",
		Environment:     "prod",
		Compose:         compose,
		Variables:       map[string]string{"MACHINATOR_DATABASE_PASSWORD": "s3cret"},
	}
	const project = "acme-prod-db-0a1b2c3d"
	dir := filepath.Join(root, project)
	composePath := filepath.Join(dir, model.DefaultComposePath)

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	result, err := New(fake, root).Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v\n%s", err, result.Log)
	}

	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read compose file: %v", err)
	}
	if string(data) != compose {
		t.Errorf("compose.yml = %q, want the spec's own bytes %q", data, compose)
	}
	env, err := os.ReadFile(filepath.Join(dir, EnvFile))
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	if got, want := string(env), "MACHINATOR_DATABASE_PASSWORD=s3cret\n"; got != want {
		t.Errorf(".env = %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Join(dir, EnvFile))
	if err != nil {
		t.Fatalf("stat env file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf(".env mode = %v, want 0600: it is the one file holding the password in clear", perm)
	}

	assertCalls(t, fake.calls, []wantCall{
		{"docker", composeArgs(project, []string{composePath}, "pull")},
		{"docker", composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")},
		{"docker", composeArgs(project, []string{composePath}, "ps", "--format", "json")},
	})
	if result.Commit != "" {
		t.Errorf("Commit = %q, want empty: a generated compose file has no repository", result.Commit)
	}
	for _, c := range fake.calls {
		if c.name == "git" {
			t.Errorf("a generated compose file cloned something: %v", c)
		}
	}
}

// TestDeployGeneratedComposeWinsOverTheKind is what keeps a managed database
// out of the clone path: its spec carries no source at all, and a kind that
// clones -- or, for a built one, clones and builds -- would otherwise be
// acted on before the compose file was ever looked at.
func TestDeployGeneratedComposeWinsOverTheKind(t *testing.T) {
	root := t.TempDir()
	spec := model.DeploySpec{
		ApplicationID:   "0a1b2c3d",
		ApplicationName: "db",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindStatic, // it would build on its own; the compose file decides
		Compose:         "services: {}\n",
	}
	fake := newFakeRunner()
	fake.respond("ps --format json", "[]", nil)
	if _, err := New(fake, root).Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
}

// Git sources: a deploy key in the environment, a minted clone url kept out
// of the log and off the checkout's remote, a base directory, and a ref this
// one deploy names.

// gitSourceSpec is the compose deploy the four tests below start from.
func gitSourceSpec(appID string) model.DeploySpec {
	return model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source: model.DeploySource{
			URL: "ssh://git@github.com/acme/web.git", Ref: "main", Path: "compose.yml",
		},
		Variables: map[string]string{},
	}
}

// envOfCall is the environment the fake was given for the call at index i.
func envOfCall(f *fakeRunner, i int) []string {
	if i < 0 || i >= len(f.envs) {
		return nil
	}
	return f.envs[i]
}

// reachesRemote reports whether a git invocation talks to the repository
// rather than only to the checkout on disk. Those are the ones a deploy key
// has to be named to, and the ones a minted url reaches.
func reachesRemote(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "clone", "fetch", "set-url":
			return true
		}
	}
	return false
}

func TestDeployKeyReachesGitThroughTheEnvironment(t *testing.T) {
	root := t.TempDir()
	const appID = "c3d4e5f6"
	dir := filepath.Join(root, appID)
	keyPath := filepath.Join(root, appID+KeyFileSuffix)
	composePath := filepath.Join(dir, "compose.yml")
	const project = "acme-prod-web-c3d4e5f6"

	spec := gitSourceSpec(appID)
	spec.DeployKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----"

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	t.Run("the clone argv is unchanged", func(t *testing.T) {
		want := []string{"clone", "--depth", "1", "--branch", "main", spec.Source.URL, dir}
		if !hasCall(fake.calls, "git", want) {
			t.Errorf("calls = %+v, want a clone %v", fake.calls, want)
		}
	})

	t.Run("every git call that reaches the remote is given GIT_SSH_COMMAND", func(t *testing.T) {
		want := "GIT_SSH_COMMAND=ssh -i " + shellQuote(keyPath) +
			" -o StrictHostKeyChecking=accept-new -o IdentitiesOnly=yes"
		var reached int
		for i, call := range fake.calls {
			env := envOfCall(fake, i)
			if call.name == "git" && reachesRemote(call.args) {
				reached++
				if len(env) != 1 || env[0] != want {
					t.Errorf("git %v ran with env %v, want [%q]", call.args, env, want)
				}
				continue
			}
			// Everything else -- docker, and the rev-parse that only reads
			// the checkout -- has no business holding a key.
			if len(env) != 0 {
				t.Errorf("%s %v ran with env %v, want none", call.name, call.args, env)
			}
		}
		if reached == 0 {
			t.Error("no git call reached the remote at all")
		}
	})

	t.Run("the key is written beside the checkout at 0600", func(t *testing.T) {
		info, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat the key: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
		body, err := os.ReadFile(keyPath)
		if err != nil {
			t.Fatalf("read the key: %v", err)
		}
		// ssh refuses a key file that does not end in a newline.
		if got := string(body); got != spec.DeployKey+"\n" {
			t.Errorf("key = %q, want the spec's own with a trailing newline", got)
		}
	})
}

func TestMintedCloneURLIsScrubbedFromTheLogAndTheRemote(t *testing.T) {
	root := t.TempDir()
	const appID = "d4e5f607"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, "compose.yml")
	const project = "acme-prod-web-d4e5f607"
	const token = "ghs_1234567890abcdef"

	spec := gitSourceSpec(appID)
	spec.Source.URL = "https://github.com/acme/web.git"
	spec.CloneURL = "https://x-access-token:" + token + "@github.com/acme/web.git"

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)
	// git prints the url it was given back in its own progress output, which
	// is the second way it would reach the log.
	fake.respond("clone", "Cloning into '"+spec.CloneURL+"'...\n", nil)

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	t.Run("git is given the minted url", func(t *testing.T) {
		want := []string{"-c", "credential.helper=", "clone", "--depth", "1", "--branch", "main",
			"https://x-access-token@github.com/acme/web.git", dir}
		if !hasCall(fake.calls, "git", want) {
			t.Errorf("calls = %+v, want a clone with the url that names no token", fake.calls)
		}
		for _, call := range fake.calls {
			for _, arg := range call.args {
				if strings.Contains(arg, token) {
					t.Errorf("%s %v has the token among its arguments", call.name, call.args[:min(3, len(call.args))])
				}
			}
		}
	})

	t.Run("the remote is set back to the bare url", func(t *testing.T) {
		want := []string{"-C", dir, "remote", "set-url", "origin", spec.Source.URL}
		if !hasCall(fake.calls, "git", want) {
			t.Errorf("calls = %+v, want the remote reset to %q", fake.calls, spec.Source.URL)
		}
	})

	t.Run("neither the url nor the token is in the log", func(t *testing.T) {
		if strings.Contains(result.Log, token) || strings.Contains(result.Log, spec.CloneURL) {
			t.Errorf("the build log carries the credential:\n%s", result.Log)
		}
		if !strings.Contains(result.Log, "<redacted>") {
			t.Errorf("the build log does not say the url was redacted:\n%s", result.Log)
		}
	})
}

func TestBaseDirectoryMovesTheComposeFile(t *testing.T) {
	root := t.TempDir()
	const appID = "e5f60718"
	dir := filepath.Join(root, appID)
	const project = "acme-prod-web-e5f60718"

	spec := gitSourceSpec(appID)
	spec.BaseDir = "services/api"
	composePath := filepath.Join(dir, "services", "api", "compose.yml")

	fake := newFakeRunner()
	fake.composePath = "services/api/compose.yml"
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	if !hasCall(fake.calls, "docker", composeArgs(project, []string{composePath}, "pull")) {
		t.Errorf("calls = %+v, want compose run against %q", fake.calls, composePath)
	}
	if _, err := os.Stat(filepath.Join(dir, "services", "api", EnvFile)); err != nil {
		t.Errorf("the .env is not beside the compose file: %v", err)
	}
}

func TestDeployRefusesPathsAndURLsItWasNotGiven(t *testing.T) {
	root := t.TempDir()
	const appID = "f6071829"
	for _, tc := range []struct {
		name string
		tune func(*model.DeploySpec)
	}{
		{name: "a base directory that climbs out", tune: func(s *model.DeploySpec) { s.BaseDir = "../../etc" }},
		{name: "a base directory that is absolute", tune: func(s *model.DeploySpec) { s.BaseDir = "/etc" }},
		{name: "a ref that is a flag", tune: func(s *model.DeploySpec) { s.Ref = "--upload-pack=touch" }},
		{name: "a clone url the hub would not mint", tune: func(s *model.DeploySpec) {
			s.CloneURL = "https://user:pass@example.com/x.git; rm -rf /"
		}},
		{name: "a clone url over ssh", tune: func(s *model.DeploySpec) { s.CloneURL = "ssh://git@github.com/acme/web.git" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := gitSourceSpec(appID)
			tc.tune(&spec)
			fake := newFakeRunner()
			if _, err := New(fake, root).Deploy(context.Background(), spec, nil); err == nil {
				t.Fatal("it was accepted")
			}
			if len(fake.calls) != 0 {
				t.Errorf("it ran %+v before refusing", fake.calls)
			}
		})
	}
}

func TestDeployChecksOutTheRefItWasGiven(t *testing.T) {
	root := t.TempDir()
	const appID = "07182930"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, "compose.yml")
	const project = "acme-prod-web-07182930"
	commit := strings.Repeat("ab", 20)

	t.Run("the commit is already here", func(t *testing.T) {
		spec := gitSourceSpec(appID)
		spec.Ref = commit
		fake := newFakeRunner()
		fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

		if _, err := New(fake, t.TempDir()).Deploy(context.Background(), spec, nil); err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}
		for _, call := range fake.calls {
			if call.name == "git" && len(call.args) > 2 && call.args[2] == "fetch" && call.args[3] == "--unshallow" {
				t.Error("it deepened a checkout that already held the commit")
			}
		}
	})

	t.Run("the commit is not in the shallow checkout", func(t *testing.T) {
		deepRoot := t.TempDir()
		deepDir := filepath.Join(deepRoot, appID)
		deepCompose := filepath.Join(deepDir, "compose.yml")
		spec := gitSourceSpec(appID)
		spec.Ref = commit
		fake := newFakeRunner()
		fake.respond(dockerKey(composeArgs(project, []string{deepCompose}, "ps", "--format", "json")...), "[]", nil)
		// Both the fetch of the commit and the first checkout fail, which is
		// what a shallow clone that does not hold it does.
		fake.respond(gitKey("-C", deepDir, "fetch", "--depth", "1", "origin", commit), "", errors.New("no such ref"))
		failedCheckouts := 0
		fake.matches = append(fake.matches, fakeMatch{
			substr: gitKey("-C", deepDir, "checkout", "--force", commit),
			err:    errors.New("reference is not a tree"),
		})

		if _, err := New(fake, deepRoot).Deploy(context.Background(), spec, nil); err == nil {
			t.Fatal("a checkout that never succeeds must fail the deploy")
		}
		for _, call := range fake.calls {
			if call.name == "git" && len(call.args) > 3 && call.args[2] == "checkout" && call.args[4] == commit {
				failedCheckouts++
			}
		}
		if failedCheckouts != 2 {
			t.Errorf("it tried the checkout %d times, want twice -- once shallow and once deepened", failedCheckouts)
		}
		if !hasCall(fake.calls, "git", []string{"-C", deepDir, "fetch", "--unshallow", "origin"}) {
			t.Errorf("calls = %+v, want a deepening fetch after the first checkout failed", fake.calls)
		}
	})

	t.Run("a ref that fetched cleanly is checked out as FETCH_HEAD, never by name", func(t *testing.T) {
		// spec.Ref names the same branch the application's own source does.
		// A local branch of that name is exactly what the initial clone
		// leaves behind, stale, at the tip it had then -- resolving the
		// checkout by name would silently check that out instead of what
		// the fetch just brought down.
		newRoot := t.TempDir()
		newDir := filepath.Join(newRoot, appID)
		newCompose := filepath.Join(newDir, "compose.yml")
		spec := gitSourceSpec(appID)
		spec.Ref = "main"
		fake := newFakeRunner()
		fake.respond(dockerKey(composeArgs(project, []string{newCompose}, "ps", "--format", "json")...), "[]", nil)

		if _, err := New(fake, newRoot).Deploy(context.Background(), spec, nil); err != nil {
			t.Fatalf("Deploy() error = %v", err)
		}
		if !hasCall(fake.calls, "git", []string{"-C", newDir, "fetch", "--depth", "1", "origin", "main"}) {
			t.Errorf("calls = %+v, want a targeted fetch of the ref", fake.calls)
		}
		if !hasCall(fake.calls, "git", []string{"-C", newDir, "checkout", "--force", "FETCH_HEAD"}) {
			t.Errorf("calls = %+v, want a checkout of FETCH_HEAD after the ref fetched cleanly", fake.calls)
		}
		if hasCall(fake.calls, "git", []string{"-C", newDir, "checkout", "--force", "main"}) {
			t.Error("it checked out the ref by name, which a stale local branch of the same name would shadow")
		}
	})
}

// TestShellQuotePreservesAWordWithSpacesOrQuotes covers GIT_SSH_COMMAND's own
// path back into a shell: git parses that variable with "sh -c", so a
// --deploy-root containing a space would otherwise split the -i flag's value
// into two words instead of naming one key file.
func TestShellQuotePreservesAWordWithSpacesOrQuotes(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"plain path", "/var/lib/machinator/07182930.key"},
		{"a space", "/var/lib/machine room/07182930.key"},
		{"a single quote", "/var/lib/machinator's/07182930.key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			quoted := shellQuote(tc.in)
			// The quoted value is embedded in the script text itself, exactly
			// as GIT_SSH_COMMAND's whole value is when git runs it through
			// "sh -c": this is what proves it survives as one word.
			out, err := exec.Command("sh", "-c", "printf '%s' "+quoted).Output()
			if err != nil {
				t.Fatalf("sh -c: %v", err)
			}
			if string(out) != tc.in {
				t.Errorf("sh saw %q, want %q", out, tc.in)
			}
		})
	}
}

// buildSpec is the spec every build test starts from: one repository, one
// application, and whichever kind the case is about.
func buildSpec(kind model.ApplicationKind, source model.DeploySource) model.DeploySpec {
	source.URL = "https://example.com/acme/web.git"
	source.Ref = "main"
	return model.DeploySpec{
		ApplicationID:   "a1b2c3d4",
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            kind,
		Source:          source,
		Variables:       map[string]string{},
	}
}

const buildCommit = "deadbeef1234567890abcdef1234567890abcdef"

func TestDeployBuiltKinds(t *testing.T) {
	const appID = "a1b2c3d4"
	const project = "acme-prod-web-a1b2c3d4"

	for _, tc := range []struct {
		name string
		spec func(root string) model.DeploySpec
		// build is the one invocation the kind's build step is, with %s
		// standing for the checkout directory.
		build wantCall
		// dockerfile, when set, is the generated Dockerfile the kind writes
		// and the body it must contain.
		dockerfileBody string
	}{
		{
			name: "dockerfile at the root",
			spec: func(string) model.DeploySpec {
				return buildSpec(model.KindDockerfile, model.DeploySource{})
			},
			build: wantCall{"docker", []string{"build", "-t", "machinator/" + appID + ":" + buildCommit,
				"-f", "DIR/Dockerfile", "DIR"}},
		},
		{
			name: "dockerfile with a context and build arguments",
			spec: func(string) model.DeploySpec {
				spec := buildSpec(model.KindDockerfile, model.DeploySource{
					Dockerfile: "services/api/Dockerfile", Context: "services/api",
				})
				spec.Variables = map[string]string{"TOKEN": "s3cret", "VERSION": "1.4"}
				spec.BuildArgs = map[string]string{"VERSION": "1.4"}
				return spec
			},
			build: wantCall{"docker", []string{"build", "-t", "machinator/" + appID + ":" + buildCommit,
				"-f", "DIR/services/api/Dockerfile", "--build-arg", "VERSION", "DIR/services/api"}},
		},
		{
			name: "static site",
			spec: func(string) model.DeploySpec {
				return buildSpec(model.KindStatic, model.DeploySource{BuildDir: "public"})
			},
			build: wantCall{"docker", []string{"build", "-t", "machinator/" + appID + ":" + buildCommit,
				"-f", "ROOT/" + appID + StaticDockerfileSuffix, "DIR"}},
			dockerfileBody: "FROM " + StaticImage + "\nCOPY public " + StaticRoot + "\n",
		},
		{
			name: "buildpack",
			spec: func(string) model.DeploySpec {
				return buildSpec(model.KindBuildpack, model.DeploySource{Builder: "paketobuildpacks/builder-jammy-tiny"})
			},
			build: wantCall{"pack", []string{"build", "machinator/" + appID + ":" + buildCommit,
				"--builder", "paketobuildpacks/builder-jammy-tiny", "--path", "DIR"}},
		},
		{
			name: "buildpack with the default builder and an environment",
			spec: func(string) model.DeploySpec {
				spec := buildSpec(model.KindBuildpack, model.DeploySource{})
				spec.BuildArgs = map[string]string{"NODE_ENV": "production"}
				return spec
			},
			build: wantCall{"pack", []string{"build", "machinator/" + appID + ":" + buildCommit,
				"--builder", model.DefaultBuilder, "--path", "DIR",
				"--env-file", "ENVFILE"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, appID)
			composePath := filepath.Join(dir, GeneratedComposeFile)
			spec := tc.spec(root)

			fake := newFakeRunner()
			fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), buildCommit+"\n", nil)
			fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)

			d := New(fake, root)
			result, err := d.Deploy(context.Background(), spec, nil)
			if err != nil {
				t.Fatalf("Deploy() error = %v\n%s", err, result.Log)
			}
			if result.Commit != buildCommit {
				t.Errorf("commit = %q, want %q", result.Commit, buildCommit)
			}

			want := []wantCall{
				{"git", []string{"clone", "--depth", "1", "--branch", "main", spec.Source.URL, dir}},
				{"git", []string{"-C", dir, "rev-parse", "HEAD"}},
				expand(tc.build, root, dir),
				{"docker", composeArgs(project, []string{composePath}, "up", "-d", "--remove-orphans")},
				{"docker", composeArgs(project, []string{composePath}, "ps", "--format", "json")},
			}
			assertCalls(t, fake.calls, want)

			// A built image exists in no registry, so pulling it would fail
			// on every deploy of every built application.
			if hasPull(fake.calls) {
				t.Error("a built kind pulled; the image it names was made on this host")
			}

			body, err := os.ReadFile(composePath)
			if err != nil {
				t.Fatalf("read the generated compose file: %v", err)
			}
			wantImage := `image: "machinator/` + appID + ":" + buildCommit + `"`
			if !strings.Contains(string(body), wantImage) {
				t.Errorf("generated compose file = %q, want it to name %s", body, wantImage)
			}
			if tc.dockerfileBody != "" {
				generated, err := os.ReadFile(filepath.Join(root, appID+StaticDockerfileSuffix))
				if err != nil {
					t.Fatalf("read the generated Dockerfile: %v", err)
				}
				if !strings.Contains(string(generated), tc.dockerfileBody) {
					t.Errorf("generated Dockerfile = %q, want it to contain %q", generated, tc.dockerfileBody)
				}
			}
		})
	}
}

// expand fills DIR and ROOT into a wanted call's arguments, so a table row
// can spell an argv without knowing the temporary directory it will run in.
func expand(call wantCall, root, dir string) wantCall {
	out := wantCall{name: call.name}
	for _, arg := range call.args {
		arg = strings.ReplaceAll(arg, "ROOT", root)
		arg = strings.ReplaceAll(arg, "DIR", dir)
		out.args = append(out.args, filepath.FromSlash(arg))
	}
	return out
}

func TestDeployBuildArgsAreOnlyBuildTimeVariables(t *testing.T) {
	const appID = "a1b2c3d4"
	root := t.TempDir()
	dir := filepath.Join(root, appID)
	spec := buildSpec(model.KindDockerfile, model.DeploySource{})
	spec.Variables = map[string]string{"TOKEN": "s3cret", "VERSION": "1.4"}
	spec.BuildArgs = map[string]string{"VERSION": "1.4"}

	fake := newFakeRunner()
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), buildCommit+"\n", nil)
	d := New(fake, root)
	if _, err := d.Deploy(context.Background(), spec, nil); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	var build []string
	for _, c := range fake.calls {
		if c.name == "docker" && len(c.args) > 0 && c.args[0] == "build" {
			build = c.args
		}
	}
	joined := strings.Join(build, " ")
	if !strings.Contains(joined, "--build-arg VERSION") || strings.Contains(joined, "1.4") {
		t.Errorf("build argv = %v, want the build-time variable", build)
	}
	// A variable that is not build_time becomes the .env and nothing else:
	// a build argument is baked into an image layer and readable by anyone
	// who can pull it.
	if strings.Contains(joined, "TOKEN") {
		t.Errorf("build argv = %v, want no run-time variable in it", build)
	}
}

func TestDeployLogsInToARegistry(t *testing.T) {
	const appID = "e5f6a7b8"
	const password = "hunter2-hunter2"
	root := t.TempDir()
	spec := model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindImage,
		Source:          model.DeploySource{Image: "registry.example.com/acme/web:1.4"},
		Variables:       map[string]string{},
		Registry: &model.RegistryCredential{
			Server: "registry.example.com", Username: "acme", Password: password,
		},
	}
	fake := newFakeRunner()
	d := New(fake, root)
	result, err := d.Deploy(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Deploy() error = %v\n%s", err, result.Log)
	}

	login, logout := -1, -1
	for i, c := range fake.calls {
		if c.name != "docker" || len(c.args) == 0 {
			continue
		}
		switch c.args[0] {
		case "login":
			login = i
			want := []string{"login", "registry.example.com", "--username", "acme", "--password-stdin"}
			if !equalArgs(c.args, want) {
				t.Errorf("login argv = %v, want %v", c.args, want)
			}
			if fake.stdins[i] != password {
				t.Errorf("login stdin = %q, want the password", fake.stdins[i])
			}
		case "logout":
			logout = i
			if !equalArgs(c.args, []string{"logout", "registry.example.com"}) {
				t.Errorf("logout argv = %v", c.args)
			}
		}
	}
	if login != 0 {
		t.Errorf("login is call %d, want the first one: the pull that follows it needs it", login)
	}
	if logout != len(fake.calls)-1 {
		t.Errorf("logout is call %d of %d, want the last one", logout, len(fake.calls))
	}
	for i, c := range fake.calls {
		if strings.Contains(strings.Join(c.args, " "), password) {
			t.Fatalf("call[%d] carries the password in its argv: %v", i, c.args)
		}
	}
	if strings.Contains(result.Log, password) {
		t.Error("the build log carries the registry password")
	}
	// The log has to end after the logout, not at the return that preceded
	// it: a log showing a login and no logout reads as a credential left
	// behind on the host.
	if !strings.Contains(result.Log, "docker logout registry.example.com") {
		t.Errorf("the build log is %q, want the logout in it", result.Log)
	}
}

func TestBuildPushesToTheRegistry(t *testing.T) {
	const appID = "a1b2c3d4"
	const password = "hunter2-hunter2"
	root := t.TempDir()
	dir := filepath.Join(root, appID)
	spec := buildSpec(model.KindDockerfile, model.DeploySource{})
	spec.Registry = &model.RegistryCredential{
		Server: "registry.example.com", Username: "acme", Password: password,
	}
	spec.ImageRepository = model.BuildImageRepository("registry.example.com", "acme", appID)
	tag := spec.ImageRepository + ":" + buildCommit

	fake := newFakeRunner()
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), buildCommit+"\n", nil)
	fake.respond(dockerKey("image", "inspect", "--format", "{{json .RepoDigests}}", tag),
		`["`+spec.ImageRepository+`@sha256:aa"]`, nil)

	d := New(fake, root)
	result, err := d.Build(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("Build() error = %v\n%s", err, result.Log)
	}
	if result.Commit != buildCommit {
		t.Errorf("commit = %q, want %q", result.Commit, buildCommit)
	}
	want := map[string]string{"web": spec.ImageRepository + "@sha256:aa"}
	if !equalImageSet(result.ImageSet, want) {
		t.Errorf("image set = %v, want %v", result.ImageSet, want)
	}

	assertCalls(t, fake.calls, []wantCall{
		{"docker", []string{"login", "registry.example.com", "--username", "acme", "--password-stdin"}},
		{"git", []string{"clone", "--depth", "1", "--branch", "main", spec.Source.URL, dir}},
		{"git", []string{"-C", dir, "rev-parse", "HEAD"}},
		{"docker", []string{"build", "-t", tag, "-f", filepath.Join(dir, "Dockerfile"), dir}},
		{"docker", []string{"push", tag}},
		{"docker", []string{"image", "inspect", "--format", "{{json .RepoDigests}}", tag}},
		{"docker", []string{"logout", "registry.example.com"}},
	})
	// A build host builds and pushes and brings nothing up: the hosts that
	// run the application are a separate command to separate machines.
	for _, c := range fake.calls {
		if c.name == "docker" && len(c.args) > 0 && c.args[0] == "compose" {
			t.Fatalf("a build ran compose: %v", c.args)
		}
	}
	if strings.Contains(result.Log, password) {
		t.Error("the build log carries the registry password")
	}
	if !strings.Contains(result.Log, "docker logout registry.example.com") {
		t.Errorf("the build log is %q, want the logout in it", result.Log)
	}
}

func TestBuildRefusals(t *testing.T) {
	root := t.TempDir()
	registry := &model.RegistryCredential{Server: "registry.example.com", Username: "acme", Password: "hunter2-x"}
	repository := model.BuildImageRepository("registry.example.com", "acme", "a1b2c3d4")

	for _, tc := range []struct {
		name string
		spec func() model.DeploySpec
		want string
	}{
		{
			name: "no registry to push to",
			spec: func() model.DeploySpec {
				spec := buildSpec(model.KindDockerfile, model.DeploySource{})
				spec.ImageRepository = repository
				return spec
			},
			want: "registry",
		},
		{
			name: "a kind a build host does not build",
			spec: func() model.DeploySpec {
				spec := buildSpec(model.KindCompose, model.DeploySource{})
				spec.Registry, spec.ImageRepository = registry, repository
				return spec
			},
			want: "build host",
		},
		{
			name: "a dockerfile that climbs out of the checkout",
			spec: func() model.DeploySpec {
				spec := buildSpec(model.KindDockerfile, model.DeploySource{Dockerfile: "../etc/Dockerfile"})
				spec.Registry, spec.ImageRepository = registry, repository
				return spec
			},
			want: "not a path inside the repository",
		},
		{
			name: "a builder that is not an image",
			spec: func() model.DeploySpec {
				spec := buildSpec(model.KindBuildpack, model.DeploySource{Builder: "--privileged"})
				spec.Registry, spec.ImageRepository = registry, repository
				return spec
			},
			want: "image reference",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeRunner()
			d := New(fake, root)
			_, err := d.Build(context.Background(), tc.spec(), nil)
			if err == nil {
				t.Fatal("Build() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
			if containsClone(fake.calls) {
				t.Error("a refused build cloned the repository")
			}
		})
	}
}

func TestDeployRefusesAStaticBuildDirectoryOutsideTheContext(t *testing.T) {
	const appID = "a1b2c3d4"
	root := t.TempDir()
	dir := filepath.Join(root, appID)
	spec := buildSpec(model.KindStatic, model.DeploySource{Context: "site", BuildDir: "other/dist"})

	fake := newFakeRunner()
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), buildCommit+"\n", nil)
	d := New(fake, root)
	_, err := d.Deploy(context.Background(), spec, nil)
	if err == nil {
		t.Fatal("Deploy() error = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "build context") {
		t.Errorf("error = %q, want it to mention the build context", err)
	}
}
