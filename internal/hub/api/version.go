package api

import "net/http"

// versionResponse is what GET /version answers with.
type versionResponse struct {
	Version string `json:"version"`
}

// getVersion handles GET /version: the one endpoint with no bearer at all.
// A deploy polls it to learn when the new build has taken over — before any
// token or host secret is guaranteed to exist on the box being rolled out.
func (a *api) getVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, versionResponse{Version: a.version})
}
