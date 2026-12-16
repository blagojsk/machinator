package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/backup"
	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

// oldRedisCompose is the compose file the release before this one wrote for a Redis database: the password on the
// server's command line.
func oldRedisCompose(t *testing.T, db model.Database) string {
	text := mustCompose(t, db)
	start := strings.Index(text, "    environment:\n")
	end := strings.Index(text, "    volumes:\n")
	old := "    command: [\"redis-server\", \"--requirepass\", \"${" + passwordVariable + "}\", \"--dir\", \"/data\", " +
		"\"--dbfilename\", \"dump.rdb\"]\n"
	return text[:start] + old + text[end:]
}

// TestReapplyAgainstRealContainers brings a Redis stack up from the old compose text, writes a key, and re-applies
// it as the hub does: the agent's own save, then compose up with this release's text. The key must be read back from
// the same volume with no password in the new process's arguments. The kill rows stop the old container with no
// shutdown save, so what is kept is kept by the save; the row with no save shows the test can see the key lost.
func TestReapplyAgainstRealContainers(t *testing.T) {
	const password = "sentinel-reapply-password-0042"
	tests := []struct {
		name     string
		save     bool
		kill     bool
		wantKept bool
	}{
		{name: "a clean stop after the save", save: true, wantKept: true},
		{name: "the old container killed after the save", save: true, kill: true, wantKept: true},
		{name: "the old container killed with no save", kill: true, wantKept: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := make([]byte, 4)
			if _, err := rand.Read(raw); err != nil {
				t.Fatal(err)
			}
			id := hex.EncodeToString(raw)
			db := model.Database{ID: id, Name: "orders", Engine: model.EngineRedis, Version: model.EngineRedis.DefaultVersion()}
			container := model.DatabaseContainer(id)
			project := "machinator-reapplytest-" + id
			dir := t.TempDir()
			composeFile := filepath.Join(dir, "compose.yml")
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(passwordVariable+"="+password+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			compose := func(text string) {
				t.Helper()
				if err := os.WriteFile(composeFile, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
				dockerOutput(t, "compose", "-p", project, "-f", composeFile, "up", "-d")
			}
			t.Cleanup(func() { _ = exec.Command("docker", "compose", "-p", project, "-f", composeFile, "down", "-v").Run() })
			redis := func(args ...string) string {
				t.Helper()
				return strings.TrimSpace(dockerOutput(t,
					append([]string{"exec", "-e", "REDISCLI_AUTH=" + password, container, "redis-cli"}, args...)...))
			}
			ready := func() {
				t.Helper()
				deadline := time.Now().Add(30 * time.Second)
				for {
					out, err := exec.Command("docker", "exec", "-e", "REDISCLI_AUTH="+password, container,
						"redis-cli", "PING").CombinedOutput()
					if err == nil && strings.TrimSpace(string(out)) == "PONG" {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("redis never answered: %s", out)
					}
					time.Sleep(200 * time.Millisecond)
				}
			}
			volume := func() string {
				return strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{range .Mounts}}{{.Name}}{{end}}", container))
			}

			compose(oldRedisCompose(t, db))
			ready()
			if !strings.Contains(startedWith(t, container), password) {
				t.Fatal("the old stack was not started with the password on its command line, so the test starts from nothing")
			}
			if out := redis("SET", "kept", "yes"); out != "OK" {
				t.Fatalf("SET answered %q", out)
			}
			before := volume()

			if tc.save {
				b := backup.New(collect.ExecRunner{}, nil, t.TempDir())
				res, err := b.Save(context.Background(), model.BackupSpec{
					DatabaseID: id, Engine: db.Engine, Version: db.Version, Container: container, Name: db.Name, Password: password,
				})
				if err != nil {
					t.Fatalf("Save: %v\n%s", err, res.Log)
				}
			}
			if tc.kill {
				dockerOutput(t, "kill", container)
			}

			compose(mustCompose(t, db))
			ready()
			if got := redis("GET", "kept"); (got == "yes") != tc.wantKept {
				t.Errorf("GET kept = %q, want kept = %v", got, tc.wantKept)
			}
			if after := volume(); after != before {
				t.Errorf("the data volume changed from %q to %q", before, after)
			}
			if strings.Contains(startedWith(t, container), password) {
				t.Error("the re-applied stack was still started with the password on its command line")
			}
			if strings.Contains(dockerOutput(t, "top", container), password) {
				t.Error("the re-applied stack shows the password in its process list")
			}
		})
	}
}
