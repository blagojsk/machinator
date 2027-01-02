package uptime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// withShrunkInterval overrides the package-level intervalFor for the
// duration of one test, restoring it once the test returns. Every test that
// uses it also cancels its Checker's context and waits for Run to return
// before the test function ends, so the restore never races a goroutine
// that is still reading the old value.
func withShrunkInterval(t *testing.T, d time.Duration) {
	t.Helper()
	original := intervalFor
	intervalFor = func(model.Check) time.Duration { return d }
	t.Cleanup(func() { intervalFor = original })
}

// waitFor polls cond until it is true or the deadline passes, sleeping
// briefly between attempts rather than waiting on a fixed timer, so the test
// moves on as soon as the condition is met. The deadline is long because it
// is only ever reached by a failure: every probe behind these conditions
// makes two round trips to a real PostgreSQL, and a whole suite running at
// once is the moment a tighter one would start lying.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

// runAndStop starts c.Run(ctx) in the background and returns a func that
// cancels it and blocks until it has returned, so a test never leaves a
// goroutine running past its own end.
func runAndStop(t *testing.T, c *Checker, ctx context.Context, cancel context.CancelFunc) func() {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned %v, want nil", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
	}
}

func addCheck(t *testing.T, org *store.OrgStore, chk model.Check) model.Check {
	t.Helper()
	created, err := org.AddCheck(context.Background(), chk)
	if err != nil {
		t.Fatalf("AddCheck(%q): %v", chk.Name, err)
	}
	return created
}

// TestCheckDownUpTransition drives one target through ok, failing, then ok
// again, and checks that exactly one check_down and one check_up come out,
// in that order, and that continuing to succeed emits nothing further.
func TestCheckDownUpTransition(t *testing.T) {
	// As fast as the loop will go: every probe is an HTTP request and two
	// statements against PostgreSQL, so the round trip, not the ticker, is
	// what paces this.
	withShrunkInterval(t, 5*time.Millisecond)

	// The target's answer and the number of times it has been asked. Both are
	// written by the check's goroutine and read by the test's, which is what
	// makes them atomics and not plain fields.
	var status atomic.Int32
	status.Store(http.StatusOK)
	var probes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		probes.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(server.Close)

	sink := &fakeSink{}
	c, org := newChecker(t, sink, Config{})

	// The check has to exist before Run's first, synchronous reload, or it
	// waits out a full ReloadEvery (30s by default) before noticing it.
	chk := addCheck(t, org, model.Check{
		Name: "svc", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})

	ctx, cancel := context.WithCancel(context.Background())
	stop := runAndStop(t, c, ctx, cancel)

	// Let the immediate probe land before flipping the target: it must be
	// ok with no previous result, which emits nothing.
	waitFor(t, func() bool { return probes.Load() >= 1 })

	status.Store(http.StatusInternalServerError)
	waitFor(t, func() bool { return len(sink.snapshot()) >= 1 })

	status.Store(http.StatusOK)
	waitFor(t, func() bool { return len(sink.snapshot()) >= 2 })

	// Three more probes, all of them ok, are what proves the two transitions
	// are the whole story. Waiting for probes rather than for a duration is
	// what keeps the proof from depending on how fast the machine is.
	settled := probes.Load() + 3
	waitFor(t, func() bool { return probes.Load() >= settled })

	// The events are read before the checker is stopped so that a probe left
	// in flight at cancellation cannot still be counted below; probeAndRecord
	// now discards such a probe itself, so asserting again after stop is a
	// second, equally valid check of the same fact.
	events := sink.snapshot()
	stop()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2: %+v", len(events), events)
	}
	if after := sink.snapshot(); len(after) != 2 {
		t.Fatalf("after stop: got %d events, want 2: %+v", len(after), after)
	}
	if events[0].Kind != model.EventCheckDown {
		t.Errorf("events[0].Kind = %q, want %q", events[0].Kind, model.EventCheckDown)
	}
	if events[0].Severity != model.Critical {
		t.Errorf("events[0].Severity = %q, want %q", events[0].Severity, model.Critical)
	}
	if events[0].HostID != "" {
		t.Errorf("events[0].HostID = %q, want empty", events[0].HostID)
	}
	if events[1].Kind != model.EventCheckUp {
		t.Errorf("events[1].Kind = %q, want %q", events[1].Kind, model.EventCheckUp)
	}
	if events[1].Severity != model.Info {
		t.Errorf("events[1].Severity = %q, want %q", events[1].Severity, model.Info)
	}

	results, err := org.CheckResults(context.Background(), chk.ID, time.Time{})
	if err != nil {
		t.Fatalf("CheckResults: %v", err)
	}
	// At least one ok result, the failing one and the recovering one: one
	// row per probe, not one row per transition.
	if len(results) < 3 {
		t.Fatalf("got %d stored results, want at least 3", len(results))
	}
}

// TestFirstProbeFailingEmitsCheckDown checks that a check whose very first
// probe fails is treated as down immediately -- there is no previous result
// to compare against, so "found" alone must not suppress the event.
func TestFirstProbeFailingEmitsCheckDown(t *testing.T) {
	withShrunkInterval(t, time.Minute) // only the immediate probe should run

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	sink := &fakeSink{}
	c, org := newChecker(t, sink, Config{})

	addCheck(t, org, model.Check{
		Name: "svc", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})

	ctx, cancel := context.WithCancel(context.Background())
	stop := runAndStop(t, c, ctx, cancel)

	waitFor(t, func() bool { return len(sink.snapshot()) >= 1 })
	stop()

	events := sink.snapshot()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1: %+v", len(events), events)
	}
	if events[0].Kind != model.EventCheckDown {
		t.Errorf("Kind = %q, want %q", events[0].Kind, model.EventCheckDown)
	}
	if events[0].Subject != "svc" {
		t.Errorf("Subject = %q, want %q", events[0].Subject, "svc")
	}
}

// TestProbeCancelledByShutdownStoresNothing drives a probe that is still in
// flight when the checker's context is cancelled, and checks that it leaves
// no trace: no stored result and no emitted event. Probe's request fails
// with "context canceled" purely because the checker is stopping, and
// mistaking that for the target itself failing would report every healthy
// check as newly down on every hub restart.
func TestProbeCancelledByShutdownStoresNothing(t *testing.T) {
	withShrunkInterval(t, time.Minute) // only the immediate probe should run

	// The handler blocks until its own request is cancelled, which happens
	// exactly when the checker's context is -- Probe derives the request's
	// context from the one runCheck was started with.
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	sink := &fakeSink{}
	c, org := newChecker(t, sink, Config{})

	chk := addCheck(t, org, model.Check{
		Name: "svc", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 30, Enabled: true,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe never reached the target")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	if events := sink.snapshot(); len(events) != 0 {
		t.Fatalf("emitted %+v, want none", events)
	}
	_, found, err := org.LatestCheckResult(context.Background(), chk.ID)
	if err != nil {
		t.Fatalf("LatestCheckResult: %v", err)
	}
	if found {
		t.Error("a result was stored for a probe the shutdown cancelled")
	}
}

// TestReloadStartsStopsChecks checks that Run notices additions and
// deletions to the store's check list without being restarted, and that a
// disabled check is never probed at all.
func TestReloadStartsStopsChecks(t *testing.T) {
	withShrunkInterval(t, 20*time.Millisecond)

	var hitsOne, hitsDisabled, hitsTwo int64
	counting := func(counter *int64) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			atomic.AddInt64(counter, 1)
			w.WriteHeader(http.StatusOK)
		}
	}
	serverOne := httptest.NewServer(counting(&hitsOne))
	t.Cleanup(serverOne.Close)
	serverDisabled := httptest.NewServer(counting(&hitsDisabled))
	t.Cleanup(serverDisabled.Close)
	serverTwo := httptest.NewServer(counting(&hitsTwo))
	t.Cleanup(serverTwo.Close)

	sink := &fakeSink{}
	c, org := newChecker(t, sink, Config{ReloadEvery: 30 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	stop := runAndStop(t, c, ctx, cancel)

	one := addCheck(t, org, model.Check{
		Name: "one", URL: serverOne.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	addCheck(t, org, model.Check{
		Name: "disabled", URL: serverDisabled.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: false,
	})

	waitFor(t, func() bool { return atomic.LoadInt64(&hitsOne) > 0 })

	// Give the disabled check every chance a reload cycle offers it, then
	// confirm it was still never probed.
	time.Sleep(80 * time.Millisecond)
	if got := atomic.LoadInt64(&hitsDisabled); got != 0 {
		t.Errorf("disabled check was probed %d times, want 0", got)
	}

	// A check added after Run started must be picked up on the next reload.
	addCheck(t, org, model.Check{
		Name: "two", URL: serverTwo.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	waitFor(t, func() bool { return atomic.LoadInt64(&hitsTwo) > 0 })

	// Deleting a check must stop its goroutine on the next reload.
	if err := org.DeleteCheck(context.Background(), one.ID); err != nil {
		t.Fatalf("DeleteCheck: %v", err)
	}
	time.Sleep(80 * time.Millisecond) // let a reload notice the deletion
	after := atomic.LoadInt64(&hitsOne)
	time.Sleep(80 * time.Millisecond)
	if got := atomic.LoadInt64(&hitsOne); got != after {
		t.Errorf("deleted check kept receiving requests: %d before, %d after", after, got)
	}

	stop()
}

// TestRunReturnsOnCancel checks that Run stops promptly once its context is
// cancelled, including the goroutine of a check it had already started.
func TestRunReturnsOnCancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	c, org := newChecker(t, &fakeSink{}, Config{})
	addCheck(t, org, model.Check{
		Name: "svc", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	time.Sleep(20 * time.Millisecond) // let the first reload start the check
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Run did not return promptly after cancel")
	}
}

// TestChecksInEveryOrganization drives one checker over two organizations at
// once. The list of checks is the one read the checker makes across
// organizations; everything it does with a check afterwards -- the result it
// stores, the event it emits -- goes back through the organization that check
// belongs to, and this is what says so.
func TestChecksInEveryOrganization(t *testing.T) {
	withShrunkInterval(t, time.Minute) // only the immediate probe should run

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	st, _, orgA := storetest.OrgFixture(t)
	second, err := st.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := st.Org(second.ID)

	c := New(st, &fakeSink{}, Config{})
	a := addCheck(t, orgA, model.Check{
		Name: "a", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	b := addCheck(t, orgB, model.Check{
		Name: "b", URL: server.URL, IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})

	runCtx, cancel := context.WithCancel(ctx)
	stop := runAndStop(t, c, runCtx, cancel)
	waitFor(t, func() bool {
		_, inA, _ := orgA.LatestCheckResult(ctx, a.ID)
		_, inB, _ := orgB.LatestCheckResult(ctx, b.ID)
		return inA && inB
	})
	stop()

	if _, found, err := orgA.LatestCheckResult(ctx, b.ID); err != nil || found {
		t.Errorf("organization A reads organization B's result: found = %v, err = %v", found, err)
	}
	if _, found, err := orgB.LatestCheckResult(ctx, a.ID); err != nil || found {
		t.Errorf("organization B reads organization A's result: found = %v, err = %v", found, err)
	}
}

// TestAFailingCheckWithoutAnAlertIsDownAgain covers a check enabled again after its alert was closed: its first probe
// says it is down once more, and only when no alert does already.
func TestAFailingCheckWithoutAnAlertIsDownAgain(t *testing.T) {
	for _, tt := range []struct {
		name  string
		first bool
		open  bool
		want  int
	}{
		{"the first probe, no alert open", true, false, 1},
		{"the first probe, the alert open", true, true, 0},
		{"a later probe, no alert open", false, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sink := &fakeSink{}
			c, org := newChecker(t, sink, Config{})
			ctx := context.Background()
			chk := addCheck(t, org, model.Check{Name: "api", URL: closedPortURL(t),
				IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true})
			at := time.Now().Add(-time.Hour)
			if err := org.AddCheckResult(ctx, model.CheckResult{CheckID: chk.ID, At: at}); err != nil {
				t.Fatal(err)
			}
			if tt.open {
				a := store.Alert{Key: "check_down||api", Kind: model.EventCheckDown, Subject: "api"}
				if _, err := org.OpenAlert(ctx, a); err != nil {
					t.Fatal(err)
				}
			}
			c.probeAndRecord(ctx, chk, tt.first)
			if got := sink.snapshot(); len(got) != tt.want {
				t.Errorf("events = %+v, want %d", got, tt.want)
			}
		})
	}
}
