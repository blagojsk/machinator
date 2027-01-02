package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// snoozeRequest is the body POST /api/snoozes decodes into. Exactly one of
// Until and For is required, which Service says in its own refusal rather
// than the schema, since "one of" is not a thing a required tag can express.
type snoozeRequest struct {
	Level       string `json:"level" api:"required"`
	Host        string `json:"host,omitempty"` // an id or a name; for host, and for subject except a check
	Subject     string `json:"subject,omitempty"`
	Mode        string `json:"mode,omitempty"` // snooze (the default) or unsnooze
	Until       string `json:"until,omitempty"`
	For         string `json:"for,omitempty"` // a Go duration
	Reason      string `json:"reason,omitempty"`
	MinSeverity string `json:"min_severity,omitempty"`
}

// listSnoozes handles GET /api/snoozes: active ones first, each with the
// alerts it holds.
func (a *api) listSnoozes(w http.ResponseWriter, r *http.Request) {
	snoozes, err := a.svc.ListSnoozes(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, snoozes)
}

// createSnooze handles POST /api/snoozes, replying with the created snooze
// and 201. A refusal of the snooze itself is a 400, a host that does not
// resolve a 404.
func (a *api) createSnooze(w http.ResponseWriter, r *http.Request) {
	var req snoozeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddSnooze(r.Context(), principalFrom(r.Context()), hub.SnoozeRequest(req))
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteSnooze handles DELETE /api/snoozes/{id}: the alerts it held are
// decided again.
func (a *api) deleteSnooze(w http.ResponseWriter, r *http.Request) {
	if _, err := a.svc.RemoveSnooze(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
