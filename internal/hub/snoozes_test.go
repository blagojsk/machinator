package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// webhookLog is a webhook that remembers every notification posted to it.
type webhookLog struct {
	mu       sync.Mutex
	payloads []alert.Payload
}

func (w *webhookLog) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	var p alert.Payload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	w.payloads = append(w.payloads, p)
	w.mu.Unlock()
}

func (w *webhookLog) all() []alert.Payload {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]alert.Payload(nil), w.payloads...)
}

// snoozeHub is a service wired to the real notifier and one webhook channel,
// all on one injected clock, so what a snooze does to a notification is read
// from what the webhook received.
type snoozeHub struct {
	*Service
	dsn   string
	st    *store.Store
	org   *store.OrgStore
	orgID string
	clock *clock
	hook  *webhookLog
	host  model.Host
	actor model.Principal
}

func newSnoozeHub(t *testing.T) *snoozeHub {
	t.Helper()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(ctx, "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	hook := &webhookLog{}
	srv := httptest.NewServer(hook)
	t.Cleanup(srv.Close)
	ch, err := org.AddChannel(ctx, model.Channel{
		Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": srv.URL}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: ch.ID, MinSeverity: model.Info}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	notifier, err := alert.New(st, alert.Config{Clock: c.Now})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	return &snoozeHub{
		Service: New(st, Config{Clock: c.Now}, notifier), dsn: dsn, st: st, org: org, orgID: o.ID, clock: c, hook: hook, host: host,
		actor: model.Principal{OrgID: o.ID, Token: &model.Token{Name: "ops", Scopes: []model.Scope{model.ScopeAct}}, Reach: model.ReachAll()},
	}
}

func (h *snoozeHub) fail(t *testing.T, subject string) {
	t.Helper()
	err := h.Emit(context.Background(), h.orgID, model.Event{
		Kind: model.EventUnitFailed, HostID: h.host.ID, Subject: subject, Message: "exit code 1", Severity: model.Critical,
	})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
}

func (h *snoozeHub) recover(t *testing.T, subject string) {
	t.Helper()
	err := h.Emit(context.Background(), h.orgID, model.Event{
		Kind: model.EventUnitRecovered, HostID: h.host.ID, Subject: subject, Message: "active", Severity: model.Info,
	})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
}

func (h *snoozeHub) heldBy(t *testing.T, subject string) string {
	t.Helper()
	open, err := h.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	for _, a := range open {
		if a.Subject == subject {
			return a.HeldBy
		}
	}
	t.Fatalf("no open alert for %s in %+v", subject, open)
	return ""
}

func (h *snoozeHub) add(t *testing.T, req SnoozeRequest) model.Snooze {
	t.Helper()
	sn, err := h.AddSnooze(context.Background(), h.actor, req)
	if err != nil {
		t.Fatalf("AddSnooze(%+v): %v", req, err)
	}
	return sn
}

func TestAddingASnoozeNeedsTheActScopeAndIsAnAction(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	reader := model.Principal{OrgID: h.orgID, Token: &model.Token{Name: "reader", Scopes: []model.Scope{model.ScopeRead}}, Reach: model.ReachAll()}

	if _, err := h.AddSnooze(ctx, reader, SnoozeRequest{Level: "org", For: "1h"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("AddSnooze without act error = %v, want ErrForbidden", err)
	}
	if stored, _ := h.org.ListSnoozes(ctx); len(stored) != 0 {
		t.Errorf("stored = %+v, want nothing", stored)
	}
	created := h.add(t, SnoozeRequest{Level: "host", Host: "web-1", For: "1h", Reason: "upgrade"})
	if _, err := h.RemoveSnooze(ctx, reader, created.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("RemoveSnooze without act error = %v, want ErrForbidden", err)
	}
	if _, err := h.RemoveSnooze(ctx, h.actor, created.ID); err != nil {
		t.Fatalf("RemoveSnooze: %v", err)
	}
	events, err := h.org.Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var added, removed bool
	for _, e := range events {
		if e.Actor != "ops" || e.Subject != created.ID {
			continue
		}
		added = added || strings.Contains(e.Message, "added by ops")
		removed = removed || strings.Contains(e.Message, "removed by ops")
	}
	if !added || !removed {
		t.Errorf("action events = %+v, want one for the add and one for the removal, each naming ops", events)
	}
}

func TestAddingASnoozeIsRefusedWhenItIsMalformed(t *testing.T) {
	h := newSnoozeHub(t)
	tests := []struct {
		name string
		req  SnoozeRequest
		want error
	}{
		{"until 31 days ahead", SnoozeRequest{Level: "org", For: "744h1s"}, model.ErrInvalidSnooze},
		{"until in the past", SnoozeRequest{Level: "org", Until: "2020-01-01T00:00:00Z"}, model.ErrInvalidSnooze},
		{"neither until nor for", SnoozeRequest{Level: "org"}, model.ErrInvalidSnooze},
		{"both until and for", SnoozeRequest{Level: "org", For: "1h", Until: "2999-01-01T00:00:00Z"}, model.ErrInvalidSnooze},
		{"an until that is not a time", SnoozeRequest{Level: "org", Until: "tomorrow"}, model.ErrInvalidSnooze},
		{"a for that is not a duration", SnoozeRequest{Level: "org", For: "soon"}, model.ErrInvalidSnooze},
		{"a subject level without a subject", SnoozeRequest{Level: "subject", Host: "web-1", For: "1h"}, model.ErrInvalidSnooze},
		{"info as a floor", SnoozeRequest{Level: "org", For: "1h", MinSeverity: "info"}, model.ErrInvalidSnooze},
		{"a host that is not there", SnoozeRequest{Level: "host", Host: "nope", For: "1h"}, store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := h.AddSnooze(context.Background(), h.actor, tt.req); !errors.Is(err, tt.want) {
				t.Errorf("AddSnooze error = %v, want %v", err, tt.want)
			}
			if stored, _ := h.org.ListSnoozes(context.Background()); len(stored) != 0 {
				t.Errorf("stored = %+v, want nothing", stored)
			}
		})
	}
}

func TestAHeldAlertNotifiesWhenItsSnoozeEnds(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	sn := h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.fail(t, "shop.service")
	if got := len(h.hook.all()); got != 0 {
		t.Fatalf("notifications = %d, want none while the snooze holds", got)
	}
	if got := h.heldBy(t, "shop.service"); got != sn.ID {
		t.Fatalf("held_by = %q, want %q", got, sn.ID)
	}

	t.Run("a sweep before it ends changes nothing", func(t *testing.T) {
		h.clock.advance(30 * time.Minute)
		h.releaseEndedSnoozes(ctx)
		if got := len(h.hook.all()); got != 0 {
			t.Errorf("notifications = %d, want none", got)
		}
	})

	t.Run("the sweep after it notifies once, with released", func(t *testing.T) {
		h.clock.advance(31 * time.Minute)
		h.releaseEndedSnoozes(ctx)
		h.releaseEndedSnoozes(ctx)
		got := h.hook.all()
		if len(got) != 1 {
			t.Fatalf("notifications = %d, want 1 however often it sweeps", len(got))
		}
		if !got[0].Released || got[0].Resolved || got[0].Event.Kind != model.EventUnitFailed ||
			got[0].Severity != model.Critical || got[0].Host != "web-1" {
			t.Errorf("payload = %+v, want a released unit_failed for web-1 at critical", got[0])
		}
		if h.heldBy(t, "shop.service") != "" {
			t.Error("held_by is still set after the release")
		}
		a := h.openAlert(t, "shop.service")
		if !a.LastNotified.Equal(h.clock.Now()) {
			t.Errorf("last_notified = %v, want the release time %v", a.LastNotified, h.clock.Now())
		}
	})

	t.Run("its recovery is then sent, since the alert was heard", func(t *testing.T) {
		h.recover(t, "shop.service")
		if got := h.hook.all(); len(got) != 2 || !got[1].Resolved {
			t.Errorf("notifications = %+v, want the release then its all-clear", got)
		}
	})
}

func (h *snoozeHub) openAlert(t *testing.T, subject string) store.Alert {
	t.Helper()
	open, err := h.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	for _, a := range open {
		if a.Subject == subject {
			return a
		}
	}
	t.Fatalf("no open alert for %s", subject)
	return store.Alert{}
}

func TestTheReleaseDoesNotNeedTheEvent(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	h.add(t, SnoozeRequest{Level: "org", For: "720h"})
	h.fail(t, "shop.service")
	h.clock.advance(20 * 24 * time.Hour)
	if _, err := h.st.Across().PruneAcrossOrganizations(ctx, h.clock.Now().Add(-48*time.Hour), time.Time{}, time.Time{}); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if events, _ := h.org.Events(ctx, store.EventFilter{Kind: model.EventUnitFailed}); len(events) != 0 {
		t.Fatalf("events = %+v, want the opening event pruned", events)
	}
	h.clock.advance(11 * 24 * time.Hour)
	h.releaseEndedSnoozes(ctx)
	got := h.hook.all()
	if len(got) != 1 || got[0].Event.Message != "exit code 1" || got[0].Severity != model.Critical ||
		!got[0].Event.At.Equal(base) || !got[0].Released {
		t.Errorf("notifications = %+v, want one built from the alert: its message, severity and opened_at", got)
	}
}

func TestDecidingHeldAlertsAgain(t *testing.T) {
	type step func(t *testing.T, h *snoozeHub, ids map[string]string)
	add := func(name string, req func(h *snoozeHub) SnoozeRequest) step {
		return func(t *testing.T, h *snoozeHub, ids map[string]string) {
			ids[name] = h.add(t, req(h)).ID
		}
	}
	remove := func(name string) step {
		return func(t *testing.T, h *snoozeHub, ids map[string]string) {
			if _, err := h.RemoveSnooze(context.Background(), h.actor, ids[name]); err != nil {
				t.Fatalf("RemoveSnooze(%s): %v", name, err)
			}
		}
	}
	hostSnooze := func(h *snoozeHub) SnoozeRequest { return SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"} }
	orgSnooze := func(*snoozeHub) SnoozeRequest { return SnoozeRequest{Level: "org", For: "2h"} }
	unsnooze := func(h *snoozeHub) SnoozeRequest {
		return SnoozeRequest{Level: "subject", Host: h.host.ID, Subject: "shop.service", Mode: "unsnooze", For: "1h"}
	}
	subjectSnooze := func(h *snoozeHub) SnoozeRequest {
		return SnoozeRequest{Level: "subject", Host: h.host.ID, Subject: "shop.service", For: "3h"}
	}
	tests := []struct {
		name      string
		steps     []step
		wantPosts int
		wantHeld  string // the name of the snooze that holds the alert afterwards, "" for none
	}{
		{"removing the only snooze releases", []step{add("host", hostSnooze), remove("host")}, 1, ""},
		{"an unsnooze added for a held alert releases it at once", []step{add("host", hostSnooze), add("off", unsnooze)}, 1, ""},
		{"removing a host snooze under an org snooze moves the hold",
			[]step{add("host", hostSnooze), add("org", orgSnooze), remove("host")}, 0, "org"},
		{"a later subject snooze takes the hold over",
			[]step{add("host", hostSnooze), add("subject", subjectSnooze)}, 0, "subject"},
		{"removing an unrelated snooze changes nothing",
			[]step{add("host", hostSnooze), add("org", orgSnooze), remove("org")}, 0, "host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newSnoozeHub(t)
			ids := map[string]string{}
			// The alert opens under the first step's snooze, so every case starts with it held.
			first, rest := tt.steps[0], tt.steps[1:]
			first(t, h, ids)
			h.fail(t, "shop.service")
			if h.heldBy(t, "shop.service") == "" {
				t.Fatal("the alert opened unheld")
			}
			h.clock.advance(time.Second)
			for _, s := range rest {
				s(t, h, ids)
			}
			if got := len(h.hook.all()); got != tt.wantPosts {
				t.Errorf("notifications = %d, want %d", got, tt.wantPosts)
			}
			want := ""
			if tt.wantHeld != "" {
				want = ids[tt.wantHeld]
			}
			if got := h.heldBy(t, "shop.service"); got != want {
				t.Errorf("held_by = %q, want %q (%s)", got, want, tt.wantHeld)
			}
		})
	}
}

func TestAnAlertThatResolvedIsNotReleased(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.fail(t, "shop.service")
	h.recover(t, "shop.service")
	h.clock.advance(2 * time.Hour)
	h.releaseEndedSnoozes(ctx)
	if got := len(h.hook.all()); got != 0 {
		t.Errorf("notifications = %d, want none: the problem ended while snoozed", got)
	}
}

func TestTheSweepCrossesOrganizations(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	// A second organization with its own host, channel and held alert.
	o2, err := h.st.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org2 := h.st.Org(o2.ID)
	srv := httptest.NewServer(h.hook)
	t.Cleanup(srv.Close)
	ch, err := org2.AddChannel(ctx, model.Channel{
		Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": srv.URL}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org2.AddRoute(ctx, model.Route{ChannelID: ch.ID, MinSeverity: model.Info}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	host2, _, err := org2.AddHost(ctx, "web-2")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	p2 := model.Principal{OrgID: o2.ID, Token: &model.Token{Name: "ops2", Scopes: []model.Scope{model.ScopeAct}}, Reach: model.ReachAll()}
	if _, err := h.AddSnooze(ctx, p2, SnoozeRequest{Level: "org", For: "1h"}); err != nil {
		t.Fatalf("AddSnooze: %v", err)
	}
	h.add(t, SnoozeRequest{Level: "org", For: "1h"})
	h.fail(t, "shop.service")
	if err := h.Emit(ctx, o2.ID, model.Event{
		Kind: model.EventUnitFailed, HostID: host2.ID, Subject: "other.service", Message: "x", Severity: model.Warning,
	}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	h.clock.advance(2 * time.Hour)
	h.releaseEndedSnoozes(ctx)
	subjects := map[string]bool{}
	for _, p := range h.hook.all() {
		subjects[p.Event.Subject] = p.Released
	}
	if len(subjects) != 2 || !subjects["shop.service"] || !subjects["other.service"] {
		t.Errorf("released = %v, want one alert in each organization", subjects)
	}
}

func TestAnAlertHeldByASnoozeThatIsGoneIsDecidedAgain(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	sn := h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.fail(t, "shop.service")
	// The local command line removes a snooze without a notifier, leaving held_by dangling.
	if _, err := h.org.RemoveSnooze(ctx, sn.ID); err != nil {
		t.Fatalf("RemoveSnooze: %v", err)
	}
	h.releaseEndedSnoozes(ctx)
	if got := h.hook.all(); len(got) != 1 || !got[0].Released {
		t.Errorf("notifications = %+v, want the one release", got)
	}
}

func TestAHubWithoutANotifierStillClearsTheHold(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	sn := h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.fail(t, "shop.service")
	quiet := New(h.st, Config{Clock: h.clock.Now}, nil)
	if _, err := quiet.RemoveSnooze(ctx, h.actor, sn.ID); err != nil {
		t.Fatalf("RemoveSnooze: %v", err)
	}
	if got := h.heldBy(t, "shop.service"); got != "" {
		t.Errorf("held_by = %q, want it cleared", got)
	}
}

func TestListSnoozesReadsWhatEachHolds(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	reader := model.Principal{OrgID: h.orgID, User: &model.User{Email: "ops@example.test"}, Reach: model.ReachAll()}
	empty, err := h.ListSnoozes(ctx, reader)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("ListSnoozes with none = %#v, %v, want an empty list for a person with no token", empty, err)
	}
	sn := h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.add(t, SnoozeRequest{Level: "subject", Host: h.host.ID, Subject: "never.service", For: "1h"})
	h.fail(t, "shop.service")
	list, err := h.ListSnoozes(ctx, reader)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListSnoozes = %+v, %v, want two", list, err)
	}
	for _, s := range list {
		if s.Held == nil {
			t.Errorf("snooze %s held = nil, want [] or the alerts", s.ID)
		}
		if s.ID == sn.ID && (len(s.Held) != 1 || s.Held[0].Subject != "shop.service") {
			t.Errorf("held = %+v, want the failing unit", s.Held)
		}
	}
}

func TestTheSweepDecidesAHeldAlertWhoseHolderIsStillActive(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	holder := h.add(t, SnoozeRequest{Level: "host", Host: h.host.ID, For: "1h"})
	h.fail(t, "shop.service")
	// The local command line writes an unsnooze straight to the store, with no decision again.
	h.clock.advance(time.Second)
	if _, err := h.org.AddSnooze(ctx, model.Snooze{
		Level: model.SnoozeSubject, HostID: h.host.ID, Subject: "shop.service", Mode: model.SnoozeOff,
		Until: h.clock.Now().Add(time.Hour), CreatedBy: "cli",
	}); err != nil {
		t.Fatalf("AddSnooze: %v", err)
	}
	if got := h.heldBy(t, "shop.service"); got != holder.ID {
		t.Fatalf("held_by = %q before the sweep, want %q", got, holder.ID)
	}
	h.releaseEndedSnoozes(ctx)
	h.releaseEndedSnoozes(ctx)
	if got := h.hook.all(); len(got) != 1 || !got[0].Released {
		t.Errorf("notifications = %+v, want the one release, though the host snooze is still running", got)
	}
	if got := h.heldBy(t, "shop.service"); got != "" {
		t.Errorf("held_by = %q, want it cleared", got)
	}
}

func TestASnoozeOutlivesAFailedReadOfWhatItHolds(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, h.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	// Every read of the held alerts now fails; the snoozes themselves are untouched.
	if _, err := conn.Exec(ctx, `ALTER TABLE alerts RENAME COLUMN held_by TO held_by_gone`); err != nil {
		t.Fatalf("break the held_by column: %v", err)
	}

	created, err := h.AddSnooze(ctx, h.actor, SnoozeRequest{Level: "org", For: "1h"})
	if err != nil {
		t.Fatalf("AddSnooze = %v, want the stored snooze: a retry would store a second", err)
	}
	if created.ID == "" || created.Held == nil || len(created.Held) != 0 {
		t.Errorf("created = %+v, want the stored snooze with held []", created)
	}
	if stored, _ := h.org.ListSnoozes(ctx); len(stored) != 1 {
		t.Errorf("stored = %+v, want exactly one", stored)
	}

	removed, err := h.RemoveSnooze(ctx, h.actor, created.ID)
	if err != nil {
		t.Fatalf("RemoveSnooze = %v, want the removed snooze: a retry would find 404", err)
	}
	if removed.ID != created.ID {
		t.Errorf("removed = %+v, want %s", removed, created.ID)
	}
	if stored, _ := h.org.ListSnoozes(ctx); len(stored) != 0 {
		t.Errorf("stored = %+v, want none", stored)
	}
}

func TestTheActionEventNamesWhatTheSnoozeCovers(t *testing.T) {
	h := newSnoozeHub(t)
	h.add(t, SnoozeRequest{Level: "subject", Host: h.host.ID, Subject: "shop.service", For: "1h",
		MinSeverity: "critical", Reason: "upgrade"})
	events, err := h.org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
	if err != nil || len(events) != 1 {
		t.Fatalf("action events = %+v, %v, want one", events, err)
	}
	for _, want := range []string{"snooze, subject, shop.service", "host " + h.host.ID, "from critical", "reason: upgrade"} {
		if !strings.Contains(events[0].Message, want) {
			t.Errorf("action %q lacks %q", events[0].Message, want)
		}
	}
}
