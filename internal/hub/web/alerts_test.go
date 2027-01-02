package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAlertsPage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	operator, viewer := f.signIn(t, f.operator), f.signIn(t, f.member)
	if body := f.get(t, "/alerts", viewer).Body.String(); !strings.Contains(body, "no open alerts") {
		t.Errorf("an empty page does not say so:\n%s", body)
	}
	for _, a := range []store.Alert{
		{Key: "a", Kind: model.EventCheckDown, Subject: "gone.example", Message: "<b>down</b>"},
		{Key: "b", Kind: model.EventRunbookPending, Subject: "restart-web"},
	} {
		a.Severity = model.Warning
		if _, err := f.org.OpenAlert(ctx, a); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
	}
	alerts, err := f.org.OpenAlerts(ctx)
	if err != nil || len(alerts) != 2 {
		t.Fatalf("OpenAlerts = %+v, %v", alerts, err)
	}
	gone, waits := fmt.Sprintf("/alerts/%d/close", alerts[0].ID), fmt.Sprintf("/alerts/%d/close", alerts[1].ID)

	if !strings.Contains(f.get(t, "/", viewer).Body.String(), `<a class="tile-label" href="/alerts">`) {
		t.Error("the open alerts tile does not lead to the page")
	}
	body := f.get(t, "/alerts", operator).Body.String()
	for _, want := range []string{"gone.example", "&lt;b&gt;down", `action="` + gone + `"`, "restart-web",
		`<td class="text">&lt;b&gt;down`} {
		if !strings.Contains(body, want) {
			t.Errorf("an operator's page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, waits) {
		t.Errorf("the page offers to close an alert that waits on a decision:\n%s", body)
	}
	body = f.get(t, "/alerts", viewer).Body.String()
	if !strings.Contains(body, "gone.example") || strings.Contains(body, "/close") {
		t.Errorf("a viewer's page lacks the alert or offers to close it:\n%s", body)
	}

	if rec := f.post(t, gone, url.Values{}, viewer); rec.Code != http.StatusForbidden {
		t.Errorf("a viewer's close = %d, want 403", rec.Code)
	}
	rec := f.post(t, waits, url.Values{}, operator)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Not closed: this alert waits on a decision") ||
		!strings.Contains(rec.Body.String(), "restart-web") {
		t.Errorf("a refused close = %d, want 409 with the reason on the page:\n%s", rec.Code, rec.Body)
	}
	if rec := f.post(t, "/alerts/x/close", url.Values{}, operator); rec.Code != http.StatusNotFound {
		t.Errorf("a close of no alert = %d, want 404", rec.Code)
	}
	rec = f.post(t, gone, url.Values{}, operator)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/alerts" {
		t.Errorf("a close = %d to %q, want 303 to /alerts", rec.Code, rec.Header().Get("Location"))
	}
	if body := f.get(t, "/alerts", operator).Body.String(); strings.Contains(body, "gone.example") {
		t.Errorf("the closed alert is still listed:\n%s", body)
	}
}
