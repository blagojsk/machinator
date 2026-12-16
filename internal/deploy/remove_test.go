package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// scriptRunner records every call and answers each from a script keyed by what it is.
type scriptRunner struct {
	mu      sync.Mutex
	calls   []string
	exists  func(dir string) bool // consulted when a listing runs, to see the directory is still there
	answer  func(call []string) (string, error)
	dirSeen []bool
}

func (r *scriptRunner) RunEnv(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	call := append([]string{name}, args...)
	r.calls = append(r.calls, strings.Join(call, " "))
	if r.exists != nil && len(args) > 0 && (args[0] == "ps" || (args[0] == "volume" && args[1] == "ls")) {
		r.dirSeen = append(r.dirSeen, r.exists(""))
	}
	out, err := r.answer(call)
	return []byte(out), err
}

func (r *scriptRunner) RunStdin(ctx context.Context, env []string, _ string, name string, args ...string) ([]byte, error) {
	return r.RunEnv(ctx, env, name, args...)
}

func (r *scriptRunner) RunClean(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	return r.RunEnv(ctx, env, name, args...)
}

const removeID = "0a1b2c3d"

func databaseCompose(id string) string {
	return "services:\n  db:\n    container_name: \"machinator-db-" + id + "\"\n"
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	return err == nil
}

func TestRemoveDatabase(t *testing.T) {
	container, volume := "machinator-db-"+removeID, "machinator-db-"+removeID+"-data"
	psCall := "docker ps --all --filter name=^" + container + "$ --format {{.Names}}"
	lsCall := "docker volume ls --filter name=" + volume + " --format {{.Name}}"
	rmCall := "docker rm --force --volumes " + container
	volCall := "docker volume rm --force " + volume
	project := "shop-production-db-" + removeID
	downCall := "docker compose -p " + project + " -f %s down --volumes --remove-orphans"

	empty := func([]string) (string, error) { return "", nil }
	failing := func(match string) func([]string) (string, error) {
		return func(call []string) (string, error) {
			if strings.Contains(strings.Join(call, " "), match) {
				return "", errors.New("exit status 1")
			}
			return "", nil
		}
	}

	tests := []struct {
		name      string
		dirs      map[string]string // directory name -> compose file text
		answer    func([]string) (string, error)
		id        string
		wantErr   string
		wantCalls func(root string) []string
		wantDirs  []string // directories that must still exist
		goneDirs  []string
	}{
		{
			name: "a deployed database: down, the by-name steps, the listings, then the directory",
			dirs: map[string]string{project: databaseCompose(removeID)},
			wantCalls: func(root string) []string {
				return []string{
					strings.Replace(downCall, "%s", filepath.Join(root, project, "compose.yml"), 1),
					rmCall, volCall, psCall, lsCall,
				}
			},
			goneDirs: []string{project},
		},
		{
			name:      "no directory: the by-name steps alone, and ok",
			wantCalls: func(string) []string { return []string{rmCall, volCall, psCall, lsCall} },
		},
		{
			name:      "a volume listing holding a longer name is not the volume",
			answer:    func(call []string) (string, error) { return answerIf(call, "volume ls", volume+"-old\n"), nil },
			wantCalls: func(string) []string { return []string{rmCall, volCall, psCall, lsCall} },
		},
		{
			name:      "a container listing that fails: an error, the directory stays",
			dirs:      map[string]string{project: databaseCompose(removeID)},
			answer:    failing("docker ps"),
			wantErr:   "listing of containers failed",
			wantDirs:  []string{project},
			wantCalls: nil,
		},
		{
			name:     "a volume listing that fails: an error, the directory stays",
			dirs:     map[string]string{project: databaseCompose(removeID)},
			answer:   failing("docker volume ls"),
			wantErr:  "listing of volumes failed",
			wantDirs: []string{project},
		},
		{
			name:     "a container still listed: an error naming it, the directory stays",
			dirs:     map[string]string{project: databaseCompose(removeID)},
			answer:   func(call []string) (string, error) { return answerIf(call, "docker ps", container+"\n"), nil },
			wantErr:  "still on the host: container " + container,
			wantDirs: []string{project},
		},
		{
			name:     "a volume still listed: an error naming it, the directory stays",
			dirs:     map[string]string{project: databaseCompose(removeID)},
			answer:   func(call []string) (string, error) { return answerIf(call, "volume ls", volume+"\n"), nil },
			wantErr:  "still on the host: volume " + volume,
			wantDirs: []string{project},
		},
		{
			name: "two directories: no compose, the by-name steps, neither removed, an error naming both",
			dirs: map[string]string{
				project:                        databaseCompose(removeID),
				"other-staging-db-" + removeID: databaseCompose(removeID),
			},
			wantErr:   "two directories",
			wantDirs:  []string{project, "other-staging-db-" + removeID},
			wantCalls: func(string) []string { return []string{rmCall, volCall, psCall, lsCall} },
		},
		{
			name:      "a directory whose compose file names another container is left alone",
			dirs:      map[string]string{project: databaseCompose("ffffffff")},
			wantDirs:  []string{project},
			wantCalls: func(string) []string { return []string{rmCall, volCall, psCall, lsCall} },
		},
		{
			name:   "a down that fails still runs the by-name steps and the listings",
			dirs:   map[string]string{project: databaseCompose(removeID)},
			answer: failing("compose"),
			wantCalls: func(root string) []string {
				return []string{
					strings.Replace(downCall, "%s", filepath.Join(root, project, "compose.yml"), 1),
					rmCall, volCall, psCall, lsCall,
				}
			},
			goneDirs: []string{project},
		},
		{
			name:    "an id that is not eight hex characters runs nothing",
			id:      "../../etc",
			wantErr: "is not a database id",
			wantCalls: func(string) []string {
				return nil
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, text := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(root, name), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, name, "compose.yml"), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			answer := tc.answer
			if answer == nil {
				answer = empty
			}
			r := &scriptRunner{answer: answer}
			if len(tc.dirs) == 1 {
				var only string
				for name := range tc.dirs {
					only = filepath.Join(root, name)
				}
				r.exists = func(string) bool { return exists(t, only) }
			}
			id := tc.id
			if id == "" {
				id = removeID
			}
			res, err := New(r, root).RemoveDatabase(context.Background(), id)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("RemoveDatabase: %v\n%s", err, res.Log)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
			}
			if tc.wantCalls != nil {
				want := tc.wantCalls(root)
				if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
					t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
				}
			}
			for _, name := range tc.wantDirs {
				if !exists(t, filepath.Join(root, name)) {
					t.Errorf("directory %s was removed", name)
				}
			}
			for _, name := range tc.goneDirs {
				if exists(t, filepath.Join(root, name)) {
					t.Errorf("directory %s is still there", name)
				}
			}
			for _, seen := range r.dirSeen {
				if !seen {
					t.Error("the directory was removed before the listings ran")
				}
			}
			for _, call := range r.calls {
				for _, forbidden := range []string{"prune", "--all-"} {
					if strings.Contains(call, forbidden) {
						t.Errorf("unexpected call %q", call)
					}
				}
			}
		})
	}
}

func answerIf(call []string, match, out string) string {
	if strings.Contains(strings.Join(call, " "), match) {
		return out
	}
	return ""
}

func TestRemove(t *testing.T) {
	spec := model.DeploySpec{ApplicationID: removeID, ApplicationName: "web-pr-7", Project: "shop",
		Environment: "preview", Kind: model.KindStatic}
	project := "shop-preview-web-pr-7-" + removeID
	downCall := "docker compose -p " + project + " down --volumes --remove-orphans"

	paths := func(root string) []string {
		return []string{
			filepath.Join(root, removeID),
			filepath.Join(root, project),
			filepath.Join(root, removeID+KeyFileSuffix),
			filepath.Join(root, removeID+StaticDockerfileSuffix),
		}
	}
	seed := func(t *testing.T, root string) {
		t.Helper()
		for _, p := range paths(root) {
			if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(p, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		other := filepath.Join(root, "other-"+removeID)
		if err := os.MkdirAll(other, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("it brings the project down by name and deletes the four paths and nothing else", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root)
		r := &scriptRunner{answer: func([]string) (string, error) { return "", nil }}
		res, err := New(r, root).Remove(context.Background(), spec)
		if err != nil {
			t.Fatalf("Remove: %v\n%s", err, res.Log)
		}
		if strings.Join(r.calls, "\n") != downCall {
			t.Errorf("calls = %v, want exactly %q", r.calls, downCall)
		}
		for _, p := range paths(root) {
			if exists(t, p) {
				t.Errorf("%s is still there", p)
			}
		}
		if !exists(t, filepath.Join(root, "other-"+removeID)) {
			t.Error("a directory that is none of the four was removed")
		}
	})

	t.Run("a project that is already gone is success", func(t *testing.T) {
		r := &scriptRunner{answer: func([]string) (string, error) { return "", nil }}
		if _, err := New(r, t.TempDir()).Remove(context.Background(), spec); err != nil {
			t.Errorf("Remove on an empty root = %v", err)
		}
	})

	t.Run("a down that fails leaves the checkout for the next attempt", func(t *testing.T) {
		root := t.TempDir()
		seed(t, root)
		r := &scriptRunner{answer: func([]string) (string, error) { return "", errors.New("exit status 1") }}
		if _, err := New(r, root).Remove(context.Background(), spec); err == nil {
			t.Fatal("Remove = nil, want the failure")
		}
		for _, p := range paths(root) {
			if !exists(t, p) {
				t.Errorf("%s was removed after a failed down", p)
			}
		}
	})

	t.Run("a spec that is not one is refused before the runner is asked", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*model.DeploySpec)
		}{
			{"a short id", func(s *model.DeploySpec) { s.ApplicationID = "0a1b2c" }},
			{"an id with a path", func(s *model.DeploySpec) { s.ApplicationID = "../../ab" }},
			{"an upper case id", func(s *model.DeploySpec) { s.ApplicationID = "0A1B2C3D" }},
			{"no environment", func(s *model.DeploySpec) { s.Environment = "" }},
			{"no project", func(s *model.DeploySpec) { s.Project = "" }},
			{"a project that climbs", func(s *model.DeploySpec) { s.Project = "../x" }},
			{"a name with a space", func(s *model.DeploySpec) { s.ApplicationName = "a b" }},
			{"a name that makes the project too long", func(s *model.DeploySpec) { s.ApplicationName = strings.Repeat("a", 60) }},
			{"a kind that is not one", func(s *model.DeploySpec) { s.Kind = "tarball" }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := spec
				tc.mutate(&bad)
				root := t.TempDir()
				seed(t, root)
				r := &scriptRunner{answer: func([]string) (string, error) { return "", nil }}
				if _, err := New(r, root).Remove(context.Background(), bad); err == nil {
					t.Error("Remove = nil, want a refusal")
				}
				if len(r.calls) != 0 {
					t.Errorf("the runner was asked: %v", r.calls)
				}
				for _, p := range paths(root) {
					if !exists(t, p) {
						t.Errorf("%s was removed", p)
					}
				}
			})
		}
	})
}
