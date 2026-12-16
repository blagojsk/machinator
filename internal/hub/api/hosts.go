package api

import (
	"net/http"
	"time"
)

// status handles GET /api/status: the fleet summary.
func (a *api) status(w http.ResponseWriter, r *http.Request) {
	st, err := a.svc.Status(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// organization handles GET /api/organization: the caller's own organization as
// the get_organization tool answers it.
func (a *api) organization(w http.ResponseWriter, r *http.Request) {
	org, err := a.svc.Organization(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

// listHosts handles GET /api/hosts: every host, each with its latest sample.
func (a *api) listHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := a.svc.ListHosts(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, hosts)
}

// getHost handles GET /api/hosts/{host}, id or name.
func (a *api) getHost(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, host)
}

// hostMetrics handles GET /api/hosts/{host}/metrics?since=1h&step=60.
func (a *api) hostMetrics(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	since, err := parseSince(r, time.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	step, err := parseStep(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	samples, tier, err := a.svc.Metrics(r.Context(), principalFrom(r.Context()), host.ID, since, step)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeMetrics(w, tier, samples)
}

// hostUnits handles GET /api/hosts/{host}/units?state=failed. An empty state
// returns every unit.
func (a *api) hostUnits(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	units, err := a.svc.Units(r.Context(), principalFrom(r.Context()), host.ID, r.URL.Query().Get("state"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, units)
}

// hostContainers handles GET /api/hosts/{host}/containers?state=exited. An
// empty state returns every container, each with its latest resource
// sample.
func (a *api) hostContainers(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	containers, err := a.svc.Containers(r.Context(), principalFrom(r.Context()), host.ID, r.URL.Query().Get("state"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, containers)
}

// containerMetrics handles GET /api/hosts/{host}/containers/{container}/metrics?since&step.
// {container} accepts a name or an id.
func (a *api) containerMetrics(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	since, err := parseSince(r, time.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	step, err := parseStep(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	samples, tier, err := a.svc.ContainerMetrics(r.Context(), principalFrom(r.Context()), host.ID, r.PathValue("container"), since, step)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeMetrics(w, tier, samples)
}

// hostMounts handles GET /api/hosts/{host}/mounts: the latest usage per
// mount, whatever is current regardless of age.
func (a *api) hostMounts(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	mounts, err := a.svc.MountUsage(r.Context(), principalFrom(r.Context()), host.ID, time.Time{})
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, mounts)
}

// mountMetrics handles GET /api/hosts/{host}/mounts/metrics?path=&since=&step=.
// path is a query parameter rather than a URL path segment because the
// mount most worth asking about is the root filesystem, whose path is
// exactly "/": net/http's ServeMux reserves a bare "/" for a wildcard
// segment's own trailing-slash bookkeeping, so a decoded segment value of
// "/" can never come back out of {path} — a query value has no such
// reservation, and a caller passes the mount's path verbatim, "/" included.
func (a *api) mountMetrics(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	since, err := parseSince(r, time.Now(), defaultMetricsSpan)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	step, err := parseStep(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	samples, tier, err := a.svc.MountMetrics(r.Context(), principalFrom(r.Context()), host.ID, path, since, step)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeMetrics(w, tier, samples)
}

// hostProcesses handles GET /api/hosts/{host}/processes: the top processes
// by CPU and by memory from the host's last report.
func (a *api) hostProcesses(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	procs, err := a.svc.Processes(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, procs)
}

// hostListeners handles GET /api/hosts/{host}/listeners: the listening TCP
// sockets and bound UDP sockets from the host's last report.
func (a *api) hostListeners(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	listeners, err := a.svc.Listeners(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, listeners)
}

// hostDiscovered handles GET /api/hosts/{host}/discovered: the applications
// an existing deployment tool has already grouped this host's containers
// into, from whatever labels it left on them.
func (a *api) hostDiscovered(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	discovered, err := a.svc.DiscoveredApplications(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, discovered)
}

// hostStacks handles GET /api/hosts/{host}/stacks: the compose projects on the host, every owner included.
func (a *api) hostStacks(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	stacks, err := a.svc.Stacks(r.Context(), principalFrom(r.Context()), host.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, stacks)
}

// hostStack handles GET /api/hosts/{host}/stacks/{stack}, 404 for a project that is not on the host.
func (a *api) hostStack(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	stack, err := a.svc.Stack(r.Context(), principalFrom(r.Context()), host.ID, r.PathValue("stack"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stack)
}
