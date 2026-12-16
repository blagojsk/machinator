package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
)

// previewSettingsRequest is the body of a settings write. A field left out keeps what the application has; the
// host is an id or a name.
type previewSettingsRequest struct {
	Enabled    *bool    `json:"enabled"`
	Host       *string  `json:"host"`
	MaxCount   *int     `json:"max_count"`
	MaxAgeDays *int     `json:"max_age_days"`
	CPUs       *float64 `json:"cpus"`
	Memory     *uint64  `json:"memory"`
}

// previewRequest is the body of a manual request: a pull request number, or a branch with the label its name is
// made from. Both or neither is a 400 from Service.
type previewRequest struct {
	PullRequest int    `json:"pull_request"`
	Branch      string `json:"branch"`
	Label       string `json:"label"`
}

// listPreviews handles GET /api/previews.
func (a *api) listPreviews(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, err := a.svc.Previews(r.Context(), principalFrom(r.Context()), hub.PreviewFilter{
		Project: q.Get("project"), Environment: q.Get("environment"), Application: q.Get("application"),
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeList(w, http.StatusOK, rows)
}

// getPreviewSettings handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/previews/settings.
func (a *api) getPreviewSettings(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	settings, err := a.svc.PreviewSettings(r.Context(), principalFrom(r.Context()), app.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// setPreviewSettings handles PUT
// /api/projects/{project}/environments/{env}/applications/{app}/previews/settings.
func (a *api) setPreviewSettings(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req previewSettingsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	settings, err := a.svc.SetPreviewSettings(r.Context(), principalFrom(r.Context()), app.ID, hub.PreviewSettingsUpdate{
		Enabled: req.Enabled, Host: req.Host, MaxCount: req.MaxCount, MaxAgeDays: req.MaxAgeDays, CPUs: req.CPUs,
		Memory: req.Memory,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// createPreview handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/previews. It answers 202: the deploy has not run yet.
func (a *api) createPreview(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req previewRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	pv, err := a.svc.CreatePreview(r.Context(), principalFrom(r.Context()), hub.PreviewRequest{
		ApplicationID: app.ID, PullRequest: req.PullRequest, Branch: req.Branch, Label: req.Label,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, pv)
}

// deletePreview handles DELETE /api/previews/{id}. It answers 202 with the preview in removing: the host has not
// been asked yet.
func (a *api) deletePreview(w http.ResponseWriter, r *http.Request) {
	pv, err := a.svc.RemovePreview(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, pv)
}
