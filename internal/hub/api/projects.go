package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// listProjects handles GET /api/projects.
func (a *api) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := a.svc.ListProjects(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, projects)
}

// getProject handles GET /api/projects/{project}.
func (a *api) getProject(w http.ResponseWriter, r *http.Request) {
	project, ok := a.resolveProject(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, project)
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

// getEnvironment handles GET /api/projects/{project}/environments/{env}.
func (a *api) getEnvironment(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, env)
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

// getApplication handles GET
// /api/projects/{project}/environments/{env}/applications/{app}.
func (a *api) getApplication(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, app)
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
