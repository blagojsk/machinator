package api

import (
	"net/http"
	"time"
)

// incidentSummary handles GET /api/incidents/summary?host=&check=&since=.
// Exactly one of host and check is expected; IncidentSummary itself decides
// what to do when both or neither are given, and writeServiceError maps
// hub.ErrIncidentSubjectRequired to 400.
func (a *api) incidentSummary(w http.ResponseWriter, r *http.Request) {
	since, err := parseSince(r, time.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	summary, err := a.svc.IncidentSummary(r.Context(), principalFrom(r.Context()), q.Get("host"), q.Get("check"), since)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
