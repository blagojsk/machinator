package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAlertTools(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	ctx := context.Background()
	reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	actor := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	find := func(subject string) model.Alert {
		t.Helper()
		var list []model.Alert
		decode(t, callTool(t, reader, "list_alerts", nil), &list)
		for _, a := range list {
			if a.Subject == subject {
				return a
			}
		}
		return model.Alert{}
	}
	for subject, kind := range map[string]string{
		"gone.service": model.EventUnitRestarted, "restart-web": model.EventRunbookPending,
	} {
		_, err := f.org.OpenAlert(ctx, store.Alert{Key: subject, Kind: kind, HostID: host.ID, Subject: subject,
			Severity: model.Warning, Message: "it went wrong"})
		if err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
	}
	gone, waits := find("gone.service"), find("restart-web")
	if gone.ID == 0 || gone.HostID != host.ID || gone.Message != "it went wrong" || waits.ID == 0 {
		t.Fatalf("list_alerts = %+v and %+v", gone, waits)
	}

	refused := []struct {
		name string
		id   int64
		says string
	}{
		{"no such alert", 999999, "not found"},
		{"one that waits on a decision", waits.ID, "waits on a decision"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, actor, "close_alert", map[string]any{"id": tt.id})
			if !res.IsError || !strings.Contains(contentText(t, res), tt.says) {
				t.Errorf("IsError = %v, %q; want %q", res.IsError, contentText(t, res), tt.says)
			}
		})
	}
	res := callTool(t, reader, "close_alert", map[string]any{"id": gone.ID})
	if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
		t.Errorf("a read-only token: IsError = %v, %q", res.IsError, contentText(t, res))
	}
	var closed model.Alert
	decode(t, callTool(t, actor, "close_alert", map[string]any{"id": gone.ID}), &closed)
	if closed.ID != gone.ID || closed.ResolvedAt == nil || find("gone.service").ID != 0 {
		t.Errorf("closed = %+v, want it resolved and off the list", closed)
	}
}
