package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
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
	if err != nil {
		// A channel the body names and the organization lacks is the body's mistake: 400, not 404.
		if errors.Is(err, model.ErrRefused) && errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.writeRequestError(w, err)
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
