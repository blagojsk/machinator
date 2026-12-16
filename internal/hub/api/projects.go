package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// projectRequest is the body POST and PUT /api/projects decode into.
type projectRequest struct {
	Name        string `json:"name" api:"required"`
	Description string `json:"description"`
}

// environmentRequest is the body an environment is created or renamed with.
type environmentRequest struct {
	Name string `json:"name" api:"required"`
}

// applicationRequest is the body an application is created or replaced with.
// Source is an object the API does not interpret; Hosts are host ids or the
// names they were added with, which Service resolves.
//
// SourceID is spelled source_id and not source because source is already the
// object above: the git source is a credential the repository is reached
// with, not the definition of where the application comes from.
type applicationRequest struct {
	Name        string         `json:"name" api:"required"`
	Kind        string         `json:"kind" api:"required"`
	Source      map[string]any `json:"source"`
	Hosts       []string       `json:"hosts"`
	SourceID    string         `json:"source_id"`
	BaseDir     string         `json:"base_dir"`
	WatchPaths  []string       `json:"watch_paths"`
	RegistryID  string         `json:"registry_id"`
	BuildHostID string         `json:"build_host_id"`
}

// listProjects handles GET /api/projects.
func (a *api) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := a.svc.ListProjects(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, projects)
}

// createProject handles POST /api/projects, replying with the created
// project and 201. Its two environments are created with it; GET
// /api/projects/{project}/environments is where they are read back.
func (a *api) createProject(w http.ResponseWriter, r *http.Request) {
	var req projectRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddProject(r.Context(), principalFrom(r.Context()), req.Name, req.Description)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getProject handles GET /api/projects/{project}.
func (a *api) getProject(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, project)
}

// updateProject handles PUT /api/projects/{project}.
func (a *api) updateProject(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	var req projectRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	updated, err := a.svc.UpdateProject(r.Context(), principalFrom(r.Context()), project.ID, req.Name, req.Description)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// deleteProject handles DELETE /api/projects/{project}.
func (a *api) deleteProject(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeleteProject(r.Context(), principalFrom(r.Context()), project.ID); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listEnvironments handles GET /api/projects/{project}/environments.
func (a *api) listEnvironments(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	envs, err := a.svc.ListEnvironments(r.Context(), principalFrom(r.Context()), project.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, envs)
}

// createEnvironment handles POST /api/projects/{project}/environments.
func (a *api) createEnvironment(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	var req environmentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddEnvironment(r.Context(), principalFrom(r.Context()), project.ID, req.Name)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getEnvironment handles GET /api/projects/{project}/environments/{env}.
func (a *api) getEnvironment(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, env)
}

// updateEnvironment handles PUT /api/projects/{project}/environments/{env}.
func (a *api) updateEnvironment(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	var req environmentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	updated, err := a.svc.UpdateEnvironment(r.Context(), principalFrom(r.Context()), env.ID, req.Name)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// deleteEnvironment handles DELETE /api/projects/{project}/environments/{env}.
func (a *api) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeleteEnvironment(r.Context(), principalFrom(r.Context()), env.ID); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listApplications handles GET
// /api/projects/{project}/environments/{env}/applications.
func (a *api) listApplications(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	apps, err := a.svc.ListApplications(r.Context(), principalFrom(r.Context()),
		store.ApplicationFilter{EnvironmentID: env.ID})
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, apps)
}

// listAllApplications handles GET
// /api/applications?project=&environment=&host=: the flat view an operator
// asking "what runs on web-1?" wants, and the one list_applications is thin
// over.
func (a *api) listAllApplications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := principalFrom(ctx)
	q := r.URL.Query()
	var filter store.ApplicationFilter
	if name := q.Get("project"); name != "" {
		project, err := a.svc.ResolveProject(ctx, principal, name)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		filter.ProjectID = project.ID
	}
	if name := q.Get("environment"); name != "" {
		// Without a project an environment name is ambiguous -- the name is
		// unique per project -- so the pair is resolved together and an
		// environment named on its own has to be an id.
		env, err := a.svc.ResolveEnvironment(ctx, principal, filter.ProjectID, name)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		filter.EnvironmentID = env.ID
	}
	if name := q.Get("host"); name != "" {
		host, err := a.svc.ResolveHost(ctx, principal, name)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		filter.HostID = host.ID
	}
	apps, err := a.svc.ListApplications(ctx, principal, filter)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, apps)
}

// createApplication handles POST
// /api/projects/{project}/environments/{env}/applications.
func (a *api) createApplication(w http.ResponseWriter, r *http.Request) {
	project, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	var req applicationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddApplication(r.Context(), principalFrom(r.Context()), model.Application{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		Name:          req.Name,
		Kind:          model.ApplicationKind(req.Kind),
		Source:        model.Source(req.Source),
		Hosts:         req.Hosts,
		SourceID:      req.SourceID,
		BaseDir:       req.BaseDir,
		WatchPaths:    req.WatchPaths,
		RegistryID:    req.RegistryID,
		BuildHostID:   req.BuildHostID,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getApplication handles GET
// /api/projects/{project}/environments/{env}/applications/{app}.
func (a *api) getApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, app)
}

// updateApplication handles PUT
// /api/projects/{project}/environments/{env}/applications/{app}. The body
// replaces the application: what it leaves out is cleared, never kept.
func (a *api) updateApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req applicationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	app.Name = req.Name
	app.Kind = model.ApplicationKind(req.Kind)
	app.Source = model.Source(req.Source)
	app.Hosts = req.Hosts
	app.SourceID = req.SourceID
	app.BaseDir = req.BaseDir
	app.WatchPaths = req.WatchPaths
	app.RegistryID = req.RegistryID
	app.BuildHostID = req.BuildHostID
	updated, err := a.svc.UpdateApplication(r.Context(), principalFrom(r.Context()), app)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// deleteApplication handles DELETE
// /api/projects/{project}/environments/{env}/applications/{app}.
func (a *api) deleteApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeleteApplication(r.Context(), principalFrom(r.Context()), app.ID); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listTags handles GET /api/tags?tag=&kind=&target=.
func (a *api) listTags(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tags, err := a.svc.Tags(r.Context(), principalFrom(r.Context()), store.TagFilter{
		Kind:     model.TagKind(q.Get("kind")),
		TargetID: q.Get("target"),
		Tag:      q.Get("tag"),
	})
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, tags)
}

// setTag handles PUT /api/tags/{kind}/{id}/{tag}, answering 204 whether the
// tag was already there or not: a tag exists or it does not.
func (a *api) setTag(w http.ResponseWriter, r *http.Request) {
	kind, ok := tagKind(w, r)
	if !ok {
		return
	}
	err := a.svc.SetTag(r.Context(), principalFrom(r.Context()), kind, r.PathValue("id"), r.PathValue("tag"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unsetTag handles DELETE /api/tags/{kind}/{id}/{tag}.
func (a *api) unsetTag(w http.ResponseWriter, r *http.Request) {
	kind, ok := tagKind(w, r)
	if !ok {
		return
	}
	err := a.svc.UnsetTag(r.Context(), principalFrom(r.Context()), kind, r.PathValue("id"), r.PathValue("tag"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// tagKind reads the {kind} segment, refusing one that is not a tag kind
// before the request reaches the service.
func tagKind(w http.ResponseWriter, r *http.Request) (model.TagKind, bool) {
	kind := model.TagKind(r.PathValue("kind"))
	if !kind.Valid() {
		writeError(w, http.StatusBadRequest, "kind: use project, environment, application or host")
		return "", false
	}
	return kind, true
}

// resolveProject turns the {project} path value into a project, writing the
// response itself and returning false when it could not.
func (a *api) resolveProject(w http.ResponseWriter, r *http.Request) (model.Project, bool) {
	project, err := a.svc.ResolveProject(r.Context(), principalFrom(r.Context()), r.PathValue("project"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Project{}, false
	}
	return project, true
}

// resolveEnvironment turns {project} and {env} into both, since an
// environment's name is unique only inside its project.
func (a *api) resolveEnvironment(w http.ResponseWriter, r *http.Request) (model.Project, model.Environment, bool) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return model.Project{}, model.Environment{}, false
	}
	env, err := a.svc.ResolveEnvironment(r.Context(), principalFrom(r.Context()), project.ID, r.PathValue("env"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Project{}, model.Environment{}, false
	}
	return project, env, true
}

// resolveApplication turns {project}, {env} and {app} into the application.
func (a *api) resolveApplication(w http.ResponseWriter, r *http.Request) (model.Application, bool) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return model.Application{}, false
	}
	app, err := a.svc.ResolveApplication(r.Context(), principalFrom(r.Context()), env.ID, r.PathValue("app"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Application{}, false
	}
	return app, true
}
