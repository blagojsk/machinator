package deploy

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// liveWriter is the progress writer a deploy's build log is copied into. It
// records what arrived and when, so a test can tell a log delivered as it was
// produced from one handed over whole at the end.
type liveWriter struct {
	mu      sync.Mutex
	b       strings.Builder
	arrived []string
	err     error // returned by every Write once set, standing in for a stream the hub has ended
}

func (w *liveWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	w.b.Write(p)
	w.arrived = append(w.arrived, string(p))
	return len(p), nil
}

func (w *liveWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// pieces is how many separate writes the log arrived in.
func (w *liveWriter) pieces() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.arrived)
}

// fail makes every later write fail, the way writing to a stream the hub has
// ended does.
func (w *liveWriter) fail(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.err = err
}

// watchingRunner is a Runner that lets the test see the build log as it is
// written: each call blocks until the test releases it, so what has reached
// the progress writer at that moment is what the log carried up to that step
// and no further.
type watchingRunner struct {
	*fakeRunner
	reached chan string   // one send per call, before it runs
	release chan struct{} // one receive per call, before it returns
}

func (r *watchingRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	out, err := r.fakeRunner.RunEnv(ctx, env, name, args...)
	r.reached <- strings.Join(append([]string{name}, args...), " ")
	<-r.release
	return out, err
}

// TestDeployProgressArrivesAsItRuns covers the live build log: each step's
// output reaches the progress writer while the deploy is still running, not
// once it is over, and what the result carries is the same log whole.
func TestDeployProgressArrivesAsItRuns(t *testing.T) {
	root := t.TempDir()
	const appID = "a1b2c3d4"
	const project = "acme-prod-web-a1b2c3d4"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, "compose.yml")

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "pull")...), "pulling web\n", nil)
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), "deadbeef1234567890abcdef1234567890abcdef\n", nil)

	runner := &watchingRunner{fakeRunner: fake, reached: make(chan string), release: make(chan struct{})}
	progress := &liveWriter{}
	d := New(runner, root)

	done := make(chan error, 1)
	go func() {
		_, err := d.Deploy(context.Background(), model.DeploySpec{
			ApplicationID:   appID,
			ApplicationName: "web",
			Project:         "acme",
			Environment:     "prod",
			Kind:            model.KindCompose,
			Source:          model.DeploySource{URL: "https://example.com/acme/web.git", Ref: "main", Path: "compose.yml"},
			Variables:       map[string]string{},
		}, progress)
		done <- err
	}()

	// The clone: its command line is on the stream before the deploy is
	// anywhere near finished.
	step := <-runner.reached
	if !strings.HasPrefix(step, "git clone") {
		t.Fatalf("first step = %q, want the clone", step)
	}
	if got := progress.String(); !strings.Contains(got, "$ git clone") {
		t.Fatalf("the stream carried %q before the first step returned, want the clone's own line", got)
	}
	runner.release <- struct{}{}

	// The pull: what it printed is on the stream while the steps after it
	// have not run yet.
	step = <-runner.reached
	if !strings.Contains(step, "pull") {
		t.Fatalf("second step = %q, want the pull", step)
	}
	runner.release <- struct{}{}
	waitFor(t, func() bool { return strings.Contains(progress.String(), "pulling web") })
	if strings.Contains(progress.String(), "rev-parse") {
		t.Error("the stream already carried a step that has not run yet")
	}

	for {
		select {
		case <-runner.reached:
			runner.release <- struct{}{}
		case err := <-done:
			if err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			if progress.pieces() < 2 {
				t.Errorf("the log arrived in %d write(s), want it delivered piece by piece", progress.pieces())
			}
			for _, want := range []string{"$ git clone", "pulling web", "$ git -C"} {
				if !strings.Contains(progress.String(), want) {
					t.Errorf("the stream is missing %q; it carried %q", want, progress.String())
				}
			}
			return
		case <-time.After(10 * time.Second):
			t.Fatal("the deploy never finished")
		}
	}
}

// TestDeployCarriesOnWhenTheStreamGoesAway covers the rule a live build log
// is under: it is a copy for whoever is watching, never the record, so a
// progress writer that fails is dropped and the deploy still finishes and
// still returns the whole log.
func TestDeployCarriesOnWhenTheStreamGoesAway(t *testing.T) {
	root := t.TempDir()
	const appID = "c3d4e5f6"
	const project = "acme-prod-web-c3d4e5f6"
	dir := filepath.Join(root, appID)
	composePath := filepath.Join(dir, "compose.yml")

	fake := newFakeRunner()
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "pull")...), "pulling web\n", nil)
	fake.respond(dockerKey(composeArgs(project, []string{composePath}, "ps", "--format", "json")...), "[]", nil)
	fake.respond(gitKey("-C", dir, "rev-parse", "HEAD"), "deadbeef1234567890abcdef1234567890abcdef\n", nil)

	progress := &liveWriter{}
	progress.fail(errors.New("the stream has ended"))

	d := New(fake, root)
	result, err := d.Deploy(context.Background(), model.DeploySpec{
		ApplicationID:   appID,
		ApplicationName: "web",
		Project:         "acme",
		Environment:     "prod",
		Kind:            model.KindCompose,
		Source:          model.DeploySource{URL: "https://example.com/acme/web.git", Ref: "main", Path: "compose.yml"},
		Variables:       map[string]string{},
	}, progress)
	if err != nil {
		t.Fatalf("Deploy with a stream that would not take anything: %v", err)
	}
	if !strings.Contains(result.Log, "pulling web") {
		t.Errorf("Log = %q, want the whole build log regardless of the stream", result.Log)
	}
	if got := progress.String(); got != "" {
		t.Errorf("the failing writer received %q, want it abandoned after its first failure", got)
	}
}

// waitFor polls cond until it holds or the test gives up on it.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the condition never held")
}
