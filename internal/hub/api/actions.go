package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// unitLogs handles
// GET /api/hosts/{host}/units/{unit}/logs?lines=100&since=&match=.
func (a *api) unitLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := a.logQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.svc.UnitLogs(r.Context(), host, r.PathValue("unit"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// logQuery reads the lines, since and match query parameters every logs
// endpoint takes, shared so the two never drift apart. since and match are
// forwarded raw, unlike a metrics or events since: a logs request has no
// default window, and Service does its own validation on what it is given.
func (a *api) logQuery(r *http.Request) (hub.LogQuery, error) {
	lines, err := parseIntParam(r, "lines", defaultLines)
	if err != nil {
		return hub.LogQuery{}, err
	}
	q := r.URL.Query()
	return hub.LogQuery{Lines: lines, Since: q.Get("since"), Match: q.Get("match")}, nil
}

// containerLogs handles
// GET /api/hosts/{host}/containers/{container}/logs?lines=100&since=&match=.
func (a *api) containerLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := a.logQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.svc.ContainerLogs(r.Context(), principalFrom(r.Context()), host, r.PathValue("container"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
