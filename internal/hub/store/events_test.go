package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAddEventDefaults(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	first, err := org.AddEvent(ctx, model.Event{Kind: model.EventCheckDown, Subject: "api"})
	if err != nil {
		t.Fatalf("AddEvent: %v", err)
	}
	tests := []struct {
		name string
		got  any
		want any
	}{
		{"an id is assigned", first.ID, int64(1)},
		{"a missing time comes from the clock", first.At.Equal(base), true},
		{"a missing severity is informational", first.Severity, model.Info},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %v, want %v", tt.got, tt.want)
			}
		})
	}

	// An event with no host stores host_id as NULL, so the foreign key holds
	// without a row to point at.
	if got := count(t, s, `SELECT COUNT(*) FROM events WHERE host_id IS NULL`); got != 1 {
		t.Errorf("%d events with a NULL host, want 1", got)
	}

	second, err := org.AddEvent(ctx, model.Event{
		Kind:     model.EventAction,
		Subject:  "nginx.service",
		Message:  "restarted",
		Severity: model.Warning,
		Actor:    "claude",
		At:       base.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("AddEvent: %v", err)
	}
	if second.ID <= first.ID {
		t.Errorf("second id = %d, want more than %d", second.ID, first.ID)
	}
	got, err := org.Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Events returned %d events, want 1", len(got))
	}
	if got[0] != second {
		t.Errorf("read back %+v, want %+v", got[0], second)
	}
}

func TestEvents(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	web := addHost(t, org, "web-1")
	app := addHost(t, org, "app-1")

	// The last two share an instant, which is ordinary: one report can fail two
	// units at once. The id is what orders them.
	written := []model.Event{
		{HostID: web, Kind: model.EventUnitFailed, Message: "one", At: base},
		{HostID: web, Kind: model.EventHostOnline, Message: "two", At: base.Add(time.Minute)},
		{HostID: app, Kind: model.EventUnitFailed, Message: "three", At: base.Add(2 * time.Minute)},
		{HostID: web, Kind: model.EventUnitFailed, Message: "four", At: base.Add(2 * time.Minute)},
	}
	for _, e := range written {
		if _, err := org.AddEvent(ctx, e); err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
	}

	tests := []struct {
		name   string
		filter store.EventFilter
		want   []string // messages, newest first
	}{
		{"everything, newest first", store.EventFilter{}, []string{"four", "three", "two", "one"}},
		{"one host", store.EventFilter{HostID: web}, []string{"four", "two", "one"}},
		{"one kind", store.EventFilter{Kind: model.EventUnitFailed}, []string{"four", "three", "one"}},
		{"host and kind together", store.EventFilter{HostID: web, Kind: model.EventUnitFailed}, []string{"four", "one"}},
		{"since a moment", store.EventFilter{Since: base.Add(time.Minute)}, []string{"four", "three", "two"}},
		{"a limit takes the newest", store.EventFilter{Limit: 2}, []string{"four", "three"}},
		{"a filter that matches nothing", store.EventFilter{Kind: "no_such_kind"}, nil},
		{"an unknown host", store.EventFilter{HostID: "deadbeef"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := org.Events(ctx, tt.filter)
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			if got == nil {
				t.Fatal("Events returned nil, want an empty slice")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Events returned %d events, want %d", len(got), len(tt.want))
			}
			for i, want := range tt.want {
				if got[i].Message != want {
					t.Errorf("event %d = %q, want %q", i, got[i].Message, want)
				}
			}
		})
	}
}

// TestEventSeverityCountsBeyondEventsCap proves the aggregate does not
// inherit Events' own row cap: fleet_overview asks it for a whole hour's
// counts, and an hour with more events than store.MaxEventLimit must not be
// undercounted the way reading Events and counting the rows it returned
// would be.
func TestEventSeverityCountsBeyondEventsCap(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	const n = store.MaxEventLimit + 5
	for i := 0; i < n; i++ {
		if _, err := org.AddEvent(ctx, model.Event{Kind: model.EventCheckDown, Severity: model.Critical, At: base}); err != nil {
			t.Fatalf("AddEvent %d: %v", i, err)
		}
	}
	if _, err := org.AddEvent(ctx, model.Event{Kind: model.EventCheckUp, Severity: model.Info, At: base}); err != nil {
		t.Fatalf("AddEvent: %v", err)
	}

	counts, err := org.EventSeverityCounts(ctx, base)
	if err != nil {
		t.Fatalf("EventSeverityCounts: %v", err)
	}
	if counts[model.Critical] != n {
		t.Errorf("counts[critical] = %d, want %d", counts[model.Critical], n)
	}
	if counts[model.Info] != 1 {
		t.Errorf("counts[info] = %d, want 1", counts[model.Info])
	}
}

// TestEventsForIncidentBeyondEventsCap proves incident_summary's own read
// returns every matching event, unlike Events, which caps at
// store.MaxEventLimit.
func TestEventsForIncidentBeyondEventsCap(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	host := addHost(t, org, "web-1")

	const n = store.MaxEventLimit + 5
	for i := 0; i < n; i++ {
		if _, err := org.AddEvent(ctx, model.Event{HostID: host, Kind: model.EventUnitFailed, At: base}); err != nil {
			t.Fatalf("AddEvent %d: %v", i, err)
		}
	}

	got, err := org.EventsForIncident(ctx, store.EventFilter{HostID: host, Since: base})
	if err != nil {
		t.Fatalf("EventsForIncident: %v", err)
	}
	if len(got) != n {
		t.Errorf("EventsForIncident returned %d events, want %d", len(got), n)
	}
}

func TestEventLimit(t *testing.T) {
	tests := []struct {
		name string
		in   int
		want int
	}{
		{"zero is the default", 0, store.DefaultEventLimit},
		{"a negative limit is the default", -1, store.DefaultEventLimit},
		{"a reasonable limit is kept", 25, 25},
		{"the maximum is kept", store.MaxEventLimit, store.MaxEventLimit},
		{"more than the maximum is capped", store.MaxEventLimit + 1, store.MaxEventLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := store.EventLimit(tt.in); got != tt.want {
				t.Errorf("store.EventLimit(%d) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

// TestEventsForExportCursor checks that a zero cursor bounds nothing and that
// a cursor skips exactly the rows up to and including it, even when several
// events share one instant -- the case a bare timestamp would get wrong.
func TestEventsForExportCursor(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	instant := base.Add(time.Hour)
	var ids []int64
	for _, subject := range []string{"a", "b", "c"} {
		e, err := org.AddEvent(ctx, model.Event{Kind: model.EventCheckDown, Subject: subject, At: instant})
		if err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
		ids = append(ids, e.ID)
	}
	later, err := org.AddEvent(ctx, model.Event{Kind: model.EventCheckDown, Subject: "d", At: instant.Add(time.Minute)})
	if err != nil {
		t.Fatalf("AddEvent: %v", err)
	}
	ids = append(ids, later.ID)

	tests := []struct {
		name   string
		cursor store.EventCursor
		want   []int64
	}{
		{"the zero cursor bounds nothing", store.EventCursor{}, ids},
		{"a cursor on the first of three at one instant", store.EventCursor{At: instant, ID: ids[0]}, ids[1:]},
		{"a cursor on the last of three at one instant", store.EventCursor{At: instant, ID: ids[2]}, ids[3:]},
		{"a cursor on the last event", store.EventCursor{At: later.At, ID: later.ID}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []int64
			err := org.EventsForExport(ctx, time.Time{}, tt.cursor, func(e model.Event) error {
				got = append(got, e.ID)
				return nil
			})
			if err != nil {
				t.Fatalf("EventsForExport: %v", err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("ids = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCountInvitationEmailsSince(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	old := base.Add(-48 * time.Hour)
	add := func(o *store.OrgStore, at time.Time, kind, message string) {
		t.Helper()
		if _, err := o.AddEvent(ctx, model.Event{At: at, Kind: kind, Subject: "x", Message: message}); err != nil {
			t.Fatal(err)
		}
	}
	add(org, base, model.EventAction, "invited a@example.test as viewer; email sent")
	add(org, base, model.EventAction, "invited b@example.test as owner; email sent")
	add(org, base, model.EventAction, "invited c@example.test as viewer; email not sent: delivery failed")
	add(org, base, model.EventAction, "invited d@example.test as viewer; mail sent")
	add(org, base, model.EventAction, "revoked the invitation of e@example.test; email sent")
	add(org, base, model.EventCheckDown, "invited f@example.test as viewer; email sent")
	add(org, old, model.EventAction, "invited g@example.test as viewer; email sent")
	add(s.Org(other.ID), base, model.EventAction, "invited h@example.test as viewer; email sent")
	got, err := org.CountInvitationEmailsSince(ctx, base.Add(-time.Hour))
	if err != nil || got != 2 {
		t.Errorf("count = %d, %v; want 2 (the two sent, in this organization, in the window)", got, err)
	}
}
