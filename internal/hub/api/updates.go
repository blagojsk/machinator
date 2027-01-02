package api

import "net/http"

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
