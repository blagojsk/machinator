package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/model"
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
		// A blank name, an unknown metric or op, or a name already taken is a
		// refusal and a 400; a host that does not resolve is the sentinel's 404.
		a.writeRequestError(w, err)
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
