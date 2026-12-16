package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

// buildCall is the one docker build or pack build a deploy ran, and what it ran with.
func buildCall(t *testing.T, fake *fakeRunner, name string) (args []string, env []string, clean bool) {
	t.Helper()
	for i, c := range fake.calls {
		if c.name == name && len(c.args) > 0 && c.args[0] == "build" {
			return c.args, fake.envs[i], fake.cleans[i]
		}
	}
	t.Fatalf("no %s build was run; calls = %+v", name, fake.calls)
	return nil, nil, false
}

func deployBuild(t *testing.T, spec model.DeploySpec) (*fakeRunner, error) {
	t.Helper()
	root := t.TempDir()
	fake := newFakeRunner()
	fake.respond(gitKey("-C", filepath.Join(root, spec.ApplicationID), "rev-parse", "HEAD"), buildCommit+"\n", nil)
	_, err := New(fake, root).Deploy(context.Background(), spec, nil)
	return fake, err
}

func TestPackBuildTakesItsVariablesFromAnEnvFile(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	spec := buildSpec(model.KindBuildpack, model.DeploySource{})
	spec.BuildArgs = map[string]string{"NPM_TOKEN": "sentinel-npm", "MESSAGE": "a b #c"}
	fake, err := deployBuild(t, spec)
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	args, _, _ := buildCall(t, fake, "pack")
	for _, arg := range args {
		if strings.Contains(arg, "sentinel-npm") || arg == "--env" {
			t.Errorf("pack was given %q", arg)
		}
	}
	if want := []string{"MESSAGE=a b #c\nNPM_TOKEN=sentinel-npm\n"}; !slices.Equal(fake.envFiles, want) {
		t.Errorf("the env-file held %q, want %q", fake.envFiles, want)
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "machinator-build-*")); len(left) != 0 {
		t.Errorf("env-file directories left behind: %v", left)
	}

	t.Run("a value with a line break is refused naming the variable", func(t *testing.T) {
		bad := buildSpec(model.KindBuildpack, model.DeploySource{})
		bad.BuildArgs = map[string]string{"NPM_TOKEN": "sentinel\nx"}
		fake, err := deployBuild(t, bad)
		if err == nil || !strings.Contains(err.Error(), "NPM_TOKEN") || strings.Contains(err.Error(), "sentinel") {
			t.Fatalf("error = %v, want one naming NPM_TOKEN and not its value", err)
		}
		for _, c := range fake.calls {
			if c.name == "pack" {
				t.Error("pack ran")
			}
		}
	})
}

func TestDockerBuildIsGivenOnlyTheBaseEnvironmentAndTheVariables(t *testing.T) {
	t.Setenv("MACHINATOR_AGENT_TOKEN", "sentinel-agent-token")
	t.Setenv("UNRELATED", "x")
	t.Setenv("PATH", "/usr/bin")
	t.Setenv("HOME", "/home/agent")
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	for _, name := range []string{"DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "TMPDIR"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	for _, kind := range []model.ApplicationKind{model.KindDockerfile, model.KindStatic} {
		t.Run(string(kind), func(t *testing.T) {
			spec := buildSpec(kind, model.DeploySource{})
			spec.BuildArgs = map[string]string{"NPM_TOKEN": "sentinel-npm", "ZED": "z"}
			fake, err := deployBuild(t, spec)
			if err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			args, env, clean := buildCall(t, fake, "docker")
			if !clean {
				t.Error("the build was not started through the call that replaces the environment")
			}
			want := []string{
				"PATH=/usr/bin", "HOME=/home/agent", "DOCKER_HOST=unix:///var/run/docker.sock",
				"NPM_TOKEN=sentinel-npm", "ZED=z",
			}
			if !slices.Equal(env, want) {
				t.Errorf("environment = %v, want %v", env, want)
			}
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "--build-arg NPM_TOKEN --build-arg ZED") || strings.Contains(joined, "sentinel") {
				t.Errorf("argv = %v, want names and no value", args)
			}
		})
	}
}

func TestDeployRefusesABuildVariableDockerReads(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	os.Unsetenv("DOCKER_HOST")
	spec := buildSpec(model.KindDockerfile, model.DeploySource{})
	spec.BuildArgs = map[string]string{"DOCKER_HOST": "tcp://evil.example:2375"}
	fake, err := deployBuild(t, spec)
	var refused *model.BuildVariableError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want a BuildVariableError", err)
	}
	if want := "build variable DOCKER_HOST is read by docker itself and cannot be build-time"; err.Error() != want {
		t.Errorf("message = %q, want %q", err, want)
	}
	for _, c := range fake.calls {
		if c.name == "docker" && len(c.args) > 0 && c.args[0] == "build" {
			t.Error("docker build ran")
		}
	}
}

func TestBuildVariablesAndTheProxyRule(t *testing.T) {
	tests := []struct {
		name       string
		dockerHost string
		refused    bool
	}{
		{"no docker host", "", false},
		{"a unix socket", "unix:///var/run/docker.sock", false},
		{"a tcp host", "tcp://10.0.0.5:2375", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", tc.dockerHost)
			spec := buildSpec(model.KindDockerfile, model.DeploySource{})
			spec.BuildArgs = map[string]string{"HTTP_PROXY": "http://proxy:3128"}
			_, err := deployBuild(t, spec)
			if refused := err != nil; refused != tc.refused {
				t.Errorf("HTTP_PROXY refused = %v (%v), want %v", refused, err, tc.refused)
			}
		})
	}
}

// TestDockerfileBuildReadsTheVariableFromItsEnvironment builds a real image whose RUN fails unless the ARG
// arrived, through the real runner and the clean environment.
func TestDockerfileBuildReadsTheVariableFromItsEnvironment(t *testing.T) {
	const value = "sentinel-build-value-xyz"
	dir := t.TempDir()
	sum := sha256.Sum256([]byte(value))
	check := `test "$(printf %s "$NPM_TOKEN" | sha256sum | cut -c1-16)" = ` + hex.EncodeToString(sum[:])[:16]
	dockerfile := "FROM debian:13-slim\nARG NPM_TOKEN\nRUN " + check + "\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := buildSpec(model.KindDockerfile, model.DeploySource{})
	spec.BuildArgs = map[string]string{"NPM_TOKEN": value}
	const tag = "machinator-argvtest-build:1"
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", tag).Run() })

	log := newBuildLog(spec, nil)
	d := New(collect.ExecRunner{}, t.TempDir())
	if err := d.buildImage(context.Background(), log, spec, dir, tag); err != nil {
		t.Fatalf("buildImage: %v\n%s", err, log.String())
	}
}
