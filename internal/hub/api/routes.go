package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// routeRequest is the body POST /api/routes decodes into. Kind and HostID
// default to their zero value, "", which is a route's own way of matching
// every kind or every host -- there is nothing for a caller to opt out of.
type routeRequest struct {
	ChannelID   int64          `json:"channel_id" api:"required"`
	Kind        string         `json:"kind"`
	HostID      string         `json:"host_id"`
	MinSeverity model.Severity `json:"min_severity" api:"required"`
}

// createRoute handles POST /api/routes, replying with the created route and
// 201.
func (a *api) createRoute(w http.ResponseWriter, r *http.Request) {
	var req routeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	route := model.Route{ChannelID: req.ChannelID, Kind: req.Kind, HostID: req.HostID, MinSeverity: req.MinSeverity}
	created, err := a.svc.AddRoute(r.Context(), principalFrom(r.Context()), route)
	if errors.Is(err, hub.ErrForbidden) {
		a.writeServiceError(w, err)
		return
	}
	if err != nil {
		// AddRoute's failures -- an unknown channel_id, an unknown
		// min_severity -- are both about the body the caller sent, the same
		// posture createChannel and createCheck take for the same reason.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// listRoutes handles GET /api/routes: every route.
func (a *api) listRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := a.svc.ListRoutes(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, routes)
}

// deleteRoute handles DELETE /api/routes/{id}.
func (a *api) deleteRoute(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	if err := a.svc.DeleteRoute(r.Context(), principalFrom(r.Context()), id); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
