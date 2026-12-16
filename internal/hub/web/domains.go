package web

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's domains: a list and a form on each application's card, and
// a read-only block on the host page showing what the hub actually sends a
// host's proxy. Both go through exactly the Service calls the API's own
// handlers use, so a domain another organization holds is 404 here as it is
// everywhere else, and the action event a write leaves is the one Service
// already writes rather than a second one. Turning a host's own proxy on or
// off is not here: that is `mach host proxy enable`, the API and MCP, and
// this page only ever reads what it is currently doing.

// domainRow is one domain on an application's card, with its host already
// resolved to a name and its target -- what it proxies to, or what it
// redirects to -- already rendered as the one line the template shows. The
// template only places what this struct decided.
type domainRow struct {
	ID     string
	Domain string
	Host   string
	Target string
	// Scheme is what the host actually serves the domain over, not what the
	// row asked for: a name no certificate authority could answer a
	// challenge for is served plain however its tls flag reads.
	Scheme string
}

// hostOption is one host in a domain form's <select>: the value an operator
// posts is the id SetDomain expects, and the label is the name they
// recognise the host by.
type hostOption struct {
	ID   string
	Name string
}

// groupDomains buckets the organization's domains by the application they
// serve, keeping the name order the store returned them in.
func groupDomains(domains []model.Domain) map[string][]model.Domain {
	out := make(map[string][]model.Domain)
	for _, d := range domains {
		out[d.ApplicationID] = append(out[d.ApplicationID], d)
	}
	return out
}

// domainRows turns one application's domains into the rows its card shows,
// in the name order Service.Domains already returned them. A redirect's
// target is resolved to the domain it points at rather than left as an id --
// SetDomain only ever lets RedirectTo name another of the same application's
// domains, so this list is always enough to resolve it.
func domainRows(domains []model.Domain, hostNames map[string]string) []domainRow {
	names := make(map[string]string, len(domains))
	for _, d := range domains {
		names[d.ID] = d.Domain
	}
	rows := make([]domainRow, 0, len(domains))
	for _, d := range domains {
		host := hostNames[d.HostID]
		if host == "" {
			host = d.HostID
		}
		rows = append(rows, domainRow{
			ID:     d.ID,
			Domain: d.Domain,
			Host:   host,
			Target: domainTarget(d.Service, d.Port, d.RedirectTo, names),
			Scheme: scheme(d.Domain, d.TLS),
		})
	}
	return rows
}

// domainTarget renders what a domain does: proxy to a service and port, or
// redirect to another domain, resolved to its name from names.
func domainTarget(service string, port int, redirectTo string, names map[string]string) string {
	if redirectTo != "" {
		target := names[redirectTo]
		if target == "" {
			target = redirectTo
		}
		return "redirect to " + target
	}
	return fmt.Sprintf("%s:%d", service, port)
}

// scheme is what a request for this domain is answered over, which is
// [model.ServeTLS] rendered: the flag alone would say https for a name Caddy
// serves plain, and a page that said so would be describing a row rather
// than a site.
func scheme(domain string, tls bool) string {
	if model.ServeTLS(domain, tls) {
		return "https"
	}
	return "http"
}

// hostOptions turns an application's own host ids into the options its
// domain form offers, name order, skipping an id the page's host list does
// not know -- the same rule hostNamesOf already follows for the "Hosts:"
// line above it.
func hostOptions(ids []string, hostNames map[string]string) []hostOption {
	out := make([]hostOption, 0, len(ids))
	for _, id := range ids {
		if name, ok := hostNames[id]; ok {
			out = append(out, hostOption{ID: id, Name: name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// proxyRouteRow is one row of a host's route table: the same line
// domainTarget renders for an application's own list, over the route set
// HostRoutes computed rather than the domains a page read directly.
type proxyRouteRow struct {
	Domain string
	Target string
	Scheme string
}

// proxyRow is a host's proxy exactly as its page shows it: whether the hub
// drives one, the ACME email when it has one, and its routes already
// rendered -- the template only places what this struct decided.
type proxyRow struct {
	Enabled bool
	Email   string
	Routes  []proxyRouteRow
}

// tunnelRow is a host's tunnel exactly as its page shows it: whether one is
// attached, the one sentence that says how the host is reached, and the names
// the tunnel carries -- all already rendered, so the template only places what
// this struct decided. Turning one on or off is not here: that is
// `mach host tunnel attach`, the API and MCP, and this page only ever reads.
type tunnelRow struct {
	Attached bool
	// Reached names the provider and what it is reached through: the
	// credential for a Cloudflare tunnel, the relay host and the socket its
	// forward lands on for a relay.
	Reached string
	// Hostnames is the names the tunnel carries, joined for one cell.
	Hostnames string
}

// newTunnelRow turns Service.TunnelState's result into the host page's block.
func newTunnelRow(state model.TunnelState) tunnelRow {
	if !state.Attached {
		return tunnelRow{}
	}
	reached := fmt.Sprintf("%s tunnel %s", state.Provider, state.CredentialName)
	if state.Provider == model.RelayTunnel {
		reached = fmt.Sprintf("relayed by %s on %s",
			orUnknown(state.RelayHostName, state.RelayHostID), state.RelaySocket)
	}
	return tunnelRow{
		Attached:  true,
		Reached:   reached,
		Hostnames: strings.Join(state.Hostnames, ", "),
	}
}

// orUnknown is a name a page shows, falling back to the id it was resolved
// from -- a relay host removed under a live page is the one case, and the id
// says more than an empty cell.
func orUnknown(name, id string) string {
	if name != "" {
		return name
	}
	return id
}

// newProxyRow turns Service.ProxyState's result into the host page's block.
func newProxyRow(state model.ProxyState) proxyRow {
	rows := make([]proxyRouteRow, 0, len(state.Routes))
	for _, r := range state.Routes {
		rows = append(rows, proxyRouteRow{
			Domain: r.Domain,
			Target: domainTarget(r.Service, r.Port, r.RedirectTo, nil),
			Scheme: scheme(r.Domain, r.TLS),
		})
	}
	return proxyRow{Enabled: state.Enabled, Email: state.Email, Routes: rows}
}

// handleSetDomain serves "POST /applications/{id}/domains": the form on an
// application's card that gives it a domain on one of its own hosts.
// requireOperator has already turned back a viewer before this runs.
func (s *server) handleSetDomain(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	app, err := s.svc.Application(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "application")
			return
		}
		s.serverError(w, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	port := 0
	if raw := r.PostFormValue("port"); raw != "" {
		port, err = strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "port must be a number", http.StatusBadRequest)
			return
		}
	}
	_, err = s.svc.SetDomain(ctx, principal, app, model.Domain{
		Domain:  r.PostFormValue("domain"),
		HostID:  r.PostFormValue("host"),
		Service: r.PostFormValue("service"),
		Port:    port,
		TLS:     r.PostForm.Has("tls"),
	})
	switch {
	case err == nil:
	case errors.Is(err, hub.ErrHostNotInApplication), errors.Is(err, model.ErrInvalidName), errors.Is(err, hub.ErrInvalidPort):
		// Not a failure of the hub: what was posted is not something this
		// form can act on, and Service's own sentence is the whole of what
		// the operator needs, the way queueFromForm reads ErrNoHosts.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	default:
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// handleRemoveDomain serves "POST /applications/{id}/domains/{domain}/delete":
// the remove button on one row of an application's domain list.
// requireOperator has already turned back a viewer before this runs.
func (s *server) handleRemoveDomain(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	app, err := s.svc.Application(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "application")
			return
		}
		s.serverError(w, err)
		return
	}
	d, err := s.svc.ResolveDomain(ctx, principal, app.ID, r.PathValue("domain"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "domain")
			return
		}
		s.serverError(w, err)
		return
	}
	if err := s.svc.RemoveDomain(ctx, principal, app, d); err != nil {
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}
