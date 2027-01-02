package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAlertRoutes(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	open := func(org *store.OrgStore, kind, hostID, subject string) int64 {
		t.Helper()
		a := store.Alert{Key: kind + "|" + hostID + "|" + subject, Kind: kind, HostID: hostID, Subject: subject,
			Severity: model.Warning, Message: "it went wrong"}
		if _, err := org.OpenAlert(ctx, a); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		alerts, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		return alerts[len(alerts)-1].ID
	}
	list := func() []model.Alert {
		t.Helper()
		return decode[[]model.Alert](t, h.do("GET", "/api/alerts", h.readToken, nil))
	}

	if got := strings.TrimSpace(body(t, h.do("GET", "/api/alerts", h.readToken, nil))); got != "[]" {
		t.Errorf("no alerts = %s, want []", got)
	}
	gone := open(h.org, model.EventUnitRestarted, h.host.ID, "api.service")
	waits := open(h.org, model.EventRunbookPending, "", "restart-web")
	theirs := open(h.st.Org(h.bOrgID), model.EventUnitRestarted, "", "api.service")
	if got := list(); len(got) != 2 || got[0].ID != gone || got[0].HostID != h.host.ID || got[0].OpenedAt.IsZero() {
		t.Fatalf("alerts = %+v, want the two of this organization, oldest first", got)
	}

	tests := []struct {
		name, id, token string
		status          int
		says            string
	}{
		{"a read-only token", fmt.Sprint(gone), h.readToken, http.StatusForbidden, ""},
		{"an id that is no number", "x", h.actToken, http.StatusBadRequest, "id"},
		{"no such alert", "999999", h.actToken, http.StatusNotFound, "not found"},
		{"another organization's", fmt.Sprint(theirs), h.actToken, http.StatusNotFound, "not found"},
		{"one that waits on a decision", fmt.Sprint(waits), h.actToken, http.StatusConflict, "waits on a decision"},
		{"one whose problem is gone", fmt.Sprint(gone), h.actToken, http.StatusOK, `"resolved_at":"`},
		{"the same again", fmt.Sprint(gone), h.actToken, http.StatusOK, `"resolved_at":"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/alerts/"+tt.id+"/close", tt.token, nil)
			status, text := resp.StatusCode, body(t, resp)
			if status != tt.status || !strings.Contains(text, tt.says) {
				t.Errorf("= %d %s, want %d saying %q", status, text, tt.status, tt.says)
			}
		})
	}
	if got := list(); len(got) != 1 || got[0].ID != waits {
		t.Errorf("open afterwards = %+v, want the refused one alone", got)
	}
}
