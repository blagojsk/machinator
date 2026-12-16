package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// Defaults for a check whose creator left a field out. AddCheck itself only
// enforces the floor those fields must clear; a request that omits them
// entirely is defaulted here, once, before it ever reaches the store.
const (
	defaultCheckInterval = 60
	defaultCheckTimeout  = 10
)

// checkRequest is the body POST /api/checks decodes into. Enabled is a
// pointer because its default — true — has to be told apart from a caller who
// explicitly asked for false; the other fields default on their zero value
// because zero is never a value a caller means to send for any of them.
type checkRequest struct {
	Name            string `json:"name" api:"required"`
	URL             string `json:"url" api:"required"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	ExpectStatus    int    `json:"expect_status"`
	Enabled         *bool  `json:"enabled"`
	// Application is the id of the application the check counts against.
	Application string `json:"application"`
}

// createCheck handles POST /api/checks, replying with the created check and
// 201.
func (a *api) createCheck(w http.ResponseWriter, r *http.Request) {
	var req checkRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	c := model.Check{
		Name:            req.Name,
		URL:             req.URL,
		IntervalSeconds: req.IntervalSeconds,
		TimeoutSeconds:  req.TimeoutSeconds,
		ExpectStatus:    req.ExpectStatus,
		Enabled:         true,
		ApplicationID:   req.Application,
	}
	if c.IntervalSeconds == 0 {
		c.IntervalSeconds = defaultCheckInterval
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = defaultCheckTimeout
	}
	if req.Enabled != nil {
		c.Enabled = *req.Enabled
	}
	created, err := a.svc.AddCheck(r.Context(), principalFrom(r.Context()), c)
	if err != nil {
		// AddCheck's failures are all about the body the caller sent — a blank
		// name, an interval below the floor, a name already taken — so a
		// plain one is a 400, never the 500 the generic mapper would give;
		// an application that is not the caller's is the sentinel's 404.
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// listChecks handles GET /api/checks: every check with its latest result.
func (a *api) listChecks(w http.ResponseWriter, r *http.Request) {
	checks, err := a.svc.Checks(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, checks)
}

// deleteCheck handles DELETE /api/checks/{id}.
func (a *api) deleteCheck(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	if err := a.svc.DeleteCheck(r.Context(), principalFrom(r.Context()), id); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkResults handles GET /api/checks/{id}/results?since=24h. {id} accepts
// either a check's id or its name, through ResolveCheck.
func (a *api) checkResults(w http.ResponseWriter, r *http.Request) {
	check, err := a.svc.ResolveCheck(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	since, err := parseSince(r, time.Now(), defaultChecksSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	results, err := a.svc.CheckResults(r.Context(), principalFrom(r.Context()), check.ID, since)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, results)
}
