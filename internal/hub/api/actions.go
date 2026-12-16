package api

import (
	"context"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// unitLogs handles
// GET /api/hosts/{host}/units/{unit}/logs?lines=100&since=&match=.
func (a *api) unitLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := a.logQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.svc.UnitLogs(r.Context(), host, r.PathValue("unit"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// logQuery reads the lines, since and match query parameters every logs
// endpoint takes, shared so the two never drift apart. since and match are
// forwarded raw, unlike a metrics or events since: a logs request has no
// default window, and Service does its own validation on what it is given.
func (a *api) logQuery(r *http.Request) (hub.LogQuery, error) {
	lines, err := parseIntParam(r, "lines", defaultLines)
	if err != nil {
		return hub.LogQuery{}, err
	}
	q := r.URL.Query()
	return hub.LogQuery{Lines: lines, Since: q.Get("since"), Match: q.Get("match")}, nil
}

// restartUnit handles POST /api/hosts/{host}/units/{unit}/restart. The actor
// named in the action event it produces is the token's own name.
func (a *api) restartUnit(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	result, err := a.svc.RestartUnit(r.Context(), principalFrom(r.Context()), host, r.PathValue("unit"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// containerLogs handles
// GET /api/hosts/{host}/containers/{container}/logs?lines=100&since=&match=.
func (a *api) containerLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := a.logQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.svc.ContainerLogs(r.Context(), principalFrom(r.Context()), host, r.PathValue("container"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// restartContainer handles POST /api/hosts/{host}/containers/{container}/restart.
func (a *api) restartContainer(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	result, err := a.svc.RestartContainer(r.Context(), principalFrom(r.Context()), host, r.PathValue("container"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// lifecycleCall is the shape of the Service methods the lifecycle routes call.
type lifecycleCall func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)

// lifecycle resolves the host, calls act on the path parameter named param and encodes the result.
func (a *api) lifecycle(w http.ResponseWriter, r *http.Request, param string, act lifecycleCall) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	result, err := act(r.Context(), principalFrom(r.Context()), host, r.PathValue(param))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// startUnit handles POST /api/hosts/{host}/units/{unit}/start.
func (a *api) startUnit(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "unit", a.svc.StartUnit)
}

// stopUnit handles POST /api/hosts/{host}/units/{unit}/stop.
func (a *api) stopUnit(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "unit", a.svc.StopUnit)
}

// enableUnit handles POST /api/hosts/{host}/units/{unit}/enable.
func (a *api) enableUnit(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "unit", a.svc.EnableUnit)
}

// disableUnit handles POST /api/hosts/{host}/units/{unit}/disable.
func (a *api) disableUnit(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "unit", a.svc.DisableUnit)
}

// startContainer handles POST /api/hosts/{host}/containers/{container}/start.
func (a *api) startContainer(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "container", a.svc.StartContainer)
}

// stopContainer handles POST /api/hosts/{host}/containers/{container}/stop.
func (a *api) stopContainer(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "container", a.svc.StopContainer)
}

// startStack handles POST /api/hosts/{host}/stacks/{stack}/start.
func (a *api) startStack(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "stack", a.svc.StartStack)
}

// stopStack handles POST /api/hosts/{host}/stacks/{stack}/stop.
func (a *api) stopStack(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "stack", a.svc.StopStack)
}

// restartStack handles POST /api/hosts/{host}/stacks/{stack}/restart.
func (a *api) restartStack(w http.ResponseWriter, r *http.Request) {
	a.lifecycle(w, r, "stack", a.svc.RestartStack)
}
