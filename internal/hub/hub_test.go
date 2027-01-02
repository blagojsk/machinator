package hub

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// base is the instant every test freezes the clock at.
var base = time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)

// clock is a time source a test moves by hand. The mutex is not decoration: the
// broker tests read it from the goroutine standing in for an agent while the
// test goroutine is still in a call that stamps a command.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the frozen instant.
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// advance moves the clock forward, which is how a test reaches an offline
// threshold or a retention window without waiting for one.
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// recorder is the EventHandler a test watches the service through. It is also
// the shape of the real notifier, which is the point of the interface: it
// implements ChannelTester too, so TestChannel's type assertion finds it the
// same way it finds a real *alert.Notifier.
type recorder struct {
	mu      sync.Mutex
	events  []model.Event
	tested  []int64
	testErr error // returned by SendTest, so a test can make a "delivery" fail without a network call
}

// Handle records an event. The tests in this file work in a single
// organization, so the org the event arrived in is not itself part of what
// they assert.
func (r *recorder) Handle(_ context.Context, _ string, e model.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

// SendTest implements ChannelTester: it records channelID and returns
// testErr, which is nil unless a test set it. The tests in this file work in
// a single organization, so orgID is not itself part of what they assert.
func (r *recorder) SendTest(_ context.Context, _ string, channelID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tested = append(r.tested, channelID)
	return r.testErr
}

// take returns the events since the last call and forgets them, so a test that
// walks a sequence of reports asserts one step at a time.
func (r *recorder) take() []model.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

// takeKinds is take for the assertions that only care what happened.
func (r *recorder) takeKinds() []string {
	events := r.take()
	kinds := make([]string, 0, len(events))
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

// fixture is a service over a real store on a fresh database, scoped to one
// organization, with the clock frozen and every event captured.
type fixture struct {
	*Service
	st     *store.Store
	org    *store.OrgStore
	orgID  string
	clock  *clock
	events *recorder
	dsn    string // of a database storetest.Open did not open
}

// newFixture builds the fixture. Each tune runs over the config before the
// service is built, which is how a test shortens a timeout it wants to reach.
func newFixture(t *testing.T, tune ...func(*Config)) *fixture {
	t.Helper()
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	org, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	events := &recorder{}
	cfg := Config{Clock: c.Now}
	for _, f := range tune {
		f(&cfg)
	}
	return &fixture{
		Service: New(st, cfg, events),
		st:      st,
		org:     st.Org(org.ID),
		orgID:   org.ID,
		clock:   c,
		events:  events,
	}
}

// principal is a principal acting in the fixture's own organization, named
// actor. Actor is what an action event records; a read that never looks at
// it can pass "".
func (f *fixture) principal(actor string) model.Principal {
	return model.Principal{OrgID: f.orgID, Token: &model.Token{Name: actor}, Reach: model.ReachAll()}
}

// addHost registers a host and returns it as the store holds it: no info, no
// samples, offline until it reports.
func (f *fixture) addHost(t *testing.T, name string) model.Host {
	t.Helper()
	host, _, err := f.org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	return host
}

// addSSHHost is addHost for a host reached over SSH, for the tests that
// need Mode to be model.ModeSSH rather than the default.
func (f *fixture) addSSHHost(t *testing.T, name string) model.Host {
	t.Helper()
	host, err := f.org.AddSSHHost(context.Background(), name, "deploy", "10.0.0.1", 22, "/k")
	if err != nil {
		t.Fatalf("AddSSHHost(%q): %v", name, err)
	}
	return host
}

// ingest sends one report and returns the commands it drained.
func (f *fixture) ingest(t *testing.T, host model.Host, r model.Report) []model.Command {
	t.Helper()
	cmds, err := f.Ingest(context.Background(), host, r)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return cmds
}

// online reports a host once and returns the record that says it is online,
// which is what every command path requires.
func (f *fixture) online(t *testing.T, name string) model.Host {
	t.Helper()
	host := f.addHost(t, name)
	f.ingest(t, host, report())
	f.events.take()
	got, err := f.ResolveHost(context.Background(), f.principal(""), host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if !got.Online {
		t.Fatal("host is not online after a report")
	}
	return got
}

// report is a plausible report of a healthy host with nothing running on it.
// A test that cares about a unit, a container or the disk sets that field.
func report() model.Report {
	return model.Report{
		Host: model.HostInfo{
			Hostname:     "web-1.example.com",
			OS:           "Ubuntu 24.04.1 LTS",
			Kernel:       "6.8.0-45-generic",
			Arch:         "arm64",
			CPUs:         4,
			MemTotal:     16 << 30,
			AgentVersion: "v0.1.0",
		},
		Sample: model.Sample{
			CPUPercent: 12.5,
			MemUsed:    4 << 30,
			MemTotal:   16 << 30,
			DiskUsed:   10 << 30,
			DiskTotal:  100 << 30,
			Load1:      0.42,
		},
		Systemd: true,
		Docker:  true,
	}
}

// unit builds one unit of a snapshot.
func unit(name, activeState, subState string) model.Unit {
	return model.Unit{
		Name:        name,
		Description: "A high performance web server",
		LoadState:   "loaded",
		ActiveState: activeState,
		SubState:    subState,
	}
}

// container builds one container of a snapshot, with the status text Docker
// would show for that state.
func container(name, state string) model.Container {
	status := "Exited (1) 5 seconds ago"
	if state == containerRunning {
		status = "Up 3 hours"
	}
	return model.Container{
		ID:      "c0ffee",
		Name:    name,
		Image:   "nginx:1.27",
		State:   state,
		Status:  status,
		Created: base.Add(-time.Hour),
	}
}

// withDisk returns r with the root filesystem this full.
func withDisk(r model.Report, percent float64) model.Report {
	const total = 100 << 30
	r.Sample.DiskTotal = total
	r.Sample.DiskUsed = uint64(float64(total) * percent / 100)
	return r
}

// kindsEqual compares two lists of event kinds in order.
func kindsEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestAuthenticate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	host, hostSecret, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	token, apiSecret, err := f.org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	t.Run("a host token resolves to its host", func(t *testing.T) {
		got, err := f.AuthenticateHost(ctx, hostSecret)
		if err != nil {
			t.Fatalf("AuthenticateHost: %v", err)
		}
		if got.ID != host.ID {
			t.Errorf("host id = %q, want %q", got.ID, host.ID)
		}
	})
	t.Run("an API token resolves to its token", func(t *testing.T) {
		got, err := f.AuthenticateToken(ctx, apiSecret)
		if err != nil {
			t.Fatalf("AuthenticateToken: %v", err)
		}
		if got.Token == nil || got.Token.ID != token.ID || !got.Has(model.ScopeRead) {
			t.Errorf("principal = %+v, want token %q with the read scope", got, token.Name)
		}
		if got.OrgID != f.orgID {
			t.Errorf("orgID = %q, want %q", got.OrgID, f.orgID)
		}
	})

	// The wall between the two credentials: neither lookup can be made to
	// answer with the other's row.
	rejects := []struct {
		name   string
		secret string
		auth   func(context.Context, string) error
	}{
		{"a host token is not an API token", hostSecret, func(ctx context.Context, s string) error {
			_, err := f.AuthenticateToken(ctx, s)
			return err
		}},
		{"an API token is not a host token", apiSecret, func(ctx context.Context, s string) error {
			_, err := f.AuthenticateHost(ctx, s)
			return err
		}},
		{"an unknown secret is not a host token", "0123456789abcdef0123456789abcdef", func(ctx context.Context, s string) error {
			_, err := f.AuthenticateHost(ctx, s)
			return err
		}},
		{"an empty secret is not an API token", "", func(ctx context.Context, s string) error {
			_, err := f.AuthenticateToken(ctx, s)
			return err
		}},
	}
	for _, tt := range rejects {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.auth(ctx, tt.secret); !errors.Is(err, ErrUnauthorized) {
				t.Errorf("err = %v, want ErrUnauthorized", err)
			}
		})
	}
}

func TestResolveHost(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	tests := []struct {
		name     string
		idOrName string
		wantID   string
		wantErr  bool
	}{
		{"by id", host.ID, host.ID, false},
		{"by name", "web-1", host.ID, false},
		{"an unknown name is not found", "web-2", "", true},
		{"an empty string is not found", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.ResolveHost(ctx, p, tt.idOrName)
			if tt.wantErr {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("err = %v, want store.ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveHost(%q): %v", tt.idOrName, err)
			}
			if got.ID != tt.wantID {
				t.Errorf("id = %q, want %q", got.ID, tt.wantID)
			}
		})
	}
}

func TestResolveCheck(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("claude")
	created, err := f.AddCheck(ctx, p, model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	tests := []struct {
		name     string
		idOrName string
		wantErr  bool
	}{
		{"by id", strconv.FormatInt(created.ID, 10), false},
		{"by name", "site", false},
		{"an unknown id is not found", "99", true},
		{"an unknown name is not found", "other", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.ResolveCheck(ctx, p, tt.idOrName)
			if tt.wantErr {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("err = %v, want store.ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveCheck(%q): %v", tt.idOrName, err)
			}
			if got.ID != created.ID {
				t.Errorf("id = %d, want %d", got.ID, created.ID)
			}
		})
	}
}

func TestCheckLifecycleEmitsActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	created, err := f.AddCheck(ctx, f.principal("claude"), model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	checks, err := f.Checks(ctx, f.principal(""))
	if err != nil {
		t.Fatalf("Checks: %v", err)
	}
	if len(checks) != 1 || checks[0].Name != "site" {
		t.Fatalf("Checks = %+v, want the one that was added", checks)
	}
	// A check that has not run yet carries no result, which is not an error.
	if checks[0].Latest != nil {
		t.Errorf("latest = %+v, want nil for a check that has not run", checks[0].Latest)
	}

	if err := f.DeleteCheck(ctx, f.principal("blagoj"), created.ID); err != nil {
		t.Fatalf("DeleteCheck: %v", err)
	}
	events := f.events.take()
	if len(events) != 2 {
		t.Fatalf("emitted %d events, want 2", len(events))
	}
	for i, want := range []string{"claude", "blagoj"} {
		if events[i].Kind != model.EventAction || events[i].Actor != want || events[i].Subject != "site" {
			t.Errorf("event %d = %+v, want an action on site by %s", i, events[i], want)
		}
	}
	if err := f.DeleteCheck(ctx, f.principal("blagoj"), created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want store.ErrNotFound", err)
	}
}

func TestCheckOffline(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.OfflineAfter = time.Minute })
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	f.ingest(t, host, report())
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventHostOnline}) {
		t.Fatalf("first report emitted %v, want host_online", got)
	}

	// Not yet silent enough.
	f.clock.advance(30 * time.Second)
	f.checkOffline(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Errorf("a host silent for 30s emitted %v, want nothing", got)
	}

	f.clock.advance(time.Minute)
	f.checkOffline(ctx)
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventHostOffline || events[0].Severity != model.Critical {
		t.Fatalf("emitted %+v, want one critical host_offline", events)
	}
	got, err := f.ResolveHost(ctx, p, host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if got.Online {
		t.Error("host is still online after checkOffline")
	}

	// Still silent, and already offline: a second pass says nothing.
	f.clock.advance(time.Minute)
	f.checkOffline(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Errorf("a second pass emitted %v, want nothing", got)
	}

	f.ingest(t, host, report())
	events = f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventHostOnline {
		t.Fatalf("emitted %+v, want one host_online", events)
	}
	if want := "web-1 is reporting again"; events[0].Message != want {
		t.Errorf("message = %q, want %q", events[0].Message, want)
	}
}

func TestPrune(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.Retention = 24 * time.Hour })
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())

	samples, _, err := f.Metrics(ctx, p, host.ID, time.Time{}, 0)
	if err != nil {
		t.Fatalf("Metrics: %v", err)
	}
	events, err := f.Events(ctx, p, store.EventFilter{})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(samples) != 1 || len(events) != 1 {
		t.Fatalf("before pruning: %d samples and %d events, want 1 and 1", len(samples), len(events))
	}

	f.clock.advance(48 * time.Hour)
	f.prune(ctx)

	samples, _, err = f.Metrics(ctx, p, host.ID, time.Time{}, 0)
	if err != nil {
		t.Fatalf("Metrics: %v", err)
	}
	events, err = f.Events(ctx, p, store.EventFilter{})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(samples) != 0 || len(events) != 0 {
		t.Errorf("after pruning: %d samples and %d events, want none", len(samples), len(events))
	}
	// Retention deletes history, never the host it belongs to.
	if _, err := f.ResolveHost(ctx, p, host.ID); err != nil {
		t.Errorf("ResolveHost after pruning: %v", err)
	}
}

// TestPruneTiers checks that the three retention windows act independently:
// a tier is pruned once its own cutoff has passed, whether or not the others
// have passed theirs yet.
func TestPruneTiers(t *testing.T) {
	f := newFixture(t, func(c *Config) {
		c.Retention = 30 * time.Minute
		c.Retention5m = 6 * time.Hour
		c.Retention1h = 20 * time.Hour
	})
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	// An hour boundary, so it is a five-minute boundary too: one instant that
	// both rollup stages fold cleanly rather than splitting a bucket.
	at := base.Truncate(time.Hour)
	if err := f.org.AddSample(ctx, host.ID, model.Sample{At: at, CPUPercent: 10}); err != nil {
		t.Fatalf("AddSample: %v", err)
	}

	f.clock.advance(20 * time.Minute)
	f.rollup(ctx) // raw -> samples_5m
	f.clock.advance(3 * time.Hour)
	f.rollup(ctx) // samples_5m -> samples_1h

	tierRows := func(t *testing.T, tier model.Tier) int {
		t.Helper()
		got, err := f.org.Samples(ctx, host.ID, time.Time{}, 0, tier)
		if err != nil {
			t.Fatalf("Samples(%s): %v", tier, err)
		}
		return len(got)
	}
	if n := tierRows(t, model.TierRaw); n != 1 {
		t.Fatalf("raw rows before pruning = %d, want 1", n)
	}
	if n := tierRows(t, model.Tier5m); n != 1 {
		t.Fatalf("5m rows before pruning = %d, want 1", n)
	}
	if n := tierRows(t, model.Tier1h); n != 1 {
		t.Fatalf("1h rows before pruning = %d, want 1", n)
	}

	// The bucket is now a little over three hours old: past the 30-minute
	// raw window, inside the 6-hour and 20-hour ones.
	f.prune(ctx)
	if n := tierRows(t, model.TierRaw); n != 0 {
		t.Errorf("raw rows after the first prune = %d, want 0", n)
	}
	if n := tierRows(t, model.Tier5m); n != 1 {
		t.Errorf("5m rows after the first prune = %d, want 1 (still inside its own window)", n)
	}
	if n := tierRows(t, model.Tier1h); n != 1 {
		t.Errorf("1h rows after the first prune = %d, want 1 (still inside its own window)", n)
	}

	// Now a little over seven hours old: past the 6-hour window too, still
	// inside the 20-hour one.
	f.clock.advance(4 * time.Hour)
	f.prune(ctx)
	if n := tierRows(t, model.Tier5m); n != 0 {
		t.Errorf("5m rows after the second prune = %d, want 0", n)
	}
	if n := tierRows(t, model.Tier1h); n != 1 {
		t.Errorf("1h rows after the second prune = %d, want 1 (still inside its own window)", n)
	}
}

// TestMetricsTier checks that Metrics picks the tier since falls into: raw
// inside the raw retention window, the 5-minute rollup inside that window,
// the hourly rollup beyond both, and raw again for the zero time, which
// means "no lower bound" and not "the beginning of time".
func TestMetricsTier(t *testing.T) {
	f := newFixture(t, func(c *Config) {
		c.Retention = time.Hour
		c.Retention5m = 24 * time.Hour
		c.Retention1h = 30 * 24 * time.Hour
	})
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())
	now := f.clock.Now()

	tests := []struct {
		name  string
		since time.Time
		want  model.Tier
	}{
		{"just inside the raw window", now.Add(-30 * time.Minute), model.TierRaw},
		{"just inside the 5-minute window", now.Add(-12 * time.Hour), model.Tier5m},
		{"beyond both windows", now.Add(-10 * 24 * time.Hour), model.Tier1h},
		{"no lower bound stays raw", time.Time{}, model.TierRaw},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, tier, err := f.Metrics(ctx, p, host.ID, tt.since, 0)
			if err != nil {
				t.Fatalf("Metrics: %v", err)
			}
			if tier != tt.want {
				t.Errorf("tier = %q, want %q", tier, tt.want)
			}
		})
	}
}

// TestRollupMarkSurvivesRestart stands the ticker's high-water mark in for a
// hub restart: a second Service, built fresh over the same store, knows
// nothing the first one learned in memory, so a rollup that does not
// re-process or lose the first one's bucket proves the mark -- not the
// Service -- is what a restart resumes from.
func TestRollupMarkSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	host := f.addHost(t, "web-1")
	bucket := base.Truncate(5 * time.Minute)
	if err := f.org.AddSample(ctx, host.ID, model.Sample{At: bucket, CPUPercent: 10}); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	f.clock.advance(rollup5mDelay + time.Minute)
	f.rollup(ctx)

	got, err := f.org.Samples(ctx, host.ID, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m) after the first Service's rollup: %v", err)
	}
	if len(got) != 1 || got[0].CPUPercent != 10 {
		t.Fatalf("samples_5m after the first rollup = %+v, want one bucket at cpu 10", got)
	}

	// The restart: a Service with no memory of the one above, over the same
	// store and the same (frozen) clock.
	second := New(f.st, Config{Clock: f.clock.Now}, nil)
	second.rollup(ctx)

	got, err = f.org.Samples(ctx, host.ID, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m) after the restarted Service's rollup: %v", err)
	}
	if len(got) != 1 || got[0].CPUPercent != 10 {
		t.Fatalf("samples_5m after the restart = %+v, want the same one bucket, unchanged", got)
	}
}

func TestRunStopsWithContext(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}

func TestParseSince(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    time.Time
		wantErr bool
	}{
		{"empty is no lower bound", "", time.Time{}, false},
		{"minutes", "30m", base.Add(-30 * time.Minute), false},
		{"hours", "24h", base.Add(-24 * time.Hour), false},
		{"days, which Go durations do not have", "7d", base.Add(-7 * 24 * time.Hour), false},
		{"a fractional day", "0.5d", base.Add(-12 * time.Hour), false},
		{"a signed duration still looks back", "-15m", base.Add(-15 * time.Minute), false},
		{"surrounding space", "  1h  ", base.Add(-time.Hour), false},
		{"an RFC 3339 time is itself", "2026-01-01T00:00:00Z", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), false},
		{"a bare number is an error", "42", time.Time{}, true},
		{"a bare d is an error", "d", time.Time{}, true},
		{"a word is an error", "yesterday", time.Time{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSince(tt.in, base)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseSince(%q) = %v, want an error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSince(%q): %v", tt.in, err)
			}
			if !got.Equal(tt.want) {
				t.Errorf("ParseSince(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestChecksBoundToAnApplicationFollowProjectReach(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	rows := f.earlier(t, f.addHost(t, "web-1"))
	owner := model.Principal{OrgID: f.orgID, User: &model.User{ID: "owner", Email: "owner"}, Role: model.RoleOwner,
		Reach: model.ReachAll()}
	member := model.Principal{OrgID: f.orgID, User: &model.User{ID: "m", Email: "m"}, Role: model.RoleOperator,
		Reach: model.ReachProjects(map[string]model.Role{rows.One.Project: model.RoleOperator})}
	viewer := model.Principal{OrgID: f.orgID, User: &model.User{ID: "v", Email: "v"}, Role: model.RoleOperator,
		Reach: model.ReachProjects(map[string]model.Role{rows.One.Project: model.RoleViewer})}
	shopApp, billingApp := rows.One.Application, rows.Two.Application
	bound := func(name, app string) model.Check {
		c, err := f.AddCheck(ctx, owner, model.Check{Name: name, URL: "https://example.com", IntervalSeconds: 60,
			TimeoutSeconds: 5, Enabled: true, ApplicationID: app})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	billingCheck := bound("billing-check", billingApp)
	events := func() int {
		evs, err := f.Events(ctx, owner, store.EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}

	t.Run("a member binds a check only to an application of a project it reaches", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			app     string
			wantErr error
		}{
			{"a reached project", shopApp, nil},
			{"another project", billingApp, store.ErrNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := events()
				_, err := f.AddCheck(ctx, member, model.Check{Name: "m-" + tc.name, URL: "https://example.com",
					IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true, ApplicationID: tc.app})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				wantEvents := before
				if tc.wantErr == nil {
					wantEvents++
				}
				if got := events(); got != wantEvents {
					t.Errorf("events = %d, want %d", got, wantEvents)
				}
			})
		}
		all, err := f.Checks(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range all {
			if c.Name == "m-another project" {
				t.Errorf("a refused check was stored: %+v", c)
			}
		}
	})

	t.Run("a viewer grant reads a bound check but cannot add or delete one", func(t *testing.T) {
		shopCheck := bound("shop-check", shopApp)
		before := events()
		_, err := f.AddCheck(ctx, viewer, model.Check{Name: "v-check", URL: "https://example.com",
			IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true, ApplicationID: shopApp})
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("AddCheck err = %v, want ErrForbidden", err)
		}
		if err := f.DeleteCheck(ctx, viewer, shopCheck.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("DeleteCheck err = %v, want ErrForbidden", err)
		}
		if got := events(); got != before {
			t.Errorf("a refused write recorded %d events", got-before)
		}
		if _, err := f.ResolveCheck(ctx, viewer, shopCheck.Name); err != nil {
			t.Errorf("ResolveCheck: %v", err)
		}
		if err := f.DeleteCheck(ctx, member, shopCheck.ID); err != nil {
			t.Errorf("an operator grant could not delete: %v", err)
		}
	})

	t.Run("the fleet overview lists only failing checks of reached projects", func(t *testing.T) {
		shopCheck := bound("shop-down", shopApp)
		for _, c := range []model.Check{shopCheck, billingCheck} {
			if err := f.org.AddCheckResult(ctx, model.CheckResult{CheckID: c.ID, At: f.clock.Now(), OK: false}); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			name string
			p    model.Principal
			want []string
		}{
			{"the owner", owner, []string{"billing-check", "shop-down"}},
			{"a member of shop", member, []string{"shop-down"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ov, err := f.FleetOverview(ctx, tc.p)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, c := range ov.ChecksDown {
					got = append(got, c.Name)
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Errorf("ChecksDown = %v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("a check bound to another project's application is invisible to a member", func(t *testing.T) {
		list, err := f.Checks(ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range list {
			if c.ID == billingCheck.ID {
				t.Errorf("Checks listed %+v", c)
			}
		}
		if _, err := f.ResolveCheck(ctx, member, billingCheck.Name); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveCheck err = %v, want ErrNotFound", err)
		}
		if _, err := f.CheckResults(ctx, member, billingCheck.ID, time.Time{}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("CheckResults err = %v, want ErrNotFound", err)
		}
		before := events()
		if err := f.DeleteCheck(ctx, member, billingCheck.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteCheck err = %v, want ErrNotFound", err)
		}
		if got := events(); got != before {
			t.Errorf("a refused delete wrote an event")
		}
		if _, err := f.ResolveCheck(ctx, owner, billingCheck.Name); err != nil {
			t.Errorf("the owner lost the check: %v", err)
		}
	})
}

func eventsOfKind(t *testing.T, f *fixture, kind string) []model.Event {
	t.Helper()
	events, err := f.org.Events(context.Background(), store.EventFilter{Kind: kind, Limit: 1000})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

// TestEmitWritesTheEventOfACancelledRequest: the act happened, so its event is kept although the caller went away.
func TestEmitWritesTheEventOfACancelledRequest(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.emit(ctx, f.orgID, model.Event{Kind: model.EventAction, Subject: "s", Message: "cancelled emit",
		Severity: model.Info, Actor: "a"})
	f.action(ctx, f.principal("a"), "s", "cancelled action")
	var got []string
	for _, e := range eventsOfKind(t, f, model.EventAction) {
		got = append(got, e.Message)
	}
	slices.Sort(got)
	if want := []string{"cancelled action", "cancelled emit"}; !slices.Equal(got, want) {
		t.Errorf("stored %q, want %q", got, want)
	}
}
