package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// listReleases handles GET /api/releases: every version the hub knows
// about, with the one it is running marked.
func (a *api) listReleases(w http.ResponseWriter, r *http.Request) {
	releases, err := a.svc.Releases(r.Context())
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, releases)
}

// updateRequest is the body POST /api/hosts/{host}/update decodes into.
type updateRequest struct {
	Version string `json:"version" api:"required"`
}

// updateAgent handles POST /api/hosts/{host}/update {"version": "..."}. The
// actor named in the action event it produces is the token's own name, the
// same as a restart's.
func (a *api) updateAgent(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req updateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.writeServiceError(w, hub.ErrMonitorOnly)
		return
	}
	result, err := a.svc.UpdateAgent(r.Context(), principalFrom(r.Context()), host, req.Version)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// agentRelease handles GET /api/agent/release/{version}/{arch}: the one
// endpoint that streams a binary rather than JSON, so agents only ever talk
// to the hub for their own update instead of to GitHub directly.
func (a *api) agentRelease(w http.ResponseWriter, r *http.Request) {
	data, sha, err := a.svc.AgentBinary(r.Context(), r.PathValue("version"), r.PathValue("arch"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set(model.ReleaseSHA256Header, sha)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
