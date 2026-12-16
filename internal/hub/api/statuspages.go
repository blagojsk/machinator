package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// statusPageRequest is the body POST and PUT /api/status-pages decode into.
// Enabled is a pointer for the same reason checkRequest's is: its default --
// true -- has to be told apart from a caller explicitly asking for false.
type statusPageRequest struct {
	Slug        string  `json:"slug" api:"required"`
	Title       string  `json:"title" api:"required"`
	Description string  `json:"description"`
	Enabled     *bool   `json:"enabled"`
	Checks      []int64 `json:"checks"`
}

// asStatusPage turns a decoded request into the model AddStatusPage and
// UpdateStatusPage take. Checks defaults to an empty slice rather than nil,
// which is what a caller who left it out means: a page with nothing on it
// yet, not a page whose list this request forgot to mention -- there is no
// partial update to fall back to here, see [store.Store.UpdateStatusPage].
func (r statusPageRequest) asStatusPage() model.StatusPage {
	p := model.StatusPage{
		Slug: r.Slug, Title: r.Title, Description: r.Description,
		Enabled: true, Checks: r.Checks,
	}
	if r.Enabled != nil {
		p.Enabled = *r.Enabled
	}
	if p.Checks == nil {
		p.Checks = []int64{}
	}
	return p
}

// listStatusPages handles GET /api/status-pages: every page in the
// principal's organization, enabled and disabled alike.
func (a *api) listStatusPages(w http.ResponseWriter, r *http.Request) {
	pages, err := a.svc.ListStatusPages(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, pages)
}

// createStatusPage handles POST /api/status-pages, replying with the created
// page and 201.
func (a *api) createStatusPage(w http.ResponseWriter, r *http.Request) {
	var req statusPageRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddStatusPage(r.Context(), principalFrom(r.Context()), req.asStatusPage())
	if err != nil {
		// AddStatusPage's failures are all about the body the caller sent --
		// a bad slug, a title left blank, a check id that does not exist --
		// and none of them is one of Service's sentinels, so every one is a
		// 400 rather than the 500 the generic mapper would give a plain error.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// updateStatusPage handles PUT /api/status-pages/{id}, replacing the page's
// fields and check list wholesale. {id} is resolved inside the principal's
// organization, so a page held by another organization answers 404, the
// same as a lookup that finds nothing at all.
func (a *api) updateStatusPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	var req statusPageRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	updated, err := a.svc.UpdateStatusPage(r.Context(), principalFrom(r.Context()), id, req.asStatusPage())
	if err != nil {
		a.writeStatusPageWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// deleteStatusPage handles DELETE /api/status-pages/{id}.
func (a *api) deleteStatusPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	if err := a.svc.DeleteStatusPage(r.Context(), principalFrom(r.Context()), id); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeStatusPageWriteError answers an UpdateStatusPage failure. store.ErrNotFound
// means the id is not there, which is a 404 like any other lookup; every
// other failure is a mistake in the body -- the same 400 createStatusPage
// gives -- since UpdateStatusPage's own errors are never one of Service's
// sentinels either.
func (a *api) writeStatusPageWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, hub.ErrForbidden) {
		a.writeServiceError(w, err)
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}
