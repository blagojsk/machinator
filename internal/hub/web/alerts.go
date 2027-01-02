package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// alertsPage is what "/alerts" renders.
type alertsPage struct {
	page
	Alerts     []alertRow
	CanOperate bool
	Error      string // why a close was refused
}

// alertRow is one open alert, with its host id resolved to a name.
type alertRow struct {
	ID       int64
	OpenedAt time.Time
	Severity model.Severity
	Host     string
	Kind     string
	Subject  string
	Message  string
	Held     bool
	Waits    bool // it waits on a decision, so there is nothing to close
}

// handleAlerts serves "GET /alerts".
func (s *server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	s.renderAlerts(w, r, http.StatusOK, "")
}

func (s *server) renderAlerts(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	alerts, err := s.svc.ListAlerts(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	hosts, err := s.svc.ListHosts(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	names := make(map[string]string, len(hosts))
	for _, h := range hosts {
		names[h.ID] = h.Name
	}
	rows := make([]alertRow, 0, len(alerts))
	for _, a := range alerts {
		rows = append(rows, alertRow{
			ID: a.ID, OpenedAt: a.OpenedAt, Severity: a.Severity, Host: dashIfEmpty(names[a.HostID]), Kind: a.Kind,
			Subject: dashIfEmpty(a.Subject), Message: a.Message, Held: a.HeldBy != "",
			Waits: hub.AlertWaits(a.Kind),
		})
	}
	s.renderStatus(w, status, "alerts", alertsPage{
		page: s.newPage("alerts", viewer), Alerts: rows, CanOperate: canOperate(viewer.Role), Error: problem,
	})
}

// handleCloseAlert serves "POST /alerts/{id}/close". A refusal is read on the page itself.
func (s *server) handleCloseAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "alert")
		return
	}
	_, err = s.svc.CloseAlert(r.Context(), viewerFrom(r.Context()).Principal(), id)
	switch {
	case hub.IsAlertRefusal(err):
		s.renderAlerts(w, r, http.StatusConflict, "Not closed: "+err.Error()+".")
	case err != nil:
		s.serverError(w, err)
	default:
		http.Redirect(w, r, "/alerts", http.StatusSeeOther)
	}
}
