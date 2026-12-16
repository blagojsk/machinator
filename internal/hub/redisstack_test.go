package hub

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// dockerOutput runs docker and returns its combined output, failing the test when it fails.
func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args[:min(2, len(args))], " "), err, out)
	}
	return string(out)
}

// startedWith is the command a container was created with, as `docker inspect` and `docker ps --no-trunc` show it.
// redis-server rewrites its own process title once it is up, so `docker top` shows no password even for the old
// stack: this is where a password on the command line is visible.
func startedWith(t *testing.T, container string) string {
	t.Helper()
	return dockerOutput(t, "inspect", "--format", "{{.Path}} {{json .Args}} {{json .Config.Cmd}}", container)
}

// redisUser is the user redis-server runs as inside container, as `ps` there names it.
func redisUser(t *testing.T, container string) string {
	t.Helper()
	for _, line := range strings.Split(dockerOutput(t, "exec", container, "ps", "-o", "user,args"), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && strings.HasPrefix(fields[1], "redis-server") {
			return fields[0]
		}
	}
	t.Fatalf("no redis-server process in %s", container)
	return ""
}

// TestRedisStackStartsWithoutThePasswordOnItsCommandLine is the test F33 asked for: the compose file of a managed
// Redis database, brought up by compose on the image the model names, runs the server as the image's own user,
// refuses a client with no password, accepts one with it, and shows the password in no process's arguments.
func TestRedisStackStartsWithoutThePasswordOnItsCommandLine(t *testing.T) {
	const password = "sentinel-redis-stack-password-0042 #x"
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(raw)
	db := model.Database{ID: id, Name: "orders", Engine: model.EngineRedis, Version: model.EngineRedis.DefaultVersion()}
	container := model.DatabaseContainer(id)
	project := "machinator-argvtest-" + id

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(mustCompose(t, db)), 0o644); err != nil {
		t.Fatal(err)
	}
	env := passwordVariable + `="` + password + `"` + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline := "machinator-argvtest-plain-" + id
	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "-p", project, "-f", filepath.Join(dir, "compose.yml"), "down", "-v").Run()
		_ = exec.Command("docker", "rm", "-fv", baseline).Run()
	})

	dockerOutput(t, "compose", "-p", project, "-f", filepath.Join(dir, "compose.yml"), "up", "-d")
	dockerOutput(t, "run", "-d", "--name", baseline, model.EngineRedis.Image(db.Version))

	deadline := time.Now().Add(20 * time.Second)
	for {
		out, err := exec.Command("docker", "exec", "-e", "REDISCLI_AUTH="+password, container, "redis-cli", "PING").CombinedOutput()
		if err == nil && strings.TrimSpace(string(out)) == "PONG" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never answered with the password: %s", out)
		}
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(5 * time.Second)

	if state := strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{.State.Running}}", container)); state != "true" {
		t.Fatalf("the container is not running after five seconds: %s", state)
	}
	if out := dockerOutput(t, "exec", container, "redis-cli", "PING"); !strings.Contains(out, "NOAUTH") {
		t.Errorf("PING without a password answered %q, want a refusal", out)
	}
	if out := dockerOutput(t, "exec", "-e", "REDISCLI_AUTH="+password, container, "redis-cli", "PING"); strings.TrimSpace(out) != "PONG" {
		t.Errorf("PING with the password answered %q", out)
	}
	for _, view := range []string{
		startedWith(t, container),
		dockerOutput(t, "top", container),
		dockerOutput(t, "exec", container, "ps", "-o", "user,args"),
	} {
		if strings.Contains(view, "sentinel-redis-stack-password") {
			t.Error("a process of the container has the password among its arguments")
		}
	}
	if got, want := redisUser(t, container), redisUser(t, baseline); got != want {
		t.Errorf("redis-server runs as %q, the unmodified image runs it as %q", got, want)
	}
}
