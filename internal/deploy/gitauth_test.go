package deploy

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

// gitOnlyRunner runs git for real and records and answers everything else, so a deploy clones and fetches from a
// server and brings nothing up.
type gitOnlyRunner struct {
	real  collect.ExecRunner
	mu    sync.Mutex
	other []fakeCall
}

func (r *gitOnlyRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if name == "git" {
		return r.real.RunEnv(ctx, env, name, args...)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.other = append(r.other, fakeCall{name: name, args: args})
	if name == "docker" && strings.Contains(strings.Join(args, " "), "ps --format json") {
		return []byte("[]"), nil
	}
	return nil, nil
}

func (r *gitOnlyRunner) RunClean(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	return r.RunEnv(ctx, env, name, args...)
}

func (r *gitOnlyRunner) RunStdin(ctx context.Context, env []string, _ string, name string, args ...string) ([]byte, error) {
	return r.RunEnv(ctx, env, name, args...)
}

// gitServer is a git smart-HTTP server that answers 401 to a request without the token, and records what the
// checkout's .git/config held when each request arrived.
type gitServer struct {
	*httptest.Server
	mu        sync.Mutex
	configs   []string
	anonymous int
}

func newGitServer(t *testing.T, token, checkout string) *gitServer {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatalf("git --exec-path: %v", err)
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	root := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	work := t.TempDir()
	run(work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", ".")
	run(work, "commit", "-m", "one")
	repo := filepath.Join(root, "acme", "web.git")
	if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
		t.Fatal(err)
	}
	run(work, "clone", "--bare", work, repo)

	srv := &gitServer{}
	handler := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	srv.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pass, ok := r.BasicAuth(); !ok || pass != token {
			if !ok {
				srv.mu.Lock()
				srv.anonymous++
				srv.mu.Unlock()
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if body, err := os.ReadFile(filepath.Join(checkout, ".git", "config")); err == nil {
			srv.mu.Lock()
			srv.configs = append(srv.configs, string(body))
			srv.mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGitCloneAndFetchAuthenticateThroughTheEnvironment(t *testing.T) {
	const token = "ghs_sentinelGitAuthToken0001"
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))

	root := t.TempDir()
	const appID = "0a1b2c3d"
	srv := newGitServer(t, token, filepath.Join(root, appID))
	host := strings.TrimPrefix(srv.URL, "https://")
	spec := func(secret string) model.DeploySpec {
		s := gitSourceSpec(appID)
		s.Source.URL = "https://github.com/acme/web.git"
		s.CloneURL = (&url.URL{Scheme: "https", User: url.UserPassword("x-access-token", secret), Host: host, Path: "/acme/web.git"}).String()
		return s
	}

	run := &gitOnlyRunner{}
	d := New(run, root)

	for _, name := range []string{"the first deploy clones", "the second deploy fetches"} {
		result, err := d.Deploy(context.Background(), spec(token), nil)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, result.Log)
		}
		if strings.Contains(result.Log, token) {
			t.Errorf("%s: the log carries the token", name)
		}
	}
	srv.mu.Lock()
	anonymous, configs := srv.anonymous, append([]string(nil), srv.configs...)
	srv.mu.Unlock()
	if anonymous == 0 {
		t.Error("the server never saw a request without the token, so it was not the one demanding it")
	}
	if len(configs) == 0 {
		t.Fatal("the server read no checkout configuration: the second deploy did not fetch")
	}
	for i, config := range configs {
		if strings.Contains(config, token) {
			t.Errorf("request %d: the checkout's .git/config held the token while git was fetching", i)
		}
	}

	t.Run("a wrong token fails at once with git's message", func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := d.Deploy(ctx, spec("ghs_wrongToken"), nil)
		if err == nil {
			t.Fatal("a wrong token was accepted")
		}
		if !strings.Contains(res.Log, "Authentication failed") {
			t.Errorf("the log does not carry git's own message:\n%s", res.Log)
		}
		if elapsed := time.Since(start); elapsed > 20*time.Second {
			t.Errorf("the deploy took %s to fail: git waited on a prompt", elapsed)
		}
	})
}
