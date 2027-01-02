package mcpserver_test

import (
	"context"
	"testing"
	"time"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestSnoozeTools(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	ctx := context.Background()

	reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	actor := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))

	t.Run("a read-only token cannot add or remove", func(t *testing.T) {
		for _, c := range []struct {
			tool string
			args map[string]any
		}{
			{"add_snooze", map[string]any{"level": "org", "for": "1h"}},
			{"remove_snooze", map[string]any{"id": "deadbeef"}},
		} {
			res := callTool(t, reader, c.tool, c.args)
			if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
				t.Errorf("%s with a read-only token: IsError = %v, content = %q", c.tool, res.IsError, contentText(t, res))
			}
		}
	})

	var created model.Snooze
	t.Run("a host snooze by name", func(t *testing.T) {
		before := time.Now()
		res := callTool(t, actor, "add_snooze", map[string]any{"level": "host", "host": host.Name, "for": "2h"})
		if res.IsError {
			t.Fatalf("add_snooze: IsError, content = %v", res.Content)
		}
		decode(t, res, &created)
		if created.Level != model.SnoozeHost || created.HostID != host.ID || created.Mode != model.SnoozeOn || !created.Active {
			t.Errorf("created = %+v, want an active host snooze on %s", created, host.ID)
		}
		if d := created.Until.Sub(before); d < 119*time.Minute || d > 121*time.Minute {
			t.Errorf("until is %v from now, want two hours", d)
		}
		if created.Held == nil || len(created.Held) != 0 {
			t.Errorf("held = %#v, want []", created.Held)
		}
	})

	t.Run("an invalid snooze is a tool error the caller can read", func(t *testing.T) {
		res := callTool(t, actor, "add_snooze", map[string]any{"level": "org", "for": "800h"})
		if !res.IsError {
			t.Fatalf("add_snooze past 30 days: IsError = false, want true")
		}
	})

	t.Run("an AI operator reads what is held", func(t *testing.T) {
		if _, err := f.org.OpenAlert(ctx, store.Alert{
			Key: "unit_failed|" + host.ID + "|shop.service", Kind: model.EventUnitFailed, HostID: host.ID,
			Subject: "shop.service", Severity: model.Critical, Message: "exit 1", HeldBy: created.ID,
		}); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		var list []model.Snooze
		decode(t, callTool(t, reader, "list_snoozes", nil), &list)
		if len(list) != 1 || len(list[0].Held) != 1 {
			t.Fatalf("list_snoozes = %+v, want the snooze holding one alert", list)
		}
		h := list[0].Held[0]
		if h.Kind != model.EventUnitFailed || h.HostID != host.ID || h.Subject != "shop.service" ||
			h.Severity != model.Critical || h.OpenedAt.IsZero() {
			t.Errorf("held = %+v, want kind, host_id, subject, severity and opened_at", h)
		}
	})

	t.Run("removing returns the snooze and decides its alerts again", func(t *testing.T) {
		var removed model.Snooze
		decode(t, callTool(t, actor, "remove_snooze", map[string]any{"id": created.ID}), &removed)
		if removed.ID != created.ID || len(removed.Held) != 1 {
			t.Errorf("removed = %+v, want the snooze with what it held", removed)
		}
		held, err := f.org.HeldAlerts(ctx)
		if err != nil || len(held) != 0 {
			t.Errorf("HeldAlerts after the removal = %+v, %v, want none", held, err)
		}
		if res := callTool(t, actor, "remove_snooze", map[string]any{"id": created.ID}); !res.IsError {
			t.Error("removing it again: IsError = false, want not found")
		}
	})

	t.Run("another organization's snooze is not found", func(t *testing.T) {
		other, _ := f.seedOther(t)
		theirs, err := f.st.Org(other.OrgID).AddSnooze(ctx, model.Snooze{
			Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("AddSnooze (other org): %v", err)
		}
		res := callTool(t, actor, "remove_snooze", map[string]any{"id": theirs.ID})
		if !res.IsError || contentText(t, res) != `not found: snooze "`+theirs.ID+`"` {
			t.Errorf("remove_snooze of a foreign snooze: IsError = %v, content = %q", res.IsError, contentText(t, res))
		}
	})
}
