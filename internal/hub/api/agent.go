package api

import (
	"net/http"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// commandsResponse is what POST /api/agent/report and
// GET /api/agent/commands both answer with: whatever commands are queued for
// the host, drained in the same call.
type commandsResponse struct {
	Commands []model.Command `json:"commands"`
}

// agentReport handles POST /api/agent/report: an agent's full snapshot of
// itself. The commands it gets back are whatever queued for it since its last
// contact, drained in the same call.
func (a *api) agentReport(w http.ResponseWriter, r *http.Request) {
	var report model.Report
	if err := decodeJSON(w, r, &report); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	commands, err := a.svc.Ingest(r.Context(), hostFrom(r.Context()), report)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	if commands == nil {
		commands = []model.Command{}
	}
	writeJSON(w, http.StatusOK, commandsResponse{Commands: commands})
}

// agentCommands handles GET /api/agent/commands?wait=<s>: the long poll an
// agent holds open between reports. A wait that elapses with nothing queued is
// answered with an empty list, not an error.
func (a *api) agentCommands(w http.ResponseWriter, r *http.Request) {
	wait, err := parseWait(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	commands, err := a.svc.WaitCommands(r.Context(), hostFrom(r.Context()).ID, wait)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	if commands == nil {
		commands = []model.Command{}
	}
	writeJSON(w, http.StatusOK, commandsResponse{Commands: commands})
}

// agentResults handles POST /api/agent/results: the one result every command
// produces, success or failure. An id nobody is waiting for is not an error —
// see CompleteCommand — so this never answers with anything but 204.
func (a *api) agentResults(w http.ResponseWriter, r *http.Request) {
	var result model.CommandResult
	if err := decodeJSON(w, r, &result); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	if err := a.svc.CompleteCommand(r.Context(), hostFrom(r.Context()).ID, result); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
