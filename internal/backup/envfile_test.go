package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

func TestWriteEnvFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		lines   []string
		want    string
		wantErr bool
	}{
		{name: "one line", lines: []string{"A=b"}, want: "A=b\n"},
		{name: "a space and a hash stay literal", lines: []string{"A=p w #x", "B=2"}, want: "A=p w #x\nB=2\n"},
		{name: "a newline is refused", lines: []string{"A=x\nB=y"}, wantErr: true},
		{name: "a carriage return is refused", lines: []string{"A=x\rB=y"}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path, remove, err := writeEnvFile(root, tc.lines)
			if tc.wantErr {
				if err == nil {
					t.Fatal("writeEnvFile accepted a value it cannot carry")
				}
				return
			}
			if err != nil {
				t.Fatalf("writeEnvFile: %v", err)
			}
			got, _ := os.ReadFile(path)
			if string(got) != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
			info, _ := os.Stat(path)
			if info.Mode().Perm() != 0o600 {
				t.Errorf("file mode = %v, want 0600", info.Mode().Perm())
			}
			dir, _ := os.Stat(filepath.Dir(path))
			if dir.Mode().Perm() != 0o700 {
				t.Errorf("directory mode = %v, want 0700", dir.Mode().Perm())
			}
			remove()
			if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
				t.Errorf("the directory is still there after remove: %v", err)
			}
		})
	}
}

func TestEveryCommandGetsAnEnvFileThatIsGoneAfterwards(t *testing.T) {
	t.Parallel()
	for _, engine := range model.DatabaseEngines {
		for _, fail := range []bool{false, true} {
			name := string(engine) + " succeeding"
			if fail {
				name = string(engine) + " failing"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				store, storage, httpClient := newObjectStore(t)
				spec := testSpec(engine, storage)
				store.put(spec.Key, gzipped(t, "a dump"))
				seen := map[string]string{}
				runner := &fakeRunner{respond: func(_ string, args []string) (string, string, error) {
					for i, a := range args {
						if a == "--env-file" {
							body, err := os.ReadFile(args[i+1])
							if err != nil {
								t.Errorf("the env-file is not readable while the command runs: %v", err)
							}
							seen[strings.Join(args, " ")] = string(body)
						}
					}
					if fail && len(args) > 2 && args[0] == "exec" {
						return "", "boom", errors.New("exit status 1")
					}
					return "", "", nil
				}}
				b := newTestBackuper(t, runner, httpClient)
				_, _ = b.Backup(context.Background(), spec)
				_, _ = b.Restore(context.Background(), spec)
				if len(seen) == 0 {
					t.Fatal("no command was given an env-file")
				}
				for _, body := range seen {
					if !strings.Contains(body, spec.Password) {
						t.Errorf("an env-file does not hold the password: %q", body)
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

func TestNewClearsEnvFilesAKilledRunLeft(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	left := filepath.Join(root, envDirPrefix+"killed")
	spool := filepath.Join(root, "run-other")
	for _, dir := range []string{left, spool} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(left, "env"), []byte("A=b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	New(&fakeRunner{}, nil, root)
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the leftover env-file directory is still there: %v", err)
	}
	if _, err := os.Stat(spool); err != nil {
		t.Errorf("a directory that is not an env-file's was removed: %v", err)
	}
}

func TestCommandsPerEngine(t *testing.T) {
	t.Parallel()
	const f = "/env/f"
	c := "machinator-db-0a1b2c3d"
	scratch := model.VerifyContainer("0a1b2c3d")
	script := model.RedisStartScript()
	tests := []struct {
		name  string
		build func(spec model.BackupSpec) (string, []string)
		want  map[model.DatabaseEngine]string
	}{
		{
			name:  "restore",
			build: func(s model.BackupSpec) (string, []string) { return restoreCommand(s, c, f) },
			want: map[model.DatabaseEngine]string{
				model.EnginePostgreSQL: "docker exec -i --env-file " + f + " " + c +
					" pg_restore --clean --if-exists --no-owner --username orders --dbname orders",
				model.EngineMySQL:   "docker exec -i --env-file " + f + " " + c + " mysql --user root",
				model.EngineMariaDB: "docker exec -i --env-file " + f + " " + c + " mariadb --user root",
			},
		},
		{
			name:  "ready",
			build: func(s model.BackupSpec) (string, []string) { return readyCommand(s, c, f) },
			want: map[model.DatabaseEngine]string{
				model.EnginePostgreSQL: "docker exec --env-file " + f + " " + c + " pg_isready --username orders --dbname orders",
				model.EngineMySQL:      "docker exec --env-file " + f + " " + c + " mysql --user root --protocol tcp --host 127.0.0.1 --execute SELECT 1",
				model.EngineMariaDB:    "docker exec --env-file " + f + " " + c + " mariadb --user root --protocol tcp --host 127.0.0.1 --execute SELECT 1",
				model.EngineRedis:      "docker exec --env-file " + f + " " + c + " redis-cli --no-auth-warning PING",
			},
		},
		{
			name:  "check",
			build: func(s model.BackupSpec) (string, []string) { return checkCommand(s, c, f) },
			want: map[model.DatabaseEngine]string{
				model.EnginePostgreSQL: "docker exec --env-file " + f + " " + c +
					" psql --username orders --dbname orders --tuples-only --no-align --command SELECT count(*) FROM pg_tables",
				model.EngineMySQL: "docker exec --env-file " + f + " " + c +
					" mysql --user root --database orders --execute SHOW TABLES",
				model.EngineMariaDB: "docker exec --env-file " + f + " " + c +
					" mariadb --user root --database orders --execute SHOW TABLES",
				model.EngineRedis: "docker exec --env-file " + f + " " + c + " redis-cli --no-auth-warning DBSIZE",
			},
		},
		{
			name:  "create",
			build: func(s model.BackupSpec) (string, []string) { return createCommand(s, scratch, f) },
			want: map[model.DatabaseEngine]string{
				model.EnginePostgreSQL: "docker run --detach --name " + scratch + " --env-file " + f + " postgres:18-alpine",
				model.EngineMySQL:      "docker run --detach --name " + scratch + " --env-file " + f + " mysql:18-alpine",
				model.EngineMariaDB:    "docker run --detach --name " + scratch + " --env-file " + f + " mariadb:18-alpine",
				model.EngineRedis: "docker create --name " + scratch + " --env-file " + f + " redis:18-alpine sh -c " +
					script,
			},
		},
		{
			name:  "save off",
			build: func(s model.BackupSpec) (string, []string) { return saveOffCommand(s, c, f) },
			want: map[model.DatabaseEngine]string{
				model.EngineRedis: "docker exec --env-file " + f + " " + c + " redis-cli --no-auth-warning CONFIG SET save ",
			},
		},
		{
			name:  "save",
			build: func(s model.BackupSpec) (string, []string) { return saveCommand(s, c, f) },
			want: map[model.DatabaseEngine]string{
				model.EngineRedis: "docker exec --env-file " + f + " " + c + " redis-cli --no-auth-warning SAVE",
			},
		},
	}
	for _, tc := range tests {
		for engine, want := range tc.want {
			t.Run(tc.name+" "+string(engine), func(t *testing.T) {
				t.Parallel()
				spec := testSpec(engine, model.BackupStorage{})
				name, args := tc.build(spec)
				if got := name + " " + strings.Join(args, " "); got != want {
					t.Errorf("\n got %s\nwant %s", got, want)
				}
			})
		}
	}
}

func TestBackupRefusesAPasswordItCannotCarry(t *testing.T) {
	t.Parallel()
	_, storage, httpClient := newObjectStore(t)
	tests := []struct {
		name     string
		engine   model.DatabaseEngine
		password string
	}{
		{"redis with a quote", model.EngineRedis, `pa"ss`},
		{"redis with a backslash", model.EngineRedis, `pa\ss`},
		{"redis with a newline", model.EngineRedis, "pa\nss"},
		{"postgresql with a newline", model.EnginePostgreSQL, "pa\nss"},
		{"mysql with a carriage return", model.EngineMySQL, "pa\rss"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := testSpec(tc.engine, storage)
			spec.Password = tc.password
			runner := &fakeRunner{}
			if _, err := newTestBackuper(t, runner, httpClient).Backup(context.Background(), spec); err == nil {
				t.Fatal("Backup accepted a password it cannot carry")
			}
			if calls := runner.invocations(); len(calls) > 0 {
				t.Errorf("something ran before the password was refused: %v", calls)
			}
		})
	}
}

func TestBackupAcceptsAPasswordWithASpaceAndAHash(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EngineRedis, storage)
	spec.Password = "a pass #word"
	store.put(spec.Key, gzipped(t, "a dump"))
	runner := &fakeRunner{}
	if res, err := newTestBackuper(t, runner, httpClient).Restore(context.Background(), spec); err != nil {
		t.Fatalf("Restore: %v\n%s", err, res.Log)
	}
}

func TestSave(t *testing.T) {
	t.Parallel()
	_, storage, httpClient := newObjectStore(t)
	tests := []struct {
		name    string
		engine  model.DatabaseEngine
		reply   string
		runErr  error
		wantErr bool
		wantRun bool
	}{
		{name: "redis answers OK", engine: model.EngineRedis, reply: "OK\n", wantRun: true},
		{name: "redis answers an error", engine: model.EngineRedis, reply: "ERR Background save already in progress\n",
			wantErr: true, wantRun: true},
		{name: "the command fails", engine: model.EngineRedis, runErr: errors.New("exit status 1"), wantErr: true, wantRun: true},
		{name: "not redis", engine: model.EnginePostgreSQL, wantErr: true},
		{name: "not redis, but mariadb", engine: model.EngineMariaDB, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &fakeRunner{respond: func(_ string, _ []string) (string, string, error) {
				return tc.reply, "", tc.runErr
			}}
			_, err := newTestBackuper(t, runner, httpClient).Save(context.Background(), testSpec(tc.engine, storage))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Save error = %v, want error %v", err, tc.wantErr)
			}
			if ran := len(runner.invocations()) > 0; ran != tc.wantRun {
				t.Errorf("a command ran = %v, want %v", ran, tc.wantRun)
			}
		})
	}
}

// TestEveryBuilderNamesItsPrograms walks the whole vocabulary: MariaDB is never driven by MySQL's programs nor MySQL
// by MariaDB's, and an engine outside the table yields no program from any builder.
func TestEveryBuilderNamesItsPrograms(t *testing.T) {
	t.Parallel()
	const f = "/env/f"
	c := "machinator-db-0a1b2c3d"
	builders := map[string]func(model.BackupSpec) (string, []string){
		"dump":    func(s model.BackupSpec) (string, []string) { return dumpCommand(s, c, f) },
		"restore": func(s model.BackupSpec) (string, []string) { return restoreCommand(s, c, f) },
		"ready":   func(s model.BackupSpec) (string, []string) { return readyCommand(s, c, f) },
		"check":   func(s model.BackupSpec) (string, []string) { return checkCommand(s, c, f) },
		"create":  func(s model.BackupSpec) (string, []string) { return createCommand(s, "machinator-verify-0a1b2c3d", f) },
	}
	mysqlNames := []string{"mysqldump", "mysql ", "mysqladmin"}
	for name, build := range builders {
		for _, engine := range model.DatabaseEngines {
			t.Run(name+" "+string(engine), func(t *testing.T) {
				t.Parallel()
				prog, args := build(testSpec(engine, model.BackupStorage{}))
				if name == "restore" && engine == model.EngineRedis {
					if prog != "" {
						t.Errorf("redis is restored by copying a file, got %q", prog)
					}
					return
				}
				if prog == "" {
					t.Fatalf("no program for %s", engine)
				}
				line := " " + strings.Join(args, " ") + " "
				switch engine {
				case model.EngineMariaDB:
					for _, bad := range mysqlNames {
						if name != "create" && strings.Contains(line, " "+bad) {
							t.Errorf("mariadb %s uses %q: %s", name, bad, line)
						}
					}
				case model.EngineMySQL:
					if strings.Contains(line, "mariadb-") || strings.Contains(line, " mariadb ") {
						t.Errorf("mysql %s uses a mariadb program: %s", name, line)
					}
				}
			})
		}
		t.Run(name+" outside the table", func(t *testing.T) {
			t.Parallel()
			if prog, args := build(testSpec("mongodb", model.BackupStorage{})); prog != "" || args != nil {
				t.Errorf("an engine outside the table got %q %v", prog, args)
			}
		})
	}
	spec := testSpec("mongodb", model.BackupStorage{})
	if env := clientEnv(spec); env != nil {
		t.Errorf("clientEnv = %v for an engine outside the table", env)
	}
	if env := scratchEnv(spec); env != nil {
		t.Errorf("scratchEnv = %v for an engine outside the table", env)
	}
	if env := readyEnv(spec); env != nil {
		t.Errorf("readyEnv = %v for an engine outside the table", env)
	}
}

func TestAStepWithNoCommandFailsBeforeTheRunner(t *testing.T) {
	t.Parallel()
	b := newTestBackuper(t, &fakeRunner{}, nil)
	err := b.stepEnv(context.Background(), &runLog{}, "mongodb", nil, nil, nil,
		func(string) (string, []string) { return "", nil })
	if err == nil || !strings.Contains(err.Error(), "backup: no command for engine mongodb") {
		t.Errorf("stepEnv = %v, want the no-command error", err)
	}
}
