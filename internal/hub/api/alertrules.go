package api

import (
	"errors"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// alertRuleRequest is the body POST /api/alert-rules decodes into.
type alertRuleRequest struct {
	Name       string  `json:"name" api:"required"`
	Host       string  `json:"host,omitempty"` // id or name; omit to watch every host in the organization
	Metric     string  `json:"metric" api:"required"`
	Op         string  `json:"op" api:"required"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int     `json:"for_seconds"`
	Severity   string  `json:"severity" api:"required"`
}

// listAlertRules handles GET /api/alert-rules.
func (a *api) listAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := a.svc.ListAlertRules(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, rules)
}

// createAlertRule handles POST /api/alert-rules, replying with the created
// rule and 201.
func (a *api) createAlertRule(w http.ResponseWriter, r *http.Request) {
	var req alertRuleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.CreateAlertRule(r.Context(), principalFrom(r.Context()), model.AlertRule{
		Name:       req.Name,
		Metric:     req.Metric,
		Op:         req.Op,
		Threshold:  req.Threshold,
		ForSeconds: req.ForSeconds,
		Severity:   model.Severity(req.Severity),
		Enabled:    true,
	}, req.Host)
	if err != nil {
		// CreateAlertRule's failures are all about the body the caller sent --
		// a blank name, an unknown metric or op, a name already taken -- and
		// none of them is one of Service's sentinels, except a host that does
		// not resolve, which writeServiceError maps to 404 on its own.
		a.writeAlertRuleWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getAlertRule handles GET /api/alert-rules/{id}.
func (a *api) getAlertRule(w http.ResponseWriter, r *http.Request) {
	rule, err := a.svc.AlertRuleByID(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

// deleteAlertRule handles DELETE /api/alert-rules/{id}.
func (a *api) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteAlertRule(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeAlertRuleWriteError answers a CreateAlertRule failure. store.ErrNotFound
// means the named host does not resolve, which is a 404 like any other
// lookup; every other failure is a mistake in the body -- the same 400
// createCheck gives -- since AddAlertRule's own errors are never one of
// Service's sentinels either.
func (a *api) writeAlertRuleWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, hub.ErrForbidden) {
		a.writeServiceError(w, err)
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}
