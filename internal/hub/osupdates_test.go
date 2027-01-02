package hub

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const (
	testSecurityMax = 48 * time.Hour
	testRebootMax   = 24 * time.Hour
)

func osKinds(events []model.Event) []string {
	var kinds []string
	for _, e := range events {
		switch e.Kind {
		case model.EventUpdatesPending, model.EventUpdatesApplied, model.EventRebootPending, model.EventRebootDone:
			kinds = append(kinds, e.Kind)
		}
	}
	return kinds
}

func ago(now time.Time, d *time.Duration) *time.Time {
	if d == nil {
		return nil
	}
	t := now.Add(-*d)
	return &t
}

func dur(d time.Duration) *time.Duration { return &d }

// osReport is report with an os_updates whose two times are the given distances before now.
func osReport(now time.Time, sec, reb *time.Duration) model.Report {
	r := report()
	r.OSUpdates = &model.OSUpdates{
		Pending: new(9), Security: new(3), SecuritySince: ago(now, sec), RebootRequiredSince: ago(now, reb),
		RebootPackages: []string{"linux-image-6.8.0-50-generic"}, CheckedAt: new(now),
	}
	return r
}

// osNotifying is a service over st with the test windows, whose handler is a real notifier that records every event.
func osNotifying(t *testing.T, f *fixture, handler func(EventHandler) EventHandler) *Service {
	t.Helper()
	notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	var h EventHandler = notifier
	if handler != nil {
		h = handler(h)
	}
	return New(f.st, Config{Clock: f.clock.Now, SecurityUpdatesMax: testSecurityMax, RebootMax: testRebootMax},
		&recordingNotifier{recorder: f.events, EventHandler: h})
}

func TestIngestOSUpdates(t *testing.T) {
	type step struct {
		after time.Duration
		noOS  bool
		unk   bool           // the agent does not know the update counts: pending, security and security_since are null
		sec   *time.Duration // how long ago security_since was; nil is null
		reb   *time.Duration
		want  []string
		open  []string // the alerts open afterwards
	}
	pending, applied := model.EventUpdatesPending, model.EventUpdatesApplied
	reboot, done := model.EventRebootPending, model.EventRebootDone
	tests := []struct {
		name  string
		steps []step
	}{
		{"security updates inside the window say nothing", []step{
			{sec: dur(testSecurityMax)},
			{after: time.Hour, sec: dur(testSecurityMax)},
		}},
		{"security updates one tick past the window open once", []step{
			{sec: dur(testSecurityMax + time.Nanosecond), want: []string{pending}, open: []string{pending}},
			{after: time.Minute, sec: dur(testSecurityMax + time.Minute), open: []string{pending}},
		}},
		{"a required reboot has its own window", []step{
			{sec: dur(testRebootMax + time.Hour), reb: dur(testRebootMax)},
			{after: time.Nanosecond, sec: dur(testRebootMax + time.Hour), reb: dur(testRebootMax + time.Nanosecond),
				want: []string{reboot}, open: []string{reboot}},
		}},
		{"both open together and resolve apart", []step{
			{sec: dur(testSecurityMax + time.Hour), reb: dur(testRebootMax + time.Hour),
				want: []string{pending, reboot}, open: []string{pending, reboot}},
			{after: time.Minute, reb: dur(testRebootMax + time.Hour), want: []string{applied}, open: []string{reboot}},
			{after: time.Minute, want: []string{done}},
			{after: time.Minute},
		}},
		{"updates applied after the alert opened resolves it once", []step{
			{sec: dur(testSecurityMax + time.Hour), want: []string{pending}, open: []string{pending}},
			{after: time.Minute, want: []string{applied}},
			{after: time.Minute},
		}},
		{"null times with nothing open say nothing", []step{{}, {after: time.Minute}}},
		{"a report without os_updates leaves the alerts as they are", []step{
			{sec: dur(testSecurityMax + time.Hour), reb: dur(testRebootMax + time.Hour),
				want: []string{pending, reboot}, open: []string{pending, reboot}},
			{after: time.Minute, noOS: true, open: []string{pending, reboot}},
			{after: time.Minute, noOS: true, open: []string{pending, reboot}},
			{after: time.Minute, want: []string{applied, done}},
		}},
		{"unknown counts leave an open updates alert as it is until they are known again", []step{
			{sec: dur(testSecurityMax + time.Hour), want: []string{pending}, open: []string{pending}},
			{after: time.Minute, unk: true, open: []string{pending}},
			{after: time.Minute, unk: true, open: []string{pending}},
			{after: time.Minute, want: []string{applied}},
		}},
		{"unknown counts do not resolve nor open the updates alert, and the reboot alert goes on", []step{
			{unk: true, reb: dur(testRebootMax + time.Hour), want: []string{reboot}, open: []string{reboot}},
			{after: time.Minute, unk: true, reb: dur(testRebootMax + time.Hour), open: []string{reboot}},
		}},
		{"a cause that returns after resolving opens again past its window", []step{
			{sec: dur(testSecurityMax + time.Hour), want: []string{pending}, open: []string{pending}},
			{after: time.Minute, want: []string{applied}},
			{after: time.Minute, sec: dur(testSecurityMax + time.Hour), want: []string{pending}, open: []string{pending}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.Service = osNotifying(t, f, nil)
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				f.clock.advance(s.after)
				r := osReport(f.clock.Now(), s.sec, s.reb)
				if s.noOS {
					r = report()
				}
				if s.unk {
					r.OSUpdates.Pending, r.OSUpdates.Security, r.OSUpdates.SecuritySince = nil, nil, nil
				}
				f.ingest(t, host, r)
				events := f.events.take()
				if got := osKinds(events); !reflect.DeepEqual(got, s.want) {
					t.Errorf("step %d: events = %v, want %v", i, got, s.want)
				}
				for _, e := range events {
					if (e.Kind == pending || e.Kind == reboot) && (e.Severity != model.Warning || e.Subject != "" || e.Message == "") {
						t.Errorf("step %d: opener = %+v, want a warning with no subject and a message", i, e)
					}
					if (e.Kind == applied || e.Kind == done) && (e.Severity != model.Info || e.Subject != "") {
						t.Errorf("step %d: resolver = %+v, want info with no subject", i, e)
					}
				}
				open := openKinds(t, f.org)
				if len(open) == 0 {
					open = nil
				}
				if !sameSet(open, s.open) {
					t.Errorf("step %d: open alerts = %v, want %v", i, open, s.open)
				}
			}
		})
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, k := range a {
		seen[k]++
	}
	for _, k := range b {
		seen[k]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestOSUpdatesDefaultWindows(t *testing.T) {
	f := newFixture(t)
	f.Service = New(f.st, Config{Clock: f.clock.Now}, f.events)
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())
	f.events.take()
	f.ingest(t, host, osReport(f.clock.Now(), dur(168*time.Hour), dur(168*time.Hour)))
	if got := osKinds(f.events.take()); got != nil {
		t.Fatalf("events at exactly 168h = %v, want none", got)
	}
	f.clock.advance(time.Minute)
	f.ingest(t, host, osReport(f.clock.Now(), dur(168*time.Hour+time.Minute), dur(168*time.Hour+time.Minute)))
	want := []string{model.EventUpdatesPending, model.EventRebootPending}
	if got := osKinds(f.events.take()); !reflect.DeepEqual(got, want) {
		t.Errorf("events past 168h = %v, want %v", got, want)
	}
}

// failingOSEvent fails the first event of the given kind it is handed, as a handler that failed would.
type failingOSEvent struct {
	EventHandler
	kind   string
	failed bool
}

func (h *failingOSEvent) Handle(ctx context.Context, orgID string, e model.Event) error {
	if e.Kind == h.kind && !h.failed {
		h.failed = true
		return errors.New("handler refused")
	}
	return h.EventHandler.Handle(ctx, orgID, e)
}

func TestOSUpdatesFailedEventWrite(t *testing.T) {
	past := dur(testSecurityMax + time.Hour)
	tests := []struct {
		name     string
		fail     string
		sec      *time.Duration
		wantOpen []string
	}{
		{"an opener that failed is raised again", model.EventUpdatesPending, past, []string{model.EventUpdatesPending}},
		{"a resolver that failed is sent again", model.EventUpdatesApplied, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.Service = osNotifying(t, f, func(h EventHandler) EventHandler {
				return &failingOSEvent{EventHandler: h, kind: tt.fail}
			})
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()

			// An opener that fails leaves nothing open; a resolver that fails leaves the opener open.
			f.ingest(t, host, osReport(f.clock.Now(), past, nil))
			if tt.fail == model.EventUpdatesApplied {
				if got := openKinds(t, f.org); !reflect.DeepEqual(got, []string{model.EventUpdatesPending}) {
					t.Fatalf("after the opener: open alerts = %v", got)
				}
				f.clock.advance(time.Minute)
				f.ingest(t, host, osReport(f.clock.Now(), nil, nil))
				if got := openKinds(t, f.org); !reflect.DeepEqual(got, []string{model.EventUpdatesPending}) {
					t.Fatalf("after the failed resolver: open alerts = %v, want it still open", got)
				}
			} else if got := openKinds(t, f.org); len(got) != 0 {
				t.Fatalf("after the failed opener: open alerts = %v, want none", got)
			}
			f.events.take()

			f.clock.advance(time.Minute)
			f.ingest(t, host, osReport(f.clock.Now(), tt.sec, nil))
			if tt.sec != nil {
				f.ingest(t, host, osReport(f.clock.Now(), tt.sec, nil))
			}
			if got := openKinds(t, f.org); !sameSet(got, tt.wantOpen) {
				t.Errorf("after the retry: open alerts = %v, want %v", got, tt.wantOpen)
			}
			if got, want := len(osKinds(f.events.take())), 1; got != want {
				t.Errorf("events on the retry = %d, want %d (one retry, then silence)", got, want)
			}
		})
	}
}

func TestOSUpdatesSurviveAHubRestart(t *testing.T) {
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
	// A fresh service over the same store is a hub that restarted: it has no memory but the alerts' own rows.
	hub := func(securityMax time.Duration) (*Service, *recorder) {
		notifier, err := alert.New(st, alert.Config{Clock: c.Now})
		if err != nil {
			t.Fatalf("alert.New: %v", err)
		}
		rec := &recorder{}
		return New(st, Config{Clock: c.Now, SecurityUpdatesMax: securityMax, RebootMax: testRebootMax},
			&recordingNotifier{recorder: rec, EventHandler: notifier}), rec
	}
	ingest := func(svc *Service, r model.Report) {
		t.Helper()
		if _, err := svc.Ingest(ctx, host, r); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
	}

	t.Run("with both alerts open", func(t *testing.T) {
		before, _ := hub(testSecurityMax)
		past := dur(testSecurityMax + time.Hour)
		ingest(before, osReport(c.Now(), past, past))
		if got := openKinds(t, org); !sameSet(got, []string{model.EventUpdatesPending, model.EventRebootPending}) {
			t.Fatalf("open alerts = %v, want both", got)
		}

		after, rec := hub(testSecurityMax)
		c.advance(time.Minute)
		ingest(after, osReport(c.Now(), past, past))
		if got := osKinds(rec.take()); got != nil {
			t.Errorf("events after the restart = %v, want no second opener", got)
		}
		c.advance(time.Minute)
		ingest(after, osReport(c.Now(), nil, past))
		if got := osKinds(rec.take()); !reflect.DeepEqual(got, []string{model.EventUpdatesApplied}) {
			t.Errorf("events when updates were applied = %v", got)
		}
		c.advance(time.Minute)
		ingest(after, osReport(c.Now(), nil, nil))
		if got := osKinds(rec.take()); !reflect.DeepEqual(got, []string{model.EventRebootDone}) {
			t.Errorf("events when the reboot was done = %v", got)
		}
		if got := openKinds(t, org); len(got) != 0 {
			t.Errorf("open alerts = %v, want none", got)
		}
	})

	t.Run("with none open the agent's time keeps the clock", func(t *testing.T) {
		svc, rec := hub(7 * 24 * time.Hour)
		since := c.Now().Add(-5 * 24 * time.Hour)
		r := osReport(c.Now(), nil, nil)
		r.OSUpdates.SecuritySince = &since
		ingest(svc, r)
		if got := osKinds(rec.take()); got != nil {
			t.Fatalf("events at five days of a seven-day window = %v, want none", got)
		}
		c.advance(2*24*time.Hour - time.Second)
		r.OSUpdates.CheckedAt = new(c.Now())
		ingest(svc, r)
		if got := osKinds(rec.take()); got != nil {
			t.Fatalf("events a second short of the window = %v, want none", got)
		}
		c.advance(2 * time.Second)
		ingest(svc, r)
		if got := osKinds(rec.take()); !reflect.DeepEqual(got, []string{model.EventUpdatesPending}) {
			t.Errorf("events past the window = %v, want updates_pending", got)
		}
	})
}

func TestOSUpdatesSSHHostRaisesNothing(t *testing.T) {
	f := newFixture(t)
	f.Service = osNotifying(t, f, nil)
	host := f.addSSHHost(t, "ssh-1")
	f.ingest(t, host, report())
	f.clock.advance(30 * 24 * time.Hour)
	f.ingest(t, host, report())
	if got := osKinds(f.events.take()); got != nil {
		t.Errorf("events = %v, want none", got)
	}
	if got := openKinds(t, f.org); len(got) != 0 {
		t.Errorf("open alerts = %v, want none", got)
	}
	hosts, err := f.ListHosts(context.Background(), model.Principal{OrgID: f.orgID, Reach: model.ReachAll()})
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	for _, h := range hosts {
		if h.OSUpdates != nil {
			t.Errorf("host %s os_updates = %+v, want nil", h.Name, h.OSUpdates)
		}
	}
}

// A comparison that fails ends the report early; what it said about updates is kept all the same.
func TestOSUpdatesAreKeptWhenAComparisonFails(t *testing.T) {
	f := newFixture(t)
	f.Service = osNotifying(t, f, nil)
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())

	storetest.Exec(t, f.st, `ALTER TABLE units RENAME TO units_gone`)
	r := osReport(f.clock.Now(), dur(time.Hour), nil)
	r.Systemd = true
	r.Units = []model.Unit{unit("nginx.service", "active", "running")}
	if _, err := f.Ingest(context.Background(), host, r); err == nil {
		t.Fatal("Ingest succeeded, want the units' comparison to fail")
	}
	storetest.Exec(t, f.st, `ALTER TABLE units_gone RENAME TO units`)

	p := model.Principal{OrgID: f.orgID, Reach: model.ReachAll()}
	h, err := f.ResolveHost(context.Background(), p, "web-1")
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if h.OSUpdates == nil || *h.OSUpdates.Security != 3 {
		t.Errorf("os_updates = %+v, want the failed report's", h.OSUpdates)
	}
}

func TestHostCarriesItsLastOSUpdates(t *testing.T) {
	f := newFixture(t)
	f.Service = osNotifying(t, f, nil)
	p := model.Principal{OrgID: f.orgID, Reach: model.ReachAll()}
	host := f.addHost(t, "web-1")
	other := f.addHost(t, "web-2")
	f.ingest(t, host, report())

	read := func(idOrName string) *model.OSUpdates {
		t.Helper()
		h, err := f.ResolveHost(context.Background(), p, idOrName)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		return h.OSUpdates
	}
	if got := read("web-1"); got != nil {
		t.Fatalf("before a report with os_updates: %+v, want nil", got)
	}
	f.ingest(t, host, osReport(f.clock.Now(), dur(time.Hour), nil))
	got := read("web-1")
	if got == nil || *got.Security != 3 || got.SecuritySince == nil || got.RebootRequiredSince != nil {
		t.Fatalf("by name: %+v, want security 3 with a security_since and no reboot", got)
	}
	if byID := read(host.ID); !reflect.DeepEqual(byID, got) {
		t.Errorf("by id: %+v, want %+v", byID, got)
	}
	if read("web-2") != nil {
		t.Error("another host carries the first host's os_updates")
	}
	f.ingest(t, host, report())
	if got := read("web-1"); got == nil || *got.Security != 3 {
		t.Errorf("after a report without os_updates: %+v, want the last one kept", got)
	}
	hosts, err := f.ListHosts(context.Background(), p)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	for _, h := range hosts {
		if h.ID == host.ID && (h.OSUpdates == nil || *h.OSUpdates.Security != 3) {
			t.Errorf("ListHosts os_updates = %+v, want security 3", h.OSUpdates)
		}
		if h.ID == other.ID && h.OSUpdates != nil {
			t.Errorf("ListHosts other os_updates = %+v, want nil", h.OSUpdates)
		}
	}
}
