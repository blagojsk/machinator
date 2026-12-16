package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

func dockerRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, out)
	}
	return string(out)
}

// sqlClient runs one statement in the database's own container with the engine's own client, the password handed
// over through an env-file as the executor does, and returns what it printed.
func sqlClient(t *testing.T, spec model.BackupSpec, statement string) string {
	t.Helper()
	envFile := filepath.Join(t.TempDir(), "client")
	if err := os.WriteFile(envFile, []byte(strings.Join(clientEnv(spec), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := "mysql"
	if spec.Engine == model.EngineMariaDB {
		client = "mariadb"
	}
	out := dockerRun(t, "exec", "--env-file", envFile, spec.Container, client, "--user", "root",
		"--database", spec.Name, "--batch", "--skip-column-names", "--execute", statement)
	return strings.TrimSpace(out)
}

// TestBackupVerifyAndRestoreAgainstRealContainers runs the three operations through collect.ExecRunner against a
// real database of each engine, with a generated password and with one holding a space and a hash.
func TestBackupVerifyAndRestoreAgainstRealContainers(t *testing.T) {
	passwords := map[string]string{"generated": "", "a space and a hash": "pa ss #word"}
	for _, engine := range model.DatabaseEngines {
		for label, password := range passwords {
			t.Run(string(engine)+" with "+label, func(t *testing.T) {
				t.Parallel()
				raw := make([]byte, 4)
				if _, err := rand.Read(raw); err != nil {
					t.Fatal(err)
				}
				id := hex.EncodeToString(raw)
				if password == "" {
					password = hex.EncodeToString(raw) + hex.EncodeToString(raw) + hex.EncodeToString(raw)
				}
				container := model.DatabaseContainer(id)
				t.Cleanup(func() {
					_ = exec.Command("docker", "rm", "-fv", container).Run()
					_ = exec.Command("docker", "rm", "-fv", model.VerifyContainer(id)).Run()
				})

				envFile := filepath.Join(t.TempDir(), "env")
				spec := model.BackupSpec{
					DatabaseID: id, Engine: engine, Version: engine.DefaultVersion(), Container: container,
					Name: "orders", Password: password, Key: "machinator/0/" + id + "/dump.gz",
				}
				if err := os.WriteFile(envFile, []byte(strings.Join(scratchEnv(spec), "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				_, args := createCommand(spec, container, envFile)
				if engine == model.EngineRedis {
					args = append([]string{"run", "--detach"}, args[1:]...)
				}
				dockerRun(t, args...)

				store, storage, httpClient := newObjectStore(t)
				spec.Storage = storage
				b := New(collect.ExecRunner{}, httpClient, t.TempDir())
				ctx := context.Background()
				sql := engine == model.EngineMySQL || engine == model.EngineMariaDB
				if sql {
					if err := b.waitReady(ctx, &runLog{}, spec, container); err != nil {
						t.Fatalf("the database never answered: %v", err)
					}
					sqlClient(t, spec, "CREATE TABLE kept (id INT PRIMARY KEY, label VARCHAR(20))")
					sqlClient(t, spec, "INSERT INTO kept VALUES (1, 'original')")
				}
				if res, err := b.Backup(ctx, spec); err != nil {
					t.Fatalf("Backup: %v\n%s", err, res.Log)
				}
				if _, ok := store.object(spec.Key); !ok {
					t.Fatal("no object was written")
				}
				verify := spec
				verify.Verify = true
				if res, err := b.Restore(ctx, verify); err != nil {
					t.Fatalf("verification: %v\n%s", err, res.Log)
				}
				if sql {
					sqlClient(t, spec, "UPDATE kept SET label = 'changed' WHERE id = 1")
				}
				if res, err := b.Restore(ctx, spec); err != nil {
					t.Fatalf("Restore: %v\n%s", err, res.Log)
				}
				if sql {
					if got := sqlClient(t, spec, "SELECT label FROM kept WHERE id = 1"); got != "original" {
						t.Errorf("after the restore the row reads %q, want the one the backup held", got)
					}
				}
				if engine == model.EngineRedis {
					if res, err := b.Save(ctx, spec); err != nil {
						t.Fatalf("Save: %v\n%s", err, res.Log)
					}
				}
				leftovers, _ := filepath.Glob(filepath.Join(b.root, envDirPrefix+"*"))
				if len(leftovers) != 0 {
					t.Errorf("env-file directories left behind: %v", leftovers)
				}
			})
		}
	}
}
