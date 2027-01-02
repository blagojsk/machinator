package hub

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func timerKinds(events []model.Event) []string {
	var kinds []string
	for _, e := range events {
		if e.Kind == model.EventTimersUnknown || e.Kind == model.EventTimersKnown {
			kinds = append(kinds, e.Kind)
		}
	}
	return kinds
}

// recordingNotifier records each event and hands it to a real notifier, so the alert a raise opens is on disk.
type recordingNotifier struct {
	*recorder
	EventHandler
}

func (n *recordingNotifier) Handle(ctx context.Context, orgID string, e model.Event) error {
	_ = n.recorder.Handle(ctx, orgID, e)
	return n.EventHandler.Handle(ctx, orgID, e)
}

func TestIngestTimersUnknown(t *testing.T) {
	type step struct {
		after   time.Duration
		unknown []string
		noInit  bool
		failed  bool
		want    []string
	}
	names := []string{"backup.timer", "backup.service"}
	tests := []struct {
		name  string
		steps []step
	}{
		{"unknown for less than the window says nothing", []step{
			{unknown: names},
			{after: testQuiet - time.Second, unknown: names},
		}},
		{"unknown for the window raises once", []step{
			{unknown: names},
			{after: testQuiet, unknown: names, want: []string{model.EventTimersUnknown}},
			{after: time.Minute, unknown: names},
		}},
		{"a clean report restarts the clock", []step{
			{unknown: names},
			{after: testQuiet - time.Second},
			{after: time.Second, unknown: names},
			{after: testQuiet - time.Second, unknown: names},
		}},
		{"a clean report after the alert resolves it once", []step{
			{unknown: names},
			{after: testQuiet, unknown: names, want: []string{model.EventTimersUnknown}},
			{after: time.Second, want: []string{model.EventTimersKnown}},
			{after: time.Second},
		}},
		{"a report without systemd does not resolve it", []step{
			{unknown: names},
			{after: testQuiet, unknown: names, want: []string{model.EventTimersUnknown}},
			{after: time.Second, noInit: true},
			{after: time.Second, want: []string{model.EventTimersKnown}},
		}},
		{"a failed unit list says nothing", []step{
			{unknown: names},
			{after: testQuiet, unknown: names, want: []string{model.EventTimersUnknown}},
			{after: time.Second, failed: true},
			{after: time.Second, want: []string{model.EventTimersKnown}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.RestartQuiet = testQuiet })
			notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			f.Service = New(f.st, Config{Clock: f.clock.Now, RestartQuiet: testQuiet},
				&recordingNotifier{recorder: f.events, EventHandler: notifier})
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				f.clock.advance(s.after)
				r := report()
				r.UnitsUnknown = s.unknown
				r.Systemd = !s.noInit
				r.UnitsFailed = s.failed
				f.ingest(t, host, r)
				events := f.events.take()
				if got := timerKinds(events); !reflect.DeepEqual(got, s.want) {
					t.Errorf("step %d: timer events = %v, want %v", i, got, s.want)
				}
				for _, e := range events {
					if e.Kind == model.EventTimersUnknown &&
						(e.Subject != "" || !strings.Contains(e.Message, "backup.service, backup.timer") ||
							e.Severity != model.Warning) {
						t.Errorf("step %d: event = %+v, want warning, no subject, the unknown units named", i, e)
					}
				}
			}
		})
	}
}

func TestTimersAlertSurvivesAHubRestart(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(ctx, "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	before := notifying(t, st, c)
	r := report()
	r.UnitsUnknown = []string{"backup.timer"}
	if _, err := before.Ingest(ctx, host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	c.advance(testQuiet)
	if _, err := before.Ingest(ctx, host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventTimersUnknown}) {
		t.Fatalf("open alerts = %v, want timers_unknown", got)
	}

	after := notifying(t, st, c)
	c.advance(time.Minute)
	if _, err := after.Ingest(ctx, host, report()); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); len(got) != 0 {
		t.Errorf("open alerts after the first report to the new hub = %v, want none", got)
	}
}

// failingFirstTimersUnknown fails the first timers_unknown event it is handed, as a handler that failed would; with
// cancel set it also cancels the report's context, so the alert list cannot be read after the failed raise.
type failingFirstTimersUnknown struct {
	EventHandler
	cancel context.CancelFunc
	failed bool
}

func (h *failingFirstTimersUnknown) Handle(ctx context.Context, orgID string, e model.Event) error {
	if e.Kind == model.EventTimersUnknown && !h.failed {
		h.failed = true
		if h.cancel != nil {
			h.cancel()
		}
		return errors.New("raise refused")
	}
	return h.EventHandler.Handle(ctx, orgID, e)
}

func TestTimersUnknownRaisedAgainAfterAFailedHandler(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unreadable bool
	}{
		{"the alert list is read", false},
		{"the alert list cannot be read", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := storetest.Open(t)
			c := &clock{now: base}
			st.Clock = c.Now
			o, err := st.AddOrganization(ctx, "fixture")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			org := st.Org(o.ID)
			notifier, err := alert.New(st, alert.Config{Clock: c.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			handler := &failingFirstTimersUnknown{EventHandler: notifier}
			svc := New(st, Config{Clock: c.Now, RestartQuiet: testQuiet}, handler)
			host, _, err := org.AddHost(ctx, "web-1")
			if err != nil {
				t.Fatalf("AddHost: %v", err)
			}
			r := report()
			r.UnitsUnknown = []string{"backup.timer"}
			ingest := func(ctx context.Context) {
				t.Helper()
				if _, err := svc.Ingest(ctx, host, r); err != nil && ctx.Err() == nil {
					t.Fatalf("Ingest: %v", err)
				}
			}

			ingest(ctx)
			c.advance(testQuiet)
			raise, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.unreadable {
				handler.cancel = cancel
			}
			ingest(raise)
			if got := openKinds(t, org); len(got) != 0 {
				t.Fatalf("after the failed raise: open alerts = %v, want none", got)
			}
			c.advance(time.Minute)
			ingest(ctx)
			if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventTimersUnknown}) {
				t.Errorf("after the retry: open alerts = %v, want timers_unknown", got)
			}
		})
	}
}
