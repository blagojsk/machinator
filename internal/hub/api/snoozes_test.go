package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestSnoozeRoutes(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()

	t.Run("a read-only token cannot add and nothing is stored", func(t *testing.T) {
		resp := h.do("POST", "/api/snoozes", h.readToken, map[string]any{"level": "org", "for": "1h"})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		stored, err := h.org.ListSnoozes(ctx)
		if err != nil || len(stored) != 0 {
			t.Fatalf("stored snoozes = %+v, %v, want none", stored, err)
		}
	})

	t.Run("a host snooze by name for an hour", func(t *testing.T) {
		before := time.Now()
		resp := h.do("POST", "/api/snoozes", h.actToken, map[string]any{
			"level": "host", "host": "web-1", "for": "1h", "reason": "upgrade", "min_severity": "critical",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, body(t, resp))
		}
		got := decode[model.Snooze](t, resp)
		if got.Level != model.SnoozeHost || got.HostID != h.host.ID || got.Mode != model.SnoozeOn ||
			got.Reason != "upgrade" || got.MinSeverity != model.Critical || got.CreatedBy != "actor" || !got.Active {
			t.Errorf("created = %+v, want an active host snooze on web-1 by actor, mode defaulted to snooze", got)
		}
		if d := got.Until.Sub(before); d < 59*time.Minute || d > 61*time.Minute {
			t.Errorf("until is %v from now, want about an hour", d)
		}
		if got.Held == nil || len(got.Held) != 0 {
			t.Errorf("held = %#v, want an empty list", got.Held)
		}
	})

	t.Run("adding writes an action event naming the actor", func(t *testing.T) {
		events, err := h.org.Events(ctx, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		found := false
		for _, e := range events {
			if e.Actor == "actor" && strings.Contains(e.Message, "snooze") && strings.Contains(e.Message, "added") {
				found = true
			}
		}
		if !found {
			t.Errorf("events = %+v, want an action event for the added snooze naming actor", events)
		}
	})

	refusals := []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"until more than 30 days ahead", map[string]any{"level": "org", "for": "745h"}, http.StatusBadRequest},
		{"both until and for", map[string]any{"level": "org", "for": "1h", "until": "2999-01-01T00:00:00Z"}, 400},
		{"neither until nor for", map[string]any{"level": "org"}, http.StatusBadRequest},
		{"an unknown level", map[string]any{"level": "service", "for": "1h"}, http.StatusBadRequest},
		{"an unknown mode", map[string]any{"level": "org", "mode": "mute", "for": "1h"}, http.StatusBadRequest},
		{"a unit without a host", map[string]any{"level": "subject", "subject": "nginx.service", "for": "1h"}, 400},
		{"a host that is not there", map[string]any{"level": "host", "host": "nope", "for": "1h"}, 404},
		{"another organization's host", map[string]any{"level": "host", "host": "web-2", "for": "1h"}, 404},
	}
	for _, tt := range refusals {
		t.Run("refuses "+tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/snoozes", h.actToken, tt.body)
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tt.status, body(t, resp))
			}
		})
	}

	t.Run("a check's subject snooze takes no host", func(t *testing.T) {
		if _, err := h.org.AddCheck(ctx, model.Check{
			Name: "api", URL: "http://example.com", IntervalSeconds: 60, TimeoutSeconds: 10, Enabled: true,
		}); err != nil {
			t.Fatalf("AddCheck: %v", err)
		}
		resp := h.do("POST", "/api/snoozes", h.actToken, map[string]any{
			"level": "subject", "subject": "api", "mode": "unsnooze", "until": time.Now().Add(time.Hour).Format(time.RFC3339),
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", resp.StatusCode, body(t, resp))
		}
		if got := decode[model.Snooze](t, resp); got.HostID != "" || got.Mode != model.SnoozeOff {
			t.Errorf("created = %+v, want an unsnooze with no host", got)
		}
	})
}

func TestSnoozesListWhatTheyHold(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()

	t.Run("none at all is an empty list", func(t *testing.T) {
		resp := h.do("GET", "/api/snoozes", h.readToken, nil)
		if b := strings.TrimSpace(body(t, resp)); b != "[]" {
			t.Errorf("body = %q, want []", b)
		}
	})

	created := decode[model.Snooze](t, h.do("POST", "/api/snoozes", h.actToken, map[string]any{
		"level": "host", "host": h.host.ID, "for": "1h",
	}))
	opened := time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)
	if _, err := h.org.OpenAlert(ctx, store.Alert{
		Key: "unit_failed|" + h.host.ID + "|shop.service", Kind: model.EventUnitFailed, HostID: h.host.ID,
		Subject: "shop.service", OpenedAt: opened, Severity: model.Critical, Message: "exit 1", HeldBy: created.ID,
	}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	other := decode[model.Snooze](t, h.do("POST", "/api/snoozes", h.actToken, map[string]any{"level": "org", "for": "2h"}))

	t.Run("a snooze lists the alert it holds", func(t *testing.T) {
		list := decode[[]model.Snooze](t, h.do("GET", "/api/snoozes", h.readToken, nil))
		if len(list) != 2 {
			t.Fatalf("snoozes = %+v, want two", list)
		}
		for _, sn := range list {
			switch sn.ID {
			case created.ID:
				want := model.HeldAlert{
					Kind: model.EventUnitFailed, HostID: h.host.ID, Subject: "shop.service",
					Severity: model.Critical, OpenedAt: opened,
				}
				if len(sn.Held) != 1 || sn.Held[0] != want {
					t.Errorf("held = %+v, want %+v", sn.Held, want)
				}
			case other.ID:
				if sn.Held == nil || len(sn.Held) != 0 {
					t.Errorf("held = %#v, want [] for a snooze that holds nothing", sn.Held)
				}
			}
		}
	})

	t.Run("the wire says [] and never null", func(t *testing.T) {
		raw := body(t, h.do("GET", "/api/snoozes", h.readToken, nil))
		if strings.Contains(raw, `"held":null`) || !strings.Contains(raw, `"held":[]`) {
			t.Errorf("body = %s, want held [] for the snooze that holds nothing", raw)
		}
	})
}

func TestDeleteSnooze(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	mine := decode[model.Snooze](t, h.do("POST", "/api/snoozes", h.actToken, map[string]any{"level": "org", "for": "1h"}))
	theirs, err := h.st.Org(h.bOrgID).AddSnooze(ctx, model.Snooze{
		Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("AddSnooze (other org): %v", err)
	}

	tests := []struct {
		name   string
		token  string
		id     string
		status int
	}{
		{"a read-only token", h.readToken, mine.ID, http.StatusForbidden},
		{"another organization's snooze", h.actToken, theirs.ID, http.StatusNotFound},
		{"its own snooze", h.actToken, mine.ID, http.StatusNoContent},
		{"again", h.actToken, mine.ID, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("DELETE", "/api/snoozes/"+tt.id, tt.token, nil)
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
		})
	}
	if _, err := h.st.Org(h.bOrgID).SnoozeByID(ctx, theirs.ID); err != nil {
		t.Errorf("the other organization's snooze = %v, want it untouched", err)
	}
}
