package api

import (
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/model"
)

// cleanupRequest is the body POST /api/hosts/{host}/cleanup decodes into.
// Enabled is a pointer for the reason checkRequest's is: its default --
// true -- has to be told apart from a caller who explicitly asked for
// false.
type cleanupRequest struct {
	Kinds        []string `json:"kinds" api:"required"`
	EveryHours   int      `json:"every_hours" api:"required"`
	WhenDiskOver int      `json:"when_disk_over"`
	Enabled      *bool    `json:"enabled"`
}

// listCleanupSchedules handles GET /api/hosts/{host}/cleanup.
func (a *api) listCleanupSchedules(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	schedules, err := a.svc.ListCleanupSchedules(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, schedules)
}

// createCleanupSchedule handles POST /api/hosts/{host}/cleanup, replying
// with the created schedule and 201.
func (a *api) createCleanupSchedule(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req cleanupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	sched := model.CleanupSchedule{
		Kinds:        pruneKindsOf(req.Kinds),
		EveryHours:   req.EveryHours,
		WhenDiskOver: req.WhenDiskOver,
		Enabled:      true,
	}
	if req.Enabled != nil {
		sched.Enabled = *req.Enabled
	}
	created, err := a.svc.AddCleanupSchedule(r.Context(), principalFrom(r.Context()), host, sched)
	if err != nil {
		// AddCleanupSchedule's failures are all about the body the caller
		// sent -- no kinds, an unknown one, an hours floor missed -- and none
		// of them is one of Service's sentinels; see createCheck for the same
		// reasoning.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// pruneKindsOf turns the raw strings a request body carries into
// model.PruneKind, unvalidated: AddCleanupSchedule validates them where
// every other cleanup schedule validation already lives.
func pruneKindsOf(kinds []string) []model.PruneKind {
	out := make([]model.PruneKind, len(kinds))
	for i, k := range kinds {
		out[i] = model.PruneKind(k)
	}
	return out
}

// deleteCleanupSchedule handles DELETE /api/hosts/{host}/cleanup/{id}.
func (a *api) deleteCleanupSchedule(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "id: "+err.Error())
		return
	}
	if err := a.svc.DeleteCleanupSchedule(r.Context(), principalFrom(r.Context()), host, id); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// cleanupRunRequest is the body POST /api/hosts/{host}/cleanup/run decodes
// into.
type cleanupRunRequest struct {
	Kinds []string `json:"kinds" api:"required"`
}

// runCleanup handles POST /api/hosts/{host}/cleanup/run: a docker_prune
// run now, over kinds, whose result is the response.
func (a *api) runCleanup(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req cleanupRunRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	kinds := pruneKindsOf(req.Kinds)
	// Validated here, before Service ever queues anything: an unknown kind or
	// an empty list is a mistake in the request body, not something a command
	// timeout or an unreachable host should be confused for.
	if _, err := model.PruneTarget(kinds); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.svc.RunCleanup(r.Context(), principalFrom(r.Context()), host, kinds)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
