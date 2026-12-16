package api

import (
	"io"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// variableRequest is the body PUT /api/variables decodes into. Setting a
// variable is idempotent, which is why this is a PUT with the scope in the
// body rather than a POST to a collection.
type variableRequest struct {
	Scope     string `json:"scope" api:"required"`
	ScopeID   string `json:"scope_id"`
	Name      string `json:"name" api:"required"`
	Value     string `json:"value"`
	Secret    bool   `json:"secret"`
	BuildTime bool   `json:"build_time"`
}

// listVariables handles GET /api/variables?scope=&id=. Every secret's value
// is [model.Redacted]; there is no parameter that widens that.
func (a *api) listVariables(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := model.VariableScope(q.Get("scope"))
	if scope != "" && !scope.Valid() {
		writeError(w, http.StatusBadRequest, "scope: use organization, project, environment or application")
		return
	}
	vars, err := a.svc.Variables(r.Context(), principalFrom(r.Context()),
		store.VariableFilter{Scope: scope, ScopeID: q.Get("id")})
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, vars)
}

// setVariable handles PUT /api/variables, replying with the stored variable —
// its value redacted when it is a secret, so the response cannot echo one
// back into a log.
func (a *api) setVariable(w http.ResponseWriter, r *http.Request) {
	var req variableRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	stored, err := a.svc.SetVariable(r.Context(), principalFrom(r.Context()), model.Variable{
		Scope:     model.VariableScope(req.Scope),
		ScopeID:   req.ScopeID,
		Name:      req.Name,
		Value:     req.Value,
		Secret:    req.Secret,
		BuildTime: req.BuildTime,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stored)
}

// deleteVariable handles DELETE /api/variables/{id}.
func (a *api) deleteVariable(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteVariable(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// importVariables handles POST /api/variables/import?scope=&id=&secret=&build_time=.
// The body is the .env file itself rather than JSON carrying one: an operator
// pipes a file at this, and a JSON envelope would mean escaping every line of
// it first.
func (a *api) importVariables(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := model.VariableScope(q.Get("scope"))
	if !scope.Valid() {
		writeError(w, http.StatusBadRequest, "scope: use organization, project, environment or application")
		return
	}
	secret, err := hub.ParseBool(q.Get("secret"), false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "secret: "+err.Error())
		return
	}
	buildTime, err := hub.ParseBool(q.Get("build_time"), false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "build_time: "+err.Error())
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	imported, err := a.svc.ImportVariables(r.Context(), principalFrom(r.Context()),
		scope, q.Get("id"), string(body), secret, buildTime)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeList(w, http.StatusOK, imported)
}

// resolvedVariables handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/variables/resolved:
// the four scopes merged, in the order a deploy would apply them.
//
// It takes the act scope even though it reads nothing else does, and it still
// redacts every secret. The only thing that ever sees a secret's value is the
// deploy that injects it.
func (a *api) resolvedVariables(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	resolved, err := a.svc.ResolvedVariables(r.Context(), principalFrom(r.Context()), app.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, hub.Redact(resolved))
}
