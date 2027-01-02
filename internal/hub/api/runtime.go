package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// An application's runtime settings and its scheduled tasks. Both hang off
// the application path every other application endpoint uses, so an
// application another organization holds is 404 here exactly as it is there.

// taskRequest is the body a task is created with. The id, the organization
// and the application are the path's and the store's, never the body's.
type taskRequest struct {
	Name     string   `json:"name" api:"required"`
	Service  string   `json:"service"`
	Argv     []string `json:"argv"`
	Schedule string   `json:"schedule" api:"required"`
	Enabled  *bool    `json:"enabled"`
}

// getApplicationSettings handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/settings.
func (a *api) getApplicationSettings(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, app.Settings)
}

// setApplicationSettings handles PUT
// /api/projects/{project}/environments/{env}/applications/{app}/settings. It
// replaces the settings whole and answers with what is now stored; a setting
// that could not be rendered into a compose file is 400 with the reason.
func (a *api) setApplicationSettings(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var settings model.RuntimeSettings
	if err := decodeJSON(w, r, &settings); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	updated, err := a.svc.SetApplicationSettings(r.Context(), principalFrom(r.Context()), app, settings)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Settings)
}

// listApplicationTasks handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/tasks.
func (a *api) listApplicationTasks(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	tasks, err := a.svc.ListApplicationTasks(r.Context(), principalFrom(r.Context()), app.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, tasks)
}

// createApplicationTask handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/tasks.
func (a *api) createApplicationTask(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req taskRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.writeServiceError(w, hub.ErrMonitorOnly)
		return
	}
	// A task nobody said anything about is enabled: the point of writing one
	// down is that it runs, and "enabled": false is how a caller says
	// otherwise.
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	created, err := a.svc.AddApplicationTask(r.Context(), principalFrom(r.Context()), app, model.ApplicationTask{
		Name:     req.Name,
		Service:  req.Service,
		Argv:     req.Argv,
		Schedule: req.Schedule,
		Enabled:  enabled,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteApplicationTask handles DELETE
// /api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}.
func (a *api) deleteApplicationTask(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	err := a.svc.DeleteApplicationTask(r.Context(), principalFrom(r.Context()), app, r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// runApplicationTask handles POST
// /api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}/run.
// It answers the way a restart does: 200 with the task's own output, 503 when
// no host of the application is reporting, 504 when the host took the command
// and never answered.
func (a *api) runApplicationTask(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	principal := principalFrom(r.Context())
	task, err := a.svc.ApplicationTask(r.Context(), principal, app, r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	res, err := a.svc.RunApplicationTask(r.Context(), principal, app, task)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
