package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const testQuiet = time.Hour

// restartReport is a report whose unit api.service and container api carry the given rises.
func restartReport(unitRise, containerRise int) model.Report {
	r := report()
	u := unit("api.service", "active", "running")
	u.RestartsSince = unitRise
	r.Units = []model.Unit{u}
	r.ContainerSamples = []model.ContainerSample{{ContainerID: "c0ffee", Name: "api", RestartsSince: containerRise}}
	return r
}

func TestIngestRestarts(t *testing.T) {
	type step struct {
		after           time.Duration
		unitsFailed     bool
		contsFailed     bool
		restartsUnknown bool
		unit, cont      int
		wantUnit        []string
		wantContainer   []string
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"a rise opens, a crash loop repeats", []step{
			{unit: 2, wantUnit: []string{model.EventUnitRestarted}},
			{after: 10 * time.Second, unit: 1, wantUnit: []string{model.EventUnitRestarted}},
		}},
		{"a unit settles after the quiet window", []step{
			{unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: testQuiet, wantUnit: []string{model.EventUnitSteady}},
			{after: time.Minute},
		}},
		{"a report inside the window says nothing", []step{
			{unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: testQuiet - time.Second},
		}},
		{"a rise inside the window restarts the clock", []step{
			{unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: 40 * time.Minute, unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: 40 * time.Minute},
			{after: 20 * time.Minute, wantUnit: []string{model.EventUnitSteady}},
		}},
		{"a container opens and settles", []step{
			{cont: 1, wantContainer: []string{model.EventContainerRestarted}},
			{after: 5 * time.Minute, cont: 3, wantContainer: []string{model.EventContainerRestarted}},
			{after: testQuiet, wantContainer: []string{model.EventContainerSteady}},
			{after: time.Minute},
		}},
		{"a report whose unit lookup failed settles no unit", []step{
			{unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: testQuiet, unitsFailed: true},
			{after: time.Minute, wantUnit: []string{model.EventUnitSteady}},
		}},
		{"a report whose restart read failed settles no unit until a good one", []step{
			{unit: 1, wantUnit: []string{model.EventUnitRestarted}},
			{after: testQuiet, restartsUnknown: true},
			{after: time.Minute, restartsUnknown: true},
			{after: time.Minute, wantUnit: []string{model.EventUnitSteady}},
		}},
		{"a report whose container lookup failed settles no container", []step{
			{cont: 1, wantContainer: []string{model.EventContainerRestarted}},
			{after: testQuiet, contsFailed: true},
			{after: time.Minute, wantContainer: []string{model.EventContainerSteady}},
		}},
		{"a container inside the window says nothing", []step{
			{cont: 1, wantContainer: []string{model.EventContainerRestarted}},
			{after: testQuiet - time.Second},
		}},
		{"a unit and a container settle independently", []step{
			{unit: 1, cont: 1,
				wantUnit: []string{model.EventUnitRestarted}, wantContainer: []string{model.EventContainerRestarted}},
			{after: 30 * time.Minute, cont: 1, wantContainer: []string{model.EventContainerRestarted}},
			{after: 30 * time.Minute, wantUnit: []string{model.EventUnitSteady}},
			{after: 30 * time.Minute, wantContainer: []string{model.EventContainerSteady}},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.RestartQuiet = testQuiet })
			host := f.addHost(t, "web-1")
			f.ingest(t, host, restartReport(0, 0))
			f.events.take()
			for i, s := range tc.steps {
				f.clock.advance(s.after)
				rep := restartReport(s.unit, s.cont)
				if s.unitsFailed {
					rep.Units, rep.UnitsFailed = []model.Unit{}, true
				}
				rep.RestartsUnknown = s.restartsUnknown
				if s.contsFailed {
					rep.Containers, rep.ContainerSamples = []model.Container{}, []model.ContainerSample{}
					rep.ContainersFailed = true
				}
				f.ingest(t, host, rep)
				var gotUnit, gotContainer []string
				for _, e := range f.events.take() {
					switch e.Kind {
					case model.EventUnitRestarted, model.EventUnitSteady:
						gotUnit = append(gotUnit, e.Kind)
						if e.Subject != "api.service" || e.HostID != host.ID {
							t.Errorf("step %d: %s event = %+v, want subject api.service on the host", i, e.Kind, e)
						}
					case model.EventContainerRestarted, model.EventContainerSteady:
						gotContainer = append(gotContainer, e.Kind)
						if e.Subject != "api" {
							t.Errorf("step %d: %s subject = %q, want api", i, e.Kind, e.Subject)
						}
					default:
						t.Errorf("step %d: unexpected event %+v", i, e)
					}
				}
				if !reflect.DeepEqual(gotUnit, s.wantUnit) {
					t.Errorf("step %d: unit events = %v, want %v", i, gotUnit, s.wantUnit)
				}
				if !reflect.DeepEqual(gotContainer, s.wantContainer) {
					t.Errorf("step %d: container events = %v, want %v", i, gotContainer, s.wantContainer)
				}
			}
		})
	}
}

func TestIngestRestartSeverities(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.RestartQuiet = testQuiet })
	host := f.addHost(t, "web-1")
	f.ingest(t, host, restartReport(2, 1))
	want := map[string]model.Severity{
		model.EventUnitRestarted: model.Warning, model.EventContainerRestarted: model.Warning,
	}
	got := map[string]model.Severity{}
	for _, e := range f.events.take() {
		if e.Kind != model.EventHostOnline {
			got[e.Kind] = e.Severity
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("severities = %v, want %v", got, want)
	}
	f.clock.advance(testQuiet)
	f.ingest(t, host, restartReport(0, 0))
	for _, e := range f.events.take() {
		if e.Severity != model.Info {
			t.Errorf("%s severity = %v, want info", e.Kind, e.Severity)
		}
	}
}

// notifying is a service over st with a real notifier.
func notifying(t *testing.T, st *store.Store, c *clock) *Service {
	t.Helper()
	notifier, err := alert.New(st, alert.Config{Clock: c.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	return New(st, Config{Clock: c.Now, RestartQuiet: testQuiet}, notifier)
}

func webhookCounting(t *testing.T, org *store.OrgStore) *atomic.Int32 {
	t.Helper()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		posts.Add(1)
	}))
	t.Cleanup(srv.Close)
	ch, err := org.AddChannel(context.Background(), model.Channel{
		Name: "hook", Kind: model.ChannelWebhook, Config: map[string]string{"url": srv.URL}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(context.Background(), model.Route{ChannelID: ch.ID, MinSeverity: model.Info}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	return &posts
}

func openKinds(t *testing.T, org *store.OrgStore) []string {
	t.Helper()
	open, err := org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	kinds := []string{}
	for _, a := range open {
		kinds = append(kinds, a.Kind)
	}
	return kinds
}

func TestRestartAlertNotifiesOnce(t *testing.T) {
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	posts := webhookCounting(t, org)
	svc := notifying(t, st, c)
	host, _, err := org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	ingest := func(r model.Report) {
		t.Helper()
		if _, err := svc.Ingest(context.Background(), host, r); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
	}

	ingest(restartReport(0, 0))
	steps := []struct {
		name      string
		after     time.Duration
		unitRise  int
		wantPosts int32
		wantOpen  []string
	}{
		{"the first rise opens and notifies", 0, 1, 1, []string{model.EventUnitRestarted}},
		{"the second rise is silent", 10 * time.Second, 1, 1, []string{model.EventUnitRestarted}},
		{"inside the window nothing changes", 30 * time.Minute, 0, 1, []string{model.EventUnitRestarted}},
		{"the quiet window resolves and notifies", testQuiet, 0, 2, []string{}},
	}
	for _, s := range steps {
		c.advance(s.after)
		ingest(restartReport(s.unitRise, 0))
		if got := posts.Load(); got != s.wantPosts {
			t.Errorf("%s: posts = %d, want %d", s.name, got, s.wantPosts)
		}
		if got := openKinds(t, org); !reflect.DeepEqual(got, s.wantOpen) {
			t.Errorf("%s: open alerts = %v, want %v", s.name, got, s.wantOpen)
		}
	}
}

func TestRestartAlertSurvivesAHubRestart(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		subject string
		report  func(rise int) model.Report
		steady  string
	}{
		{"a unit alert", model.EventUnitRestarted, "api.service",
			func(n int) model.Report { return restartReport(n, 0) }, model.EventUnitSteady},
		{"a container alert", model.EventContainerRestarted, "api",
			func(n int) model.Report { return restartReport(0, n) }, model.EventContainerSteady},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := storetest.Open(t)
			c := &clock{now: base}
			st.Clock = c.Now
			o, err := st.AddOrganization(context.Background(), "fixture")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			org := st.Org(o.ID)
			host, _, err := org.AddHost(context.Background(), "web-1")
			if err != nil {
				t.Fatalf("AddHost: %v", err)
			}
			ctx := context.Background()
			notifier, err := alert.New(st, alert.Config{Clock: c.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			before := New(st, Config{Clock: c.Now, RestartQuiet: testQuiet}, notifier)
			if _, err := before.Ingest(ctx, host, tc.report(1)); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			if got := openKinds(t, org); !reflect.DeepEqual(got, []string{tc.kind}) {
				t.Fatalf("open alerts = %v, want [%s]", got, tc.kind)
			}

			// The hub restarts three quarters of a window later: a fresh Service has no memory of the rise.
			c.advance(45 * time.Minute)
			after := New(st, Config{Clock: c.Now, RestartQuiet: testQuiet}, notifier)
			ingest := func(r model.Report) {
				t.Helper()
				if _, err := after.Ingest(ctx, host, r); err != nil {
					t.Fatalf("Ingest: %v", err)
				}
			}
			ingest(tc.report(0))
			c.advance(testQuiet - time.Minute)
			ingest(tc.report(0))
			if got := openKinds(t, org); !reflect.DeepEqual(got, []string{tc.kind}) {
				t.Errorf("a report before the window ends: open alerts = %v, want [%s]", got, tc.kind)
			}
			c.advance(time.Minute)
			ingest(tc.report(0))
			if got := openKinds(t, org); len(got) != 0 {
				t.Errorf("a window after the first report: open alerts = %v, want none", got)
			}
		})
	}
}

func TestRestartSteadyRetriesAfterAStoreFailure(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.RestartQuiet = testQuiet })
	host := f.addHost(t, "web-1")
	f.ingest(t, host, restartReport(0, 0))
	f.ingest(t, host, restartReport(1, 1))
	f.events.take()

	f.clock.advance(testQuiet)
	refused, cancel := context.WithCancel(context.Background())
	cancel()
	f.diffRestarts(refused, host, restartReport(0, 0), f.clock.Now())
	if got := f.events.take(); len(got) != 0 {
		t.Fatalf("events after a refused store write = %+v, want none", got)
	}

	f.clock.advance(time.Minute)
	f.ingest(t, host, restartReport(0, 0))
	got := map[string]bool{}
	for _, e := range f.events.take() {
		got[e.Kind] = true
	}
	if !got[model.EventUnitSteady] || !got[model.EventContainerSteady] {
		t.Errorf("events on the next report = %v, want both steady events", got)
	}
}

// failingFirstSteady drops the first steady event it is handed, as a resolve that failed would.
type failingFirstSteady struct {
	EventHandler
	failed bool
}

func (h *failingFirstSteady) Handle(ctx context.Context, orgID string, e model.Event) error {
	if e.Kind == model.EventUnitSteady && !h.failed {
		h.failed = true
		return errors.New("resolve refused")
	}
	return h.EventHandler.Handle(ctx, orgID, e)
}

func TestRestartSteadyKeptWhileTheAlertStaysOpen(t *testing.T) {
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	posts := webhookCounting(t, org)
	notifier, err := alert.New(st, alert.Config{Clock: c.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	svc := New(st, Config{Clock: c.Now, RestartQuiet: testQuiet}, &failingFirstSteady{EventHandler: notifier})
	host, _, err := org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	ingest := func(r model.Report) {
		t.Helper()
		if _, err := svc.Ingest(context.Background(), host, r); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
	}

	ingest(restartReport(0, 0))
	ingest(restartReport(1, 0))
	c.advance(testQuiet)
	ingest(restartReport(0, 0))
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventUnitRestarted}) {
		t.Fatalf("after the failed resolve: open alerts = %v, want the restart alert", got)
	}

	c.advance(time.Minute)
	ingest(restartReport(0, 0))
	if got := openKinds(t, org); len(got) != 0 {
		t.Errorf("after the retry: open alerts = %v, want none", got)
	}
	if got := posts.Load(); got != 2 {
		t.Errorf("posts = %d, want 2 (opened, resolved)", got)
	}
}
