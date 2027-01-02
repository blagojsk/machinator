package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

// base is the instant every test freezes the notifier's Clock at.
var base = time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)

// recorder is a webhook that remembers every Payload posted to it, and can be
// told to answer with a status other than 200.
type recorder struct {
	mu       sync.Mutex
	payloads []Payload
	status   int
}

func newRecorder() *recorder {
	return &recorder{status: http.StatusOK}
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var p Payload
	if err := json.NewDecoder(req.Body).Decode(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.payloads = append(r.payloads, p)
	status := r.status
	r.mu.Unlock()
	w.WriteHeader(status)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.payloads)
}

// last returns the most recently posted Payload, failing the test if none
// has arrived yet.
func (r *recorder) last(t *testing.T) Payload {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.payloads) == 0 {
		t.Fatal("no payload was posted")
	}
	return r.payloads[len(r.payloads)-1]
}

// addHost registers a host in org and returns its id.
func addHost(t *testing.T, org *store.OrgStore, name string) string {
	t.Helper()
	h, _, err := org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	return h.ID
}

// newNotifier builds a Notifier over s with its Clock frozen at base.
func newNotifier(t *testing.T, s *store.Store) *Notifier {
	t.Helper()
	n, err := New(s, Config{Clock: func() time.Time { return base }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return n
}

// addWebhookChannel registers a webhook channel in org pointed at url with
// one route matching every kind and every host down to minSeverity, and
// returns the channel's name — most tests only need one channel and one
// catch-all route, so this is their whole setup.
func addWebhookChannel(t *testing.T, org *store.OrgStore, url string, minSeverity model.Severity) string {
	t.Helper()
	ch, err := org.AddChannel(context.Background(), model.Channel{
		Name: fmt.Sprintf("webhook-%d", time.Now().UnixNano()), Kind: model.ChannelWebhook,
		Config: map[string]string{"url": url}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(context.Background(), model.Route{ChannelID: ch.ID, MinSeverity: minSeverity}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	return ch.Name
}

func TestUnitFailedLifecycle(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	hostID := addHost(t, org, "web-1")
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	failed := model.Event{
		Kind: model.EventUnitFailed, HostID: hostID, Subject: "nginx.service",
		Message: "exit code 1", Severity: model.Critical, At: base,
	}

	t.Run("the first failure opens the alert and notifies", func(t *testing.T) {
		if err := n.Handle(ctx, orgID, failed); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := rec.count(); got != 1 {
			t.Fatalf("posts = %d, want 1", got)
		}
		p := rec.last(t)
		if p.Resolved {
			t.Error("Resolved = true, want false")
		}
		want := "[CRITICAL] web-1: unit nginx.service failed — exit code 1"
		if p.Text != want {
			t.Errorf("Text = %q, want %q", p.Text, want)
		}
		if p.Content != p.Text || p.Message != p.Text {
			t.Errorf("Content = %q, Message = %q, want both equal to Text %q", p.Content, p.Message, p.Text)
		}
		if p.Host != "web-1" {
			t.Errorf("Host = %q, want %q", p.Host, "web-1")
		}
		if p.Event.Kind != failed.Kind || p.Event.Subject != failed.Subject {
			t.Errorf("Event = %+v, want it to carry the original event", p.Event)
		}
	})

	t.Run("a repeat while it is open is silent", func(t *testing.T) {
		if err := n.Handle(ctx, orgID, failed); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := rec.count(); got != 1 {
			t.Fatalf("posts = %d, want still 1", got)
		}
	})

	recovered := model.Event{
		Kind: model.EventUnitRecovered, HostID: hostID, Subject: "nginx.service",
		Message: "active", Severity: model.Info, At: base.Add(time.Minute),
	}

	t.Run("the recovery resolves it and notifies", func(t *testing.T) {
		if err := n.Handle(ctx, orgID, recovered); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := rec.count(); got != 2 {
			t.Fatalf("posts = %d, want 2", got)
		}
		p := rec.last(t)
		if !p.Resolved {
			t.Error("Resolved = false, want true")
		}
		want := "[RESOLVED] web-1: unit nginx.service recovered — active"
		if p.Text != want {
			t.Errorf("Text = %q, want %q", p.Text, want)
		}
	})

	t.Run("a further recovery is silent", func(t *testing.T) {
		if err := n.Handle(ctx, orgID, recovered); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := rec.count(); got != 2 {
			t.Fatalf("posts = %d, want still 2", got)
		}
	})
}

func TestCheckHasNoHostSegment(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	down := model.Event{
		Kind: model.EventCheckDown, Subject: "api",
		Message: "connection failed", Severity: model.Warning, At: base,
	}
	if err := n.Handle(ctx, orgID, down); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("posts = %d, want 1", got)
	}
	p := rec.last(t)
	want := "[WARNING] check api down — connection failed"
	if p.Text != want {
		t.Errorf("Text = %q, want %q", p.Text, want)
	}
	if p.Host != "" {
		t.Errorf("Host = %q, want empty for an event with no host", p.Host)
	}

	up := model.Event{
		Kind: model.EventCheckUp, Subject: "api",
		Message: "ok", Severity: model.Info, At: base.Add(time.Minute),
	}
	if err := n.Handle(ctx, orgID, up); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := rec.count(); got != 2 {
		t.Fatalf("posts = %d, want 2", got)
	}
	if p := rec.last(t); !p.Resolved {
		t.Errorf("Resolved = false, want true")
	}
}

func TestContainerExitedIsWarning(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	hostID := addHost(t, org, "web-1")
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	exited := model.Event{
		Kind: model.EventContainerExited, HostID: hostID, Subject: "app",
		Message: "exited (1)", Severity: model.Warning, At: base,
	}
	if err := n.Handle(ctx, orgID, exited); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	text := rec.last(t).Text
	if !strings.HasPrefix(text, "[WARNING]") {
		t.Errorf("Text = %q, want it to start with [WARNING]", text)
	}
}

func TestNoChannelsConfigured(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	hostID := addHost(t, org, "web-1")
	n := newNotifier(t, s) // no channel and no route: nothing to notify
	ctx := context.Background()

	failed := model.Event{
		Kind: model.EventUnitFailed, HostID: hostID, Subject: "nginx.service",
		Message: "exit code 1", Severity: model.Critical, At: base,
	}
	if err := n.Handle(ctx, orgID, failed); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	open, err := org.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("OpenAlerts = %+v, want the alert recorded even with no channel", open)
	}
}

// TestChannelFailureIsLoggedNotReturned drives a channel whose webhook
// answers 500: Handle succeeds regardless (the alert bookkeeping is not the
// failed delivery's problem), the alert stays open for the next attempt at
// the next event, and the failure is recorded as its own event naming the
// channel — never retried.
func TestChannelFailureIsLoggedNotReturned(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	hostID := addHost(t, org, "web-1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	channelName := addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	failed := model.Event{
		Kind: model.EventUnitFailed, HostID: hostID, Subject: "nginx.service",
		Message: "exit code 1", Severity: model.Critical, At: base,
	}
	if err := n.Handle(ctx, orgID, failed); err != nil {
		t.Fatalf("Handle: %v, want nil: a failed delivery is not a failed Handle", err)
	}

	open, err := org.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("OpenAlerts = %+v, want the alert to stay open despite the failed send", open)
	}

	events, err := org.Events(ctx, store.EventFilter{Kind: model.EventNotificationFailed})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("notification_failed events = %d, want 1", len(events))
	}
	if events[0].Subject != channelName {
		t.Errorf("Subject = %q, want the channel name %q", events[0].Subject, channelName)
	}
	if events[0].Severity != model.Warning {
		t.Errorf("Severity = %q, want %q", events[0].Severity, model.Warning)
	}
	if !strings.Contains(events[0].Message, "500") {
		t.Errorf("Message = %q, want it to mention 500", events[0].Message)
	}
}

func TestEventActionIsIgnored(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	action := model.Event{Kind: model.EventAction, Message: "restarted nginx.service", Actor: "ci-token", At: base}
	if err := n.Handle(ctx, orgID, action); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := rec.count(); got != 0 {
		t.Fatalf("posts = %d, want 0", got)
	}
	open, err := org.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("OpenAlerts = %+v, want none", open)
	}
}

// TestKindPairs drives every opening/resolving pair from the hub spec's
// alerting requirement through Handle, checking that each opens on its "down"
// kind, is silenced by a repeat, and resolves on its matching "up" kind. The
// route's floor is Info, the lowest, so this is a test of the kind pairing
// alone, not of severity routing.
func TestKindPairs(t *testing.T) {
	cases := []struct {
		name     string
		opens    string
		resolves string
		hasHost  bool
		subject  string
	}{
		{"host offline/online", model.EventHostOffline, model.EventHostOnline, true, ""},
		{"unit failed/recovered", model.EventUnitFailed, model.EventUnitRecovered, true, "nginx.service"},
		{"container exited/recovered", model.EventContainerExited, model.EventContainerRecovered, true, "app"},
		{"container unhealthy/healthy", model.EventContainerUnhealthy, model.EventContainerHealthy, true, "web"},
		{"stack degraded/recovered", model.EventStackDegraded, model.EventStackRecovered, true, "shop"},
		{"unit restarted/steady", model.EventUnitRestarted, model.EventUnitSteady, true, "api.service"},
		{"container restarted/steady", model.EventContainerRestarted, model.EventContainerSteady, true, "app"},
		{"timers unknown/known", model.EventTimersUnknown, model.EventTimersKnown, true, ""},
		{"updates pending/applied", model.EventUpdatesPending, model.EventUpdatesApplied, true, ""},
		{"reboot pending/done", model.EventRebootPending, model.EventRebootDone, true, ""},
		{"cert expiring/renewed", model.EventCertExpiring, model.EventCertRenewed, true, "shop.example.com"},
		{"cert invalid/valid", model.EventCertInvalid, model.EventCertValid, true, "shop.example.com"},
		{"disk high/normal", model.EventDiskHigh, model.EventDiskNormal, true, ""},
		{"check down/up", model.EventCheckDown, model.EventCheckUp, false, "api"},
		{"rule fired/cleared", model.EventRuleFired, model.EventRuleCleared, true, "cpu-high"},
		// A run waiting for a person persists until somebody acts on it,
		// which is what an alert is: this pair is what carries "runbook
		// site-down needs approval" to a channel, and what stops telling
		// people about it once the decision is made.
		{"runbook pending/decided", model.EventRunbookPending, model.EventRunbookDecided, false, "site-down"},
		{"subscription lapsed/activated", model.EventSubscriptionLapsed, model.EventSubscriptionActivated, false, "pro"},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, orgID, org := storetest.OrgFixture(t)
			var hostID string
			if c.hasHost {
				hostID = addHost(t, org, fmt.Sprintf("host-%d", i))
			}
			rec := newRecorder()
			srv := httptest.NewServer(rec)
			defer srv.Close()
			addWebhookChannel(t, org, srv.URL, model.Info)
			n := newNotifier(t, s)
			ctx := context.Background()

			opening := model.Event{
				Kind: c.opens, HostID: hostID, Subject: c.subject,
				Message: "down", Severity: model.Critical, At: base,
			}
			if err := n.Handle(ctx, orgID, opening); err != nil {
				t.Fatalf("Handle(%s): %v", c.opens, err)
			}
			if got := rec.count(); got != 1 {
				t.Fatalf("posts after %s = %d, want 1", c.opens, got)
			}

			if err := n.Handle(ctx, orgID, opening); err != nil {
				t.Fatalf("Handle(%s) repeat: %v", c.opens, err)
			}
			if got := rec.count(); got != 1 {
				t.Fatalf("posts after repeating %s = %d, want still 1", c.opens, got)
			}

			resolving := model.Event{
				Kind: c.resolves, HostID: hostID, Subject: c.subject,
				Message: "up", Severity: model.Info, At: base.Add(time.Minute),
			}
			if err := n.Handle(ctx, orgID, resolving); err != nil {
				t.Fatalf("Handle(%s): %v", c.resolves, err)
			}
			if got := rec.count(); got != 2 {
				t.Fatalf("posts after %s = %d, want 2", c.resolves, got)
			}
			if p := rec.last(t); !p.Resolved {
				t.Errorf("Resolved = false, want true")
			}

			open, err := org.OpenAlerts(ctx)
			if err != nil {
				t.Fatalf("OpenAlerts: %v", err)
			}
			if len(open) != 0 {
				t.Errorf("OpenAlerts = %+v, want none once %s has resolved it", open, c.resolves)
			}
		})
	}
}

// TestResolutionIgnoresTheFloor covers the reason handleResolving matches
// with model.Critical rather than the recovery event's own (Info) severity:
// a route whose floor is warning must still hear that the critical alert it
// was told about has cleared.
func TestResolutionIgnoresTheFloor(t *testing.T) {
	s, orgID, org := storetest.OrgFixture(t)
	hostID := addHost(t, org, "web-1")
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, org, srv.URL, model.Warning)
	n := newNotifier(t, s)
	ctx := context.Background()

	failed := model.Event{
		Kind: model.EventUnitFailed, HostID: hostID, Subject: "nginx.service",
		Message: "exit code 1", Severity: model.Critical, At: base,
	}
	if err := n.Handle(ctx, orgID, failed); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("posts after opening = %d, want 1", got)
	}

	recovered := model.Event{
		Kind: model.EventUnitRecovered, HostID: hostID, Subject: "nginx.service",
		Message: "active", Severity: model.Info, At: base.Add(time.Minute),
	}
	if err := n.Handle(ctx, orgID, recovered); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := rec.count(); got != 2 {
		t.Fatalf("posts after recovery = %d, want 2: an Info-severity recovery must still clear a Warning floor", got)
	}
}

// TestAlertsArePerOrganization checks that the alert key is scoped by
// organization: two organizations whose hosts each fail a unit of the same
// name open two alerts, and resolving one leaves the other open.
func TestAlertsArePerOrganization(t *testing.T) {
	s, orgAID, orgA := storetest.OrgFixture(t)
	orgB, err := s.AddOrganization(context.Background(), "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgBStore := s.Org(orgB.ID)

	hostA := addHost(t, orgA, "web-1")
	hostB := addHost(t, orgBStore, "web-1") // the same name: it is a different organization's own host

	n := newNotifier(t, s) // no channel in either organization: this test is about the alert bookkeeping alone
	ctx := context.Background()

	failed := func(hostID string) model.Event {
		return model.Event{
			Kind: model.EventUnitFailed, HostID: hostID, Subject: "nginx.service",
			Message: "exit code 1", Severity: model.Critical, At: base,
		}
	}
	if err := n.Handle(ctx, orgAID, failed(hostA)); err != nil {
		t.Fatalf("Handle(org A): %v", err)
	}
	if err := n.Handle(ctx, orgB.ID, failed(hostB)); err != nil {
		t.Fatalf("Handle(org B): %v", err)
	}

	openA, err := orgA.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts(org A): %v", err)
	}
	openB, err := orgBStore.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts(org B): %v", err)
	}
	if len(openA) != 1 || len(openB) != 1 {
		t.Fatalf("open alerts = %d in org A, %d in org B, want one each", len(openA), len(openB))
	}

	recovered := model.Event{
		Kind: model.EventUnitRecovered, HostID: hostA, Subject: "nginx.service",
		Message: "active", Severity: model.Info, At: base.Add(time.Minute),
	}
	if err := n.Handle(ctx, orgAID, recovered); err != nil {
		t.Fatalf("Handle(org A) recovery: %v", err)
	}

	openA, err = orgA.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts(org A) after resolving: %v", err)
	}
	if len(openA) != 0 {
		t.Errorf("org A open alerts = %+v, want none once its own recovery resolved it", openA)
	}
	openB, err = orgBStore.OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts(org B) after org A resolved: %v", err)
	}
	if len(openB) != 1 {
		t.Errorf("org B open alerts = %+v, want its alert to stay open", openB)
	}
}

// TestEventInOneOrganizationNeverReachesAnothersChannel is the delivery-side
// half of channel and route isolation: a route in organization A matching
// every kind and every host down to Info, and an event of exactly that shape
// raised in organization B, reaches org A's webhook zero times. notify only
// ever asks n.store.Org(orgID) for the channels an event's own organization
// owns, so a route elsewhere is invisible to it, not merely unmatched.
func TestEventInOneOrganizationNeverReachesAnothersChannel(t *testing.T) {
	s, orgAID, orgA := storetest.OrgFixture(t)
	orgB, err := s.AddOrganization(context.Background(), "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	hostB := addHost(t, s.Org(orgB.ID), "web-1")

	rec := newRecorder()
	srv := httptest.NewServer(rec)
	defer srv.Close()
	addWebhookChannel(t, orgA, srv.URL, model.Info) // the route lives in org A only

	n := newNotifier(t, s)
	ctx := context.Background()

	failed := model.Event{
		Kind: model.EventUnitFailed, HostID: hostB, Subject: "nginx.service",
		Message: "exit code 1", Severity: model.Critical, At: base,
	}
	if err := n.Handle(ctx, orgB.ID, failed); err != nil {
		t.Fatalf("Handle(org B): %v", err)
	}
	if got := rec.count(); got != 0 {
		t.Fatalf("posts to org A's webhook = %d, want 0: org B's event must not reach it", got)
	}

	// Confirm the alert itself was still raised in org B — the isolation is
	// about delivery, not about the event going unrecognised.
	openB, err := s.Org(orgB.ID).OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts(org B): %v", err)
	}
	if len(openB) != 1 {
		t.Fatalf("org B open alerts = %+v, want 1", openB)
	}

	// And the same event, raised in org A, does reach the channel: the
	// silence above is org B's isolation, not a broken route.
	if err := n.Handle(ctx, orgAID, failed); err != nil {
		t.Fatalf("Handle(org A): %v", err)
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("posts to org A's webhook after org A's own event = %d, want 1", got)
	}
}

func TestDescribeUpdateKinds(t *testing.T) {
	tests := []struct{ kind, subject, want string }{
		{model.EventUpdatesPending, "", "updates pending"},
		{model.EventUpdatesApplied, "", "updates applied"},
		{model.EventRebootPending, "", "reboot pending"},
		{model.EventRebootDone, "", "reboot done"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			if got := describe(tt.kind, tt.subject); got != tt.want {
				t.Errorf("describe(%q, %q) = %q, want %q", tt.kind, tt.subject, got, tt.want)
			}
		})
	}
}
