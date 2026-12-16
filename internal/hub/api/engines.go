package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// engineRequest is the body POST /api/hosts/{host}/engines decodes into. A postgresql target names exactly one of
// Database and URL, an nginx target no Database and an optional URL.
type engineRequest struct {
	Kind     string `json:"kind" api:"required"`
	Name     string `json:"name" api:"required"`
	Database string `json:"database"`
	URL      string `json:"url"`
}

// listEngines handles GET /api/hosts/{host}/engines.
func (a *api) listEngines(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	targets, err := a.svc.Engines(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, targets)
}

// setEngine handles POST /api/hosts/{host}/engines: an upsert by name, 201 for a target the host did not have and
// 200 for one it did. The URL in the body is never echoed.
func (a *api) setEngine(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req engineRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	target, created, err := a.svc.SetEngine(r.Context(), principalFrom(r.Context()), host, hub.EngineInput{
		Kind: model.EngineKind(req.Kind), Name: req.Name, Database: req.Database, URL: req.URL,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, target)
}

// removeEngine handles DELETE /api/hosts/{host}/engines/{engine}.
func (a *api) removeEngine(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	if err := a.svc.RemoveEngine(r.Context(), principalFrom(r.Context()), host, r.PathValue("engine")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// engineMetrics handles GET /api/hosts/{host}/engines/{engine}/metrics?since&step.
func (a *api) engineMetrics(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	since, err := parseSince(r, a.svc.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	step, err := parseStep(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	samples, tier, err := a.svc.EngineMetrics(r.Context(), principalFrom(r.Context()), host, r.PathValue("engine"), since, step)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeMetrics(w, tier, samples)
}
