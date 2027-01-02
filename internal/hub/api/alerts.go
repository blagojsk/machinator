package api

import (
	"net/http"
	"strconv"
)

// listAlerts handles GET /api/alerts: the open ones, oldest first.
func (a *api) listAlerts(w http.ResponseWriter, r *http.Request) {
	alerts, err := a.svc.ListAlerts(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, alerts)
}

// closeAlert handles POST /api/alerts/{id}/close, replying with the alert as it then stands.
func (a *api) closeAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	closed, err := a.svc.CloseAlert(r.Context(), principalFrom(r.Context()), id)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, closed)
}
