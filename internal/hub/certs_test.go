package hub

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

const certName = "shop.example.com"

func certKinds(events []model.Event) []string {
	kinds := []string{}
	for _, e := range events {
		switch e.Kind {
		case model.EventCertExpiring, model.EventCertRenewed, model.EventCertInvalid, model.EventCertValid:
			kinds = append(kinds, e.Kind)
		}
	}
	return kinds
}

// leaving is a certificate that verified and has left of its life; failing is one that did not verify.
func leaving(left time.Duration) model.Certificate {
	at := base.Add(left)
	return model.Certificate{Name: certName, NotAfter: &at}
}

func failing(msg string) model.Certificate {
	at := base.Add(24 * time.Hour)
	return model.Certificate{Name: certName, NotAfter: &at, Error: msg}
}

func certReport(certs ...model.Certificate) model.Report {
	r := report()
	r.Certificates = append([]model.Certificate{}, certs...)
	return r
}

func TestIngestCertificates(t *testing.T) {
	const day = 24 * time.Hour
	type step struct {
		nilCerts bool // a report that says nothing about certificates
		certs    []model.Certificate
		want     []string
		open     []string // open alert kinds after the step
	}
	exp, inv := model.EventCertExpiring, model.EventCertInvalid
	tests := []struct {
		name  string
		warn  time.Duration // Config.CertWarn; zero is the default fourteen days
		steps []step
	}{
		{"ok stays quiet", 0, []step{
			{certs: []model.Certificate{leaving(89 * day)}, open: []string{}},
			{certs: []model.Certificate{leaving(89 * day)}, open: []string{}},
		}},
		{"ok to expiring raises once", 0, []step{
			{certs: []model.Certificate{leaving(89 * day)}},
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}, open: []string{exp}},
			{certs: []model.Certificate{leaving(13 * day)}, open: []string{exp}},
		}},
		{"expiring to ok is renewed", 0, []step{
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}},
			{certs: []model.Certificate{leaving(89 * day)}, want: []string{model.EventCertRenewed}, open: []string{}},
			{certs: []model.Certificate{leaving(89 * day)}},
		}},
		{"ok to invalid", 0, []step{
			{certs: []model.Certificate{leaving(89 * day)}},
			{certs: []model.Certificate{failing("x509: certificate signed by unknown authority")},
				want: []string{inv}, open: []string{inv}},
			{certs: []model.Certificate{failing("x509: certificate signed by unknown authority")}, open: []string{inv}},
		}},
		{"invalid first thing is raised", 0, []step{
			{certs: []model.Certificate{failing("connection refused")}, want: []string{inv}},
		}},
		{"expiring to invalid escalates and keeps the first open", 0, []step{
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}},
			{certs: []model.Certificate{failing("expired")}, want: []string{inv}, open: []string{exp, inv}},
		}},
		{"renewed after it expired resolves both", 0, []step{
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}},
			{certs: []model.Certificate{failing("expired")}, want: []string{inv}},
			{certs: []model.Certificate{leaving(89 * day)},
				want: []string{model.EventCertValid, model.EventCertRenewed}, open: []string{}},
		}},
		{"invalid to ok without a warning open", 0, []step{
			{certs: []model.Certificate{failing("refused")}, want: []string{inv}},
			{certs: []model.Certificate{leaving(89 * day)}, want: []string{model.EventCertValid}, open: []string{}},
		}},
		{"invalid to expiring opens the warning", 0, []step{
			{certs: []model.Certificate{failing("refused")}, want: []string{inv}},
			{certs: []model.Certificate{leaving(5 * day)},
				want: []string{model.EventCertValid, exp}, open: []string{exp}},
		}},
		{"invalid to expiring with the warning already open", 0, []step{
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}},
			{certs: []model.Certificate{failing("expired")}, want: []string{inv}},
			{certs: []model.Certificate{leaving(5 * day)}, want: []string{model.EventCertValid}, open: []string{exp}},
		}},
		{"exactly the warning window is still ok", 0, []step{
			{certs: []model.Certificate{leaving(14 * day)}, open: []string{}},
			{certs: []model.Certificate{leaving(14*day - time.Second)}, want: []string{exp}},
		}},
		{"a not_after in the past with no error is invalid", 0, []step{
			{certs: []model.Certificate{leaving(-time.Minute)}, want: []string{inv}, open: []string{inv}},
		}},
		{"no leaf and no error is invalid", 0, []step{
			{certs: []model.Certificate{{Name: certName}}, want: []string{inv}},
		}},
		{"a name dropped from the list is resolved", 0, []step{
			{certs: []model.Certificate{failing("refused")}, want: []string{inv}},
			{certs: []model.Certificate{}, want: []string{model.EventCertValid}, open: []string{}},
			{certs: []model.Certificate{}},
		}},
		{"a dropped name with both alerts open resolves both", 0, []step{
			{certs: []model.Certificate{leaving(13 * day)}, want: []string{exp}},
			{certs: []model.Certificate{failing("expired")}, want: []string{inv}},
			{certs: []model.Certificate{}, want: []string{model.EventCertValid, model.EventCertRenewed},
				open: []string{}},
		}},
		{"a narrower window keeps 13 days ok and raises at 1", 48 * time.Hour, []step{
			{certs: []model.Certificate{leaving(13 * day)}, open: []string{}},
			{certs: []model.Certificate{leaving(day)}, want: []string{exp}, open: []string{exp}},
		}},
		{"a wider window raises at 20 days", 30 * day, []step{
			{certs: []model.Certificate{leaving(20 * day)}, want: []string{exp}, open: []string{exp}},
		}},
		{"a report without certificates leaves everything alone", 0, []step{
			{certs: []model.Certificate{failing("refused")}, want: []string{inv}},
			{nilCerts: true, open: []string{inv}},
			{certs: []model.Certificate{failing("refused")}, open: []string{inv}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			f.Service = New(f.st, Config{Clock: f.clock.Now, CertWarn: tt.warn},
				&recordingNotifier{recorder: f.events, EventHandler: notifier})
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				r := report()
				if !s.nilCerts {
					r = certReport(s.certs...)
				}
				f.ingest(t, host, r)
				events := f.events.take()
				if got := certKinds(events); !reflect.DeepEqual(got, s.want) && !(len(got) == 0 && len(s.want) == 0) {
					t.Errorf("step %d: events = %v, want %v", i, got, s.want)
				}
				for _, e := range events {
					wantSev := map[string]model.Severity{
						model.EventCertExpiring: model.Warning, model.EventCertInvalid: model.Critical,
						model.EventCertRenewed: model.Info, model.EventCertValid: model.Info,
					}[e.Kind]
					if wantSev != "" && (e.Severity != wantSev || e.Subject != certName || e.HostID != host.ID) {
						t.Errorf("step %d: event = %+v, want %s on %s", i, e, wantSev, certName)
					}
				}
				if s.open != nil {
					got := certAlertKinds(t, f)
					if !reflect.DeepEqual(got, sorted(s.open)) {
						t.Errorf("step %d: open alerts = %v, want %v", i, got, sorted(s.open))
					}
				}
			}
		})
	}
}

func sorted(in []string) []string {
	out := append([]string{}, in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func certAlertKinds(t *testing.T, f *fixture) []string {
	t.Helper()
	var kinds []string
	for _, k := range openKinds(t, f.org) {
		if k == model.EventCertExpiring || k == model.EventCertInvalid {
			kinds = append(kinds, k)
		}
	}
	if kinds == nil {
		kinds = []string{}
	}
	return sorted(kinds)
}

// failingCertKind fails every handler call for one kind until it is cleared, as a handler that cannot write would.
type failingCertKind struct {
	EventHandler
	kind string
}

func (h *failingCertKind) Handle(ctx context.Context, orgID string, e model.Event) error {
	if e.Kind == h.kind {
		return errors.New("handler refused")
	}
	return h.EventHandler.Handle(ctx, orgID, e)
}

func TestCertificatesRaisedAgainAfterAFailedHandler(t *testing.T) {
	f := newFixture(t)
	notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	handler := &failingCertKind{EventHandler: &recordingNotifier{recorder: f.events, EventHandler: notifier},
		kind: model.EventCertInvalid}
	f.Service = New(f.st, Config{Clock: f.clock.Now}, handler)
	host := f.addHost(t, "web-1")

	f.ingest(t, host, certReport(failing("refused")))
	if got := certAlertKinds(t, f); len(got) != 0 {
		t.Fatalf("after the failed raise: open alerts = %v, want none", got)
	}
	handler.kind = ""
	f.events.take()
	f.ingest(t, host, certReport(failing("refused")))
	if got := certAlertKinds(t, f); !reflect.DeepEqual(got, []string{model.EventCertInvalid}) {
		t.Errorf("after the retry: open alerts = %v, want cert_invalid", got)
	}
	if got := certKinds(f.events.take()); !reflect.DeepEqual(got, []string{model.EventCertInvalid}) {
		t.Errorf("the retry events = %v, want one cert_invalid", got)
	}
}

func TestCertificatesAlertSurvivesAHubRestart(t *testing.T) {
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
	if _, err := before.Ingest(ctx, host, certReport(failing("refused"))); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventCertInvalid}) {
		t.Fatalf("open alerts = %v, want cert_invalid", got)
	}

	after := notifying(t, st, c)
	c.advance(time.Minute)
	if _, err := after.Ingest(ctx, host, certReport(leaving(89*24*time.Hour))); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); len(got) != 0 {
		t.Errorf("open alerts after the first report to the new hub = %v, want none", got)
	}
}

func TestCertificateMessages(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name  string
		steps [][]model.Certificate
		want  string // the message of the last certificate event
	}{
		{"whole days", [][]model.Certificate{{leaving(13*day + 5*time.Hour)}}, "web-1 expires in 13 days ("},
		{"one day", [][]model.Certificate{{leaving(day + time.Hour)}}, "expires in 1 day ("},
		{"hours under a day", [][]model.Certificate{{leaving(5*time.Hour + 20*time.Minute)}}, "expires in 5 hours ("},
		{"under an hour", [][]model.Certificate{{leaving(20 * time.Minute)}}, "expires in under an hour ("},
		{"a dropped name is not called valid", [][]model.Certificate{{failing("refused")}, {}},
			certName + " is no longer watched on web-1"},
		{"a dropped expiring name is not called renewed", [][]model.Certificate{{leaving(day)}, {}},
			certName + " is no longer watched on web-1"},
		{"a recovered name is valid again", [][]model.Certificate{{failing("refused")}, {leaving(89 * day)}},
			certName + " on web-1 is valid again"},
		{"a renewed name is renewed", [][]model.Certificate{{leaving(day)}, {leaving(89 * day)}},
			certName + " on web-1 is renewed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			f.Service = New(f.st, Config{Clock: f.clock.Now}, &recordingNotifier{recorder: f.events, EventHandler: notifier})
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			var last string
			for _, certs := range tt.steps {
				f.ingest(t, host, certReport(certs...))
				for _, e := range f.events.take() {
					if len(certKinds([]model.Event{e})) == 1 {
						last = e.Message
					}
				}
			}
			if !strings.Contains(last, tt.want) {
				t.Errorf("message = %q, want it to contain %q", last, tt.want)
			}
		})
	}
}

// A failed event write leaves the state where it was, so the next report tries the same transition again.
func TestCertificatesStoreFailureDoesNotAdvanceState(t *testing.T) {
	f := newFixture(t)
	// A host the store has never heard of: the event's foreign key refuses the row.
	ghost := model.Host{ID: "ghost", OrgID: f.orgID, Name: "ghost"}
	key := certKey{hostKey: hostKey{org: ghost.OrgID, host: ghost.ID}, name: certName}

	if err := f.Emit(context.Background(), ghost.OrgID, model.Event{HostID: ghost.ID, Kind: model.EventCertInvalid,
		Subject: certName}); err == nil {
		t.Fatal("an event for an unknown host was stored; the test needs a failing write")
	}
	f.diffCerts(context.Background(), ghost, certReport(failing("refused")), f.clock.Now())
	if st := f.certGet(key); st != (certState{}) {
		t.Errorf("state after a failed write = %+v, want none", st)
	}
	if got := f.events.take(); len(got) != 0 {
		t.Errorf("events after a failed write = %v, want none", got)
	}
	if got := openKinds(t, f.org); len(got) != 0 {
		t.Errorf("open alerts after a failed write = %v, want none", got)
	}
}

func TestCertificatesExpiringAlertSurvivesAHubRestart(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name     string
		report   model.Certificate
		want     []string // certificate events the new hub writes
		wantOpen []string
	}{
		{"still expiring writes nothing", leaving(13 * day), nil, []string{model.EventCertExpiring}},
		{"renewed resolves the open alert", leaving(89 * day), []string{model.EventCertRenewed}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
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
			if _, err := notifying(t, st, c).Ingest(ctx, host, certReport(leaving(13*day))); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventCertExpiring}) {
				t.Fatalf("open alerts = %v, want cert_expiring", got)
			}
			c.advance(time.Minute)
			if _, err := notifying(t, st, c).Ingest(ctx, host, certReport(tt.report)); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			events, err := org.Events(ctx, store.EventFilter{HostID: host.ID, Since: base.Add(30 * time.Second)})
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			if got := certKinds(events); !reflect.DeepEqual(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("events after the restart = %v, want %v", got, tt.want)
			}
			if got := openKinds(t, org); !reflect.DeepEqual(got, tt.wantOpen) {
				t.Errorf("open alerts after the restart = %v, want %v", got, tt.wantOpen)
			}
		})
	}
}
