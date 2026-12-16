package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/model"
)

// cloudCredentialRequest is the body POST /api/cloud/credentials decodes
// into. Token never appears in a response: [model.CloudCredential] has no
// field for it.
type cloudCredentialRequest struct {
	Provider string `json:"provider" api:"required"`
	Name     string `json:"name" api:"required"`
	Token    string `json:"token" api:"required"`
}

// cloudOptionsResponse is GET /api/cloud/credentials/{id}/options' body.
type cloudOptionsResponse struct {
	Regions []cloud.Option `json:"regions"`
	Sizes   []cloud.Option `json:"sizes"`
	Images  []cloud.Option `json:"images"`
}

// cloudServerRequest is the body POST /api/cloud/servers decodes into.
type cloudServerRequest struct {
	Credential string `json:"credential" api:"required"` // a credential's id or name
	Name       string `json:"name" api:"required"`
	Region     string `json:"region" api:"required"`
	Size       string `json:"size" api:"required"`
	Image      string `json:"image" api:"required"`
	// Project and Environment place the server, each an id or a name; an environment needs its project.
	Project     string `json:"project"`
	Environment string `json:"environment"`
}

// listCloudCredentials handles GET /api/cloud/credentials.
func (a *api) listCloudCredentials(w http.ResponseWriter, r *http.Request) {
	creds, err := a.svc.ListCloudCredentials(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, creds)
}

// createCloudCredential handles POST /api/cloud/credentials, replying with
// the created credential and 201 -- never with its token.
func (a *api) createCloudCredential(w http.ResponseWriter, r *http.Request) {
	var req cloudCredentialRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddCloudCredential(r.Context(), principalFrom(r.Context()),
		model.CloudProvider(req.Provider), req.Name, req.Token)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteCloudCredential handles DELETE /api/cloud/credentials/{id}.
func (a *api) deleteCloudCredential(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteCloudCredential(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// cloudCredentialOptions handles GET /api/cloud/credentials/{id}/options:
// the regions, sizes and images that credential's own provider will accept.
func (a *api) cloudCredentialOptions(w http.ResponseWriter, r *http.Request) {
	regions, sizes, images, err := a.svc.CloudOptions(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cloudOptionsResponse{
		Regions: orEmptyOptions(regions), Sizes: orEmptyOptions(sizes), Images: orEmptyOptions(images),
	})
}

// listCloudServers handles GET /api/cloud/servers.
func (a *api) listCloudServers(w http.ResponseWriter, r *http.Request) {
	servers, err := a.svc.ListCloudServers(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, servers)
}

// createCloudServer handles POST /api/cloud/servers, replying with the
// created (still "creating") server and 201.
func (a *api) createCloudServer(w http.ResponseWriter, r *http.Request) {
	var req cloudServerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.ProvisionServer(r.Context(), principalFrom(r.Context()), hub.ProvisionRequest{
		Credential: req.Credential, Name: req.Name, Region: req.Region, Size: req.Size, Image: req.Image,
		Project: req.Project, Environment: req.Environment,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// getCloudServer handles GET /api/cloud/servers/{id}.
func (a *api) getCloudServer(w http.ResponseWriter, r *http.Request) {
	server, err := a.svc.ResolveCloudServer(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, server)
}

// deleteCloudServer handles DELETE /api/cloud/servers/{id}.
func (a *api) deleteCloudServer(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteServer(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rebootCloudServer handles POST /api/cloud/servers/{id}/reboot.
func (a *api) rebootCloudServer(w http.ResponseWriter, r *http.Request) {
	server, err := a.svc.RebootServer(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, server)
}

// orEmptyOptions is writeList's guarantee -- [] rather than null -- applied
// to the three lists cloudOptionsResponse carries instead of a bare array
// response.
func orEmptyOptions(opts []cloud.Option) []cloud.Option {
	if opts == nil {
		return []cloud.Option{}
	}
	return opts
}
