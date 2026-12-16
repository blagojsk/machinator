package api

import (
	"net/http"
	"time"
)

// anomalies handles GET /api/anomalies?host=&since=. host is optional and
// means every host when left out.
func (a *api) anomalies(w http.ResponseWriter, r *http.Request) {
	since, err := parseSince(r, time.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	found, err := a.svc.Anomalies(r.Context(), principalFrom(r.Context()), r.URL.Query().Get("host"), since)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, found)
}
