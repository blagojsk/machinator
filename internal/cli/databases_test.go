package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// testAPIServer starts a fake hub that runs handler for every request and
// closes itself when the test ends. db and storage never touch a real store
// in these tests -- only the wire between the CLI and the API is theirs to
// get right, and cleanup_test.go already covers a real hub end to end.
func testAPIServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// jsonHandler answers every request with status and body, whatever the
// method or path -- for a test that only cares what the CLI printed.
func jsonHandler(t *testing.T, status int, body any) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}
}

func TestDBAdd(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"abcd1234","name":"app","engine":"postgresql","version":"18-alpine",
			"host_id":"h1","status":"creating","connection_url":"postgresql://app:secret@10.0.0.1:5432/app?sslmode=disable"}`)
	})

	code, stdout, stderr := runCLI(t, "db", "add", "app", "--hub", hub, "--token", "tok",
		"--project", "proj", "--env", "prod", "--host", "h1", "--engine", "postgresql")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method %s, want POST", gotMethod)
	}
	if want := "/api/projects/proj/environments/prod/databases"; gotPath != want {
		t.Errorf("path %s, want %s", gotPath, want)
	}
	if gotBody["name"] != "app" || gotBody["engine"] != "postgresql" || gotBody["host"] != "h1" {
		t.Errorf("request body %+v", gotBody)
	}
	const url = "postgresql://app:secret@10.0.0.1:5432/app?sslmode=disable"
	if n := strings.Count(stdout, url); n != 1 {
		t.Errorf("connection url printed %d times, want 1:\n%s", n, stdout)
	}
	if !strings.Contains(stdout, "abcd1234") {
		t.Errorf("db add did not print the database id:\n%s", stdout)
	}
	if !strings.Contains(stdout, "only time it is shown") {
		t.Errorf("db add did not warn the url is shown once:\n%s", stdout)
	}
}

func TestDBList(t *testing.T) {
	hub := testAPIServer(t, jsonHandler(t, http.StatusOK, []map[string]any{
		{"id": "d1", "name": "app", "engine": "postgresql", "version": "18-alpine", "status": "running", "host_id": "h1"},
		{"id": "d2", "name": "cache", "engine": "redis", "version": "7-alpine", "status": "running",
			"host_id": "h1", "public_port": 6379},
	}))

	code, stdout, stderr := runCLI(t, "db", "list", "--hub", hub, "--token", "tok", "--project", "proj", "--env", "prod")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("db list printed %d lines, want a header and two rows:\n%s", len(lines), stdout)
	}
	// tabwriter pads columns with spaces, not literal tabs, so a row is read
	// back apart by field rather than searched for as a substring.
	row1 := strings.Fields(lines[1])
	if row1[0] != "app" || row1[5] != "-" {
		t.Errorf("unpublished database row: %q", lines[1])
	}
	row2 := strings.Fields(lines[2])
	if row2[0] != "cache" || row2[5] != "6379" {
		t.Errorf("published database row: %q", lines[2])
	}
}

func TestDBShow(t *testing.T) {
	t.Run("with reveal", func(t *testing.T) {
		var gotQuery string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"d1","name":"app","engine":"postgresql","version":"18-alpine","status":"running",
				"host_id":"h1","connection_url":"postgresql://app:secret@10.0.0.1:5432/app?sslmode=disable"}`)
		})
		code, stdout, stderr := runCLI(t, "db", "show", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod", "--reveal")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotQuery != "reveal=true" {
			t.Errorf("query %q, want reveal=true", gotQuery)
		}
		if !strings.Contains(stdout, "postgresql://app:secret@10.0.0.1:5432/app?sslmode=disable") {
			t.Errorf("db show --reveal did not print the connection url:\n%s", stdout)
		}
		if !strings.Contains(stdout, "only time it is shown") {
			t.Errorf("db show --reveal did not warn the url is shown once:\n%s", stdout)
		}
	})

	t.Run("without reveal", func(t *testing.T) {
		var gotQuery string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"d1","name":"app","engine":"postgresql","version":"18-alpine",
				"status":"running","host_id":"h1"}`)
		})
		code, stdout, stderr := runCLI(t, "db", "show", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotQuery != "" {
			t.Errorf("query %q, want none: db show without --reveal must not ask for the url", gotQuery)
		}
		if strings.Contains(stdout, "connection_url") || strings.Contains(stdout, "only time it is shown") {
			t.Errorf("db show without --reveal printed a url line:\n%s", stdout)
		}
	})
}

func TestDBRemove(t *testing.T) {
	const line = "its compose project is proj-prod-db-0a1b2c3d; stop_stack stops it without removing anything"
	tests := []struct {
		name        string
		project     string
		env         string
		projectFail bool
		wantLine    bool
		wantPath    string
	}{
		{"flags given as names", "proj", "prod", false, true, "/api/projects/proj/environments/prod/databases/app"},
		{"flags given as ids", "1111aaaa", "2222bbbb", false, true,
			"/api/projects/1111aaaa/environments/2222bbbb/databases/app"},
		{"an environment that matches nothing", "proj", "nope", false, false,
			"/api/projects/proj/environments/nope/databases/app"},
		{"the project read failing", "proj", "prod", true, false, "/api/projects/proj/environments/prod/databases/app"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var methods, dbPaths []string
			hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/databases/app"):
					methods = append(methods, r.Method)
					dbPaths = append(dbPaths, r.URL.Path)
					if r.Method == http.MethodGet {
						fmt.Fprint(w, `{"id":"0a1b2c3d","name":"app","engine":"postgresql","status":"running"}`)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/environments"):
					fmt.Fprint(w, `[{"id":"2222bbbb","name":"prod"},{"id":"3333cccc","name":"staging"}]`)
				case tt.projectFail:
					http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
				default:
					fmt.Fprint(w, `{"id":"1111aaaa","name":"proj"}`)
				}
			})
			code, stdout, stderr := runCLI(t, "db", "remove", "app", "--hub", hub, "--token", "tok",
				"--project", tt.project, "--env", tt.env)
			if code != exitOK {
				t.Fatalf("exit %d, stderr: %s", code, stderr)
			}
			// The read is what the printed cleanup line needs: the container and the volume are named after
			// the id, and after the delete there is nothing left to ask.
			if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodDelete {
				t.Fatalf("methods = %v, want a GET then a DELETE", methods)
			}
			for i, got := range dbPaths {
				if got != tt.wantPath {
					t.Errorf("path %d = %s, want %s", i, got, tt.wantPath)
				}
			}
			for _, want := range []string{
				"removed app",
				"db destroy",
				"docker rm -f machinator-db-0a1b2c3d",
				"docker volume rm machinator-db-0a1b2c3d-data",
			} {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout %q does not mention %q", stdout, want)
				}
			}
			if got := strings.Contains(stdout, line); got != tt.wantLine {
				t.Errorf("compose project line present = %t, want %t; stdout:\n%s", got, tt.wantLine, stdout)
			}
			if !tt.wantLine && strings.Contains(stdout, "compose project") {
				t.Errorf("stdout names a compose project it could not read: %s", stdout)
			}
		})
	}
}

func TestDBDestroy(t *testing.T) {
	var methods, paths []string
	hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"0a1b2c3d","name":"app","engine":"redis","status":"running","connection_url":""}`)
	})
	code, stdout, stderr := runCLI(t, "db", "destroy", "app", "--hub", hub, "--token", "tok",
		"--project", "proj", "--env", "prod")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if len(methods) != 1 || methods[0] != http.MethodPost ||
		paths[0] != "/api/projects/proj/environments/prod/databases/app/destroy" {
		t.Errorf("requests = %v %v, want one POST to the destroy route", methods, paths)
	}
	for _, want := range []string{"removal of app queued", "db list", "machinator/<organization>/0a1b2c3d/"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not mention %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "docker ") {
		t.Errorf("stdout tells the operator to run docker: %s", stdout)
	}
	if code, _, _ := runCLI(t, "db", "destroy", "--hub", hub, "--token", "tok", "--project", "p", "--env", "e"); code == exitOK {
		t.Error("destroy with no name succeeded")
	}
}

func TestDBAddMariaDB(t *testing.T) {
	var body map[string]any
	hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"abcd1234","name":"app","engine":"mariadb","status":"creating","connection_url":"mysql://root:s@h:3306/app"}`)
	})
	code, stdout, stderr := runCLI(t, "db", "add", "app", "--hub", hub, "--token", "tok",
		"--project", "proj", "--env", "prod", "--host", "h1", "--engine", "mariadb")
	if code != exitOK || body["engine"] != "mariadb" || !strings.Contains(stdout, "mysql://root:") {
		t.Errorf("exit %d, body %+v, stdout %s, stderr %s", code, body, stdout, stderr)
	}
}

func TestDBBackup(t *testing.T) {
	t.Run("with target", func(t *testing.T) {
		var gotPath string
		var gotBody map[string]any
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"b1","status":"running"}`)
		})
		code, stdout, stderr := runCLI(t, "db", "backup", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod", "--target", "s3-main")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if want := "/api/projects/proj/environments/prod/databases/app/backup"; gotPath != want {
			t.Errorf("path %s, want %s", gotPath, want)
		}
		if gotBody["target"] != "s3-main" {
			t.Errorf("request body %+v, want target s3-main", gotBody)
		}
		if !strings.Contains(stdout, "b1") {
			t.Errorf("db backup did not print the backup id:\n%s", stdout)
		}
	})

	t.Run("without target", func(t *testing.T) {
		var gotContentLength int64
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotContentLength = r.ContentLength
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"b2","status":"running"}`)
		})
		code, _, stderr := runCLI(t, "db", "backup", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotContentLength != 0 {
			t.Errorf("content length %d, want 0: db backup without --target sends no body at all", gotContentLength)
		}
	})
}

func TestDBBackups(t *testing.T) {
	var gotPath string
	hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.String()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"id":"b1","status":"succeeded","size_bytes":4096,"key":"k1",
			"started_at":"2026-01-01T00:00:00Z","finished_at":"2026-01-01T00:05:00Z"}]`)
	})
	code, stdout, stderr := runCLI(t, "db", "backups", "app", "--hub", hub, "--token", "tok",
		"--project", "proj", "--env", "prod", "--limit", "5")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if want := "/api/projects/proj/environments/prod/databases/app/backups?limit=5"; gotPath != want {
		t.Errorf("path %s, want %s", gotPath, want)
	}
	if !strings.Contains(stdout, "4096") || !strings.Contains(stdout, "k1") || !strings.Contains(stdout, "succeeded") {
		t.Errorf("db backups printed:\n%s", stdout)
	}
}

func TestDBVerifyAndRestore(t *testing.T) {
	t.Run("verify", func(t *testing.T) {
		var gotMethod, gotPath string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"b1","status":"running"}`)
		})
		code, _, stderr := runCLI(t, "db", "verify", "b1", "--hub", hub, "--token", "tok")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodPost || gotPath != "/api/backups/b1/verify" {
			t.Errorf("got %s %s, want POST /api/backups/b1/verify", gotMethod, gotPath)
		}
	})

	t.Run("restore", func(t *testing.T) {
		var gotMethod, gotPath string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"b1","status":"running"}`)
		})
		code, _, stderr := runCLI(t, "db", "restore", "b1", "--hub", hub, "--token", "tok")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodPost || gotPath != "/api/backups/b1/restore" {
			t.Errorf("got %s %s, want POST /api/backups/b1/restore", gotMethod, gotPath)
		}
	})
}

func TestDBSchedule(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		var gotMethod, gotPath string
		var gotBody map[string]any
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"s1","every_hours":24,"at_minute":15,"keep":7,"target_id":"s3-main"}`)
		})
		code, stdout, stderr := runCLI(t, "db", "schedule", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod", "--every", "24h", "--at-minute", "15", "--keep", "7", "--target", "s3-main")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodPost || gotPath != "/api/projects/proj/environments/prod/databases/app/schedule" {
			t.Errorf("got %s %s", gotMethod, gotPath)
		}
		if gotBody["every_hours"] != float64(24) || gotBody["at_minute"] != float64(15) ||
			gotBody["keep"] != float64(7) || gotBody["target"] != "s3-main" {
			t.Errorf("request body %+v", gotBody)
		}
		if !strings.Contains(stdout, "s3-main") {
			t.Errorf("db schedule set printed:\n%s", stdout)
		}
	})

	t.Run("get", func(t *testing.T) {
		var gotMethod string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"s1","every_hours":24,"at_minute":15,"keep":7,"target_id":"s3-main"}`)
		})
		code, stdout, stderr := runCLI(t, "db", "schedule", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodGet {
			t.Errorf("method %s, want GET", gotMethod)
		}
		if !strings.Contains(stdout, "every: 24h") || !strings.Contains(stdout, "target: s3-main") {
			t.Errorf("db schedule (get) printed:\n%s", stdout)
		}
	})

	t.Run("remove", func(t *testing.T) {
		var gotMethod string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			w.WriteHeader(http.StatusNoContent)
		})
		code, stdout, stderr := runCLI(t, "db", "schedule", "app", "--hub", hub, "--token", "tok",
			"--project", "proj", "--env", "prod", "--remove")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodDelete {
			t.Errorf("method %s, want DELETE", gotMethod)
		}
		if got := strings.TrimSpace(stdout); got != "backup schedule for app removed" {
			t.Errorf("stdout %q", got)
		}
	})

	t.Run("every not a whole number of hours", func(t *testing.T) {
		code, _, stderr := runCLI(t, "db", "schedule", "app", "--hub", "http://x", "--token", "t",
			"--project", "proj", "--env", "prod", "--every", "90m", "--keep", "7", "--target", "s3-main")
		if code != exitUsage {
			t.Fatalf("exit %d, want %d (usage error); stderr: %s", code, exitUsage, stderr)
		}
	})
}

func TestStorageAdd(t *testing.T) {
	t.Run("secret from flag", func(t *testing.T) {
		var gotBody map[string]any
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"t1","name":"s3-main"}`)
		})
		code, stdout, stderr := runCLI(t, "storage", "add", "s3-main", "--hub", hub, "--token", "tok",
			"--endpoint", "https://s3.example.com", "--bucket", "backups", "--access-key-id", "AKID",
			"--secret-access-key", "flagsecret")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotBody["secret_access_key"] != "flagsecret" {
			t.Errorf("secret_access_key %v, want flagsecret", gotBody["secret_access_key"])
		}
		if !strings.Contains(stdout, "t1") || !strings.Contains(stdout, "s3-main") {
			t.Errorf("storage add printed:\n%s", stdout)
		}
	})

	t.Run("secret from environment", func(t *testing.T) {
		t.Setenv("MACHINATOR_STORAGE_SECRET_KEY", "envsecret")
		var gotBody map[string]any
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"t2","name":"s3-secondary"}`)
		})
		code, _, stderr := runCLI(t, "storage", "add", "s3-secondary", "--hub", hub, "--token", "tok",
			"--endpoint", "https://s3.example.com", "--bucket", "backups", "--access-key-id", "AKID")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotBody["secret_access_key"] != "envsecret" {
			t.Errorf("secret_access_key %v, want envsecret", gotBody["secret_access_key"])
		}
	})
}

func TestStorageListAndRemove(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		hub := testAPIServer(t, jsonHandler(t, http.StatusOK, []map[string]any{
			{"id": "t1", "name": "s3-main", "endpoint": "https://s3.example.com", "bucket": "backups", "path_style": true},
		}))
		code, stdout, stderr := runCLI(t, "storage", "list", "--hub", hub, "--token", "tok")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "s3-main") || !strings.Contains(stdout, "backups") || !strings.Contains(stdout, "yes") {
			t.Errorf("storage list printed:\n%s", stdout)
		}
	})

	t.Run("remove", func(t *testing.T) {
		var gotMethod, gotPath string
		hub := testAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		})
		code, stdout, stderr := runCLI(t, "storage", "remove", "t1", "--hub", hub, "--token", "tok")
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if gotMethod != http.MethodDelete || gotPath != "/api/storage-targets/t1" {
			t.Errorf("got %s %s", gotMethod, gotPath)
		}
		if got := strings.TrimSpace(stdout); got != "removed t1" {
			t.Errorf("stdout %q", got)
		}
	})
}

// TestDBUsageErrors checks that a mistake in the invocation is a usage
// error (exit 2), never a request against the fake hub.
func TestDBUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"add with no project", []string{"db", "add", "app", "--hub", "http://x", "--token", "t",
			"--env", "prod", "--host", "h1", "--engine", "postgresql"}},
		{"add with no host", []string{"db", "add", "app", "--hub", "http://x", "--token", "t",
			"--project", "proj", "--env", "prod", "--engine", "postgresql"}},
		{"add with no engine", []string{"db", "add", "app", "--hub", "http://x", "--token", "t",
			"--project", "proj", "--env", "prod", "--host", "h1"}},
		{"unknown db subcommand", []string{"db", "frobnicate"}},
		{"unknown storage subcommand", []string{"storage", "frobnicate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d (usage error); stderr: %s", code, exitUsage, stderr)
			}
		})
	}
}

// TestDBNotFound checks that the hub's own {"error": "..."} message survives
// to the terminal, and that it is a plain failure (exit 1), not a usage
// error: the invocation was fine, the database was not there.
func TestDBNotFound(t *testing.T) {
	hub := testAPIServer(t, jsonHandler(t, http.StatusNotFound, map[string]string{"error": "not found"}))
	code, _, stderr := runCLI(t, "db", "show", "app", "--hub", hub, "--token", "tok", "--project", "proj", "--env", "prod")
	if code != exitError {
		t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "not found") {
		t.Errorf("stderr %q, want it to carry the hub's own message", stderr)
	}
}
