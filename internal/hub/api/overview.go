package api

import "net/http"

// overview handles GET /api/overview: the fleet-wide summary fleet_overview
// answers over MCP too.
func (a *api) overview(w http.ResponseWriter, r *http.Request) {
	view, err := a.svc.FleetOverview(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
