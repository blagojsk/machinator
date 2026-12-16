package api

import (
	"net/http"

	"github.com/blagojsk/machinator/internal/model"
)

// The proxy's endpoints: domains under the application they serve, and the
// proxy itself under the host that runs it. Thin over Service exactly as
// every other handler here is.

// domainRequest is the body POST …/domains decodes into. Host is a host id
// or name, and RedirectTo is another of the application's domain ids or the
// domain itself -- both resolved by Service, so a client may send whichever
// it is holding.
//
// TLS is a pointer because its default is true and a caller that left it out
// means "the usual", not "off". Every other field's zero value is what
// leaving it out means.
type domainRequest struct {
	Domain string `json:"domain" api:"required"`
	Host   string `json:"host" api:"required"`
	// Service defaults to the application's own name when RedirectTo is
	// empty, and Port and Service are both ignored when it is not -- neither
	// is required on its own.
	Service    string `json:"service"`
	Port       int    `json:"port"`
	Primary    bool   `json:"primary"`
	RedirectTo string `json:"redirect_to"`
	TLS        *bool  `json:"tls"`
}

// proxyRequest is the body POST /api/hosts/{host}/proxy decodes into.
type proxyRequest struct {
	Enabled bool   `json:"enabled"`
	Email   string `json:"email"`
}

// wildcardBody is both the body POST …/wildcard decodes and what it and GET
// answer with: the domain whose DNS wildcard the host answers instant
// addresses under, empty for a host with none.
type wildcardBody struct {
	Domain string `json:"domain"`
}

// listDomains handles GET
// /api/projects/{project}/environments/{env}/applications/{app}/domains.
func (a *api) listDomains(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	domains, err := a.svc.Domains(r.Context(), principalFrom(r.Context()), app.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, domains)
}

// createDomain handles POST …/domains: it gives the application a domain on
// one of its hosts and sends that host its route set. Setting the same
// domain again replaces it and keeps its id, so this answers 201 either way
// -- there is one row afterwards whichever it was.
func (a *api) createDomain(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	var req domainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	principal := principalFrom(r.Context())
	host, err := a.svc.ResolveHost(r.Context(), principal, req.Host)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	tls := true
	if req.TLS != nil {
		tls = *req.TLS
	}
	created, err := a.svc.SetDomain(r.Context(), principal, app, model.Domain{
		HostID:     host.ID,
		Domain:     req.Domain,
		Service:    req.Service,
		Port:       req.Port,
		Primary:    req.Primary,
		RedirectTo: req.RedirectTo,
		TLS:        tls,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteDomain handles DELETE …/domains/{id}. {id} is a domain id or the
// domain itself, resolved inside the application the path names.
func (a *api) deleteDomain(w http.ResponseWriter, r *http.Request) {
	app, ok := a.resolveApplication(w, r)
	if !ok {
		return
	}
	principal := principalFrom(r.Context())
	domain, err := a.svc.ResolveDomain(r.Context(), principal, app.ID, r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	if err := a.svc.RemoveDomain(r.Context(), principal, app, domain); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getProxy handles GET /api/hosts/{host}/proxy: whether the hub drives a
// proxy there, the address it gives a certificate authority, and the routes
// it is serving.
func (a *api) getProxy(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	state, err := a.svc.ProxyState(r.Context(), principalFrom(r.Context()), host)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// setProxy handles POST /api/hosts/{host}/proxy. It answers with the state
// as it now reads, not with an outcome: the host is being sent its route set
// as this returns, and how that went arrives as a proxy_configured or
// proxy_failed event.
func (a *api) setProxy(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req proxyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	principal := principalFrom(r.Context())
	var state model.ProxyState
	var err error
	if req.Enabled {
		state, err = a.svc.EnableProxy(r.Context(), principal, host, req.Email)
	} else {
		state, err = a.svc.DisableProxy(r.Context(), principal, host)
	}
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// getWildcard handles GET /api/hosts/{host}/wildcard: the domain whose DNS
// wildcard this host answers instant addresses under.
func (a *api) getWildcard(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, wildcardBody{Domain: host.WildcardDomain})
}

// setWildcard handles POST /api/hosts/{host}/wildcard: sets the wildcard
// domain the host answers instant addresses under, or clears it -- and the
// instant addresses it had given out under whatever wildcard was there
// before -- when domain is empty.
func (a *api) setWildcard(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	var req wildcardBody
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	updated, err := a.svc.SetHostWildcard(r.Context(), principalFrom(r.Context()), host, req.Domain)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wildcardBody{Domain: updated.WildcardDomain})
}
