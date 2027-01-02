package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// grantRequest is the body POST /api/projects/{project}/members decodes into.
type grantRequest struct {
	User string     `json:"user" api:"required"`
	Role model.Role `json:"role" api:"required"`
}

// listProjectMembers handles GET /api/project-members, narrowed by ?project=.
func (a *api) listProjectMembers(w http.ResponseWriter, r *http.Request) {
	grants, err := a.svc.ProjectMembers(r.Context(), principalFrom(r.Context()), r.URL.Query().Get("project"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, grants)
}

// grantProjectAccess handles POST /api/projects/{project}/members: 201 for a new grant and 200 for a replaced role.
func (a *api) grantProjectAccess(w http.ResponseWriter, r *http.Request) {
	var req grantRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	grant, created, err := a.svc.GrantProjectAccess(r.Context(), principalFrom(r.Context()),
		r.PathValue("project"), req.User, req.Role)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, grant)
}

// revokeProjectAccess handles DELETE /api/projects/{project}/members/{user}.
func (a *api) revokeProjectAccess(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.RevokeProjectAccess(r.Context(), principalFrom(r.Context()),
		r.PathValue("project"), r.PathValue("user")); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
