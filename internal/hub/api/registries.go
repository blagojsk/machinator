package api

import (
	"net/http"
)

// registryRequest is the body POST /api/registries decodes into. All four
// fields are required: a registry credential is the whole of what
// `docker login` takes, and one missing half is a login that fails on a host
// minutes later rather than here.
type registryRequest struct {
	Name     string `json:"name" api:"required"`
	Server   string `json:"server" api:"required"`
	Username string `json:"username" api:"required"`
	Password string `json:"password" api:"required"`
}

// listRegistries handles GET /api/registries. A registry's password is not on
// the record at all, so there is nothing here to redact -- and no endpoint
// anywhere returns one.
func (a *api) listRegistries(w http.ResponseWriter, r *http.Request) {
	registries, err := a.svc.ListRegistries(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, registries)
}

// createRegistry handles POST /api/registries. The response is the record
// every reader sees: the server and the username, and never the password.
func (a *api) createRegistry(w http.ResponseWriter, r *http.Request) {
	var req registryRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.CreateRegistry(r.Context(), principalFrom(r.Context()),
		req.Name, req.Server, req.Username, req.Password)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteRegistry handles DELETE /api/registries/{id}, refusing while an
// application still reaches an image with it.
func (a *api) deleteRegistry(w http.ResponseWriter, r *http.Request) {
	reg, err := a.svc.ResolveRegistry(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	if err := a.svc.DeleteRegistry(r.Context(), principalFrom(r.Context()), reg.ID); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
