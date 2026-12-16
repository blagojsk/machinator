package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// The proxy tools. Thin over Service exactly as the deploy tools are: the
// three that change a host's or an application's configuration take the act
// scope and leave an action event, and none of them waits for Caddy to take
// the new route set -- configuring a proxy is minutes, so each answers with
// the row or state Service already has and the outcome arrives as a
// proxy_configured or proxy_failed event.

// domainIn is set_domain's argument: which application the domain belongs to,
// on top of applicationIn, and everything [hub.Service.SetDomain] needs from
// a caller.
//
// TLS is a pointer for the same reason domainRequest's is in
// internal/hub/api/domains.go: its default is true, and a caller that left it
// out means "the usual", not "off".
type domainIn struct {
	applicationIn
	Domain     string `json:"domain" jsonschema:"the hostname to serve, e.g. app.example.com"`
	Host       string `json:"host" jsonschema:"the host to serve it from, by id or the name it was added with"`
	Service    string `json:"service,omitempty" jsonschema:"the compose service the request is proxied to; defaults to the application's own name"`
	Port       int    `json:"port,omitempty" jsonschema:"the port that service listens on; omit for a redirect"`
	Primary    bool   `json:"primary,omitempty" jsonschema:"mark this the domain the application is reached by first, when it has more than one"`
	RedirectTo string `json:"redirect_to,omitempty" jsonschema:"another of the application's domains, by id or the domain itself, that this one answers 308 to; omit for a proxied domain"`
	TLS        *bool  `json:"tls,omitempty" jsonschema:"whether Caddy obtains and renews a certificate for this domain; defaults to true, and is ignored for a domain that is not public -- one with no dot, or ending in .local or .internal -- which is always served over plain HTTP"`
}

// removeDomainIn is remove_domain's argument: which application, and which of
// its domains.
type removeDomainIn struct {
	applicationIn
	Domain string `json:"domain" jsonschema:"the domain's id or the domain itself, as returned by list_domains"`
}

// enableProxyIn is enable_proxy's argument: the host, whether to turn its
// proxy on or off, and the certificate authority account address.
//
// Enabled is a pointer, not a bool, so a caller that only wants to turn the
// proxy on can omit it: the zero value of a bool would mean "off", which is
// the opposite of what leaving it out should mean for a tool named
// enable_proxy.
type enableProxyIn struct {
	Host    string `json:"host" jsonschema:"the host's id or the name it was added with"`
	Enabled *bool  `json:"enabled,omitempty" jsonschema:"turn the proxy on or off; defaults to true"`
	Email   string `json:"email,omitempty" jsonschema:"the address Caddy gives its certificate authority for this account; omit for a host serving only internal names"`
	// Wildcard is a pointer for the same reason Enabled is: a caller who
	// omits it leaves the host's wildcard domain as it is, while "" clears
	// it -- both would read as the same empty string through a bare field.
	Wildcard *string `json:"wildcard,omitempty" jsonschema:"the domain whose DNS wildcard, *.<this>, this host answers instant addresses under, e.g. apps.host1.example.com; omit to leave it as it is, an empty string to clear it"`
}

const descListDomains = "List an application's domains: the hostname, which host and compose service each is " +
	"served from, whether it is the primary one, whether it redirects rather than proxies, and whether it is an " +
	"instant address the hub gave the application itself on a wildcard host rather than one that was chosen. Use " +
	"this to find a domain's id before calling remove_domain, or to see what set_domain would replace."

// listDomains resolves app and returns its domains.
func (t *toolset) listDomains(ctx context.Context, _ *mcp.CallToolRequest, in applicationIn) (*mcp.CallToolResult, []model.Domain, error) {
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	domains, err := t.svc.Domains(ctx, t.caller(ctx), app.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("domains for %q", app.Name))
	}
	return nil, domains, nil
}

const descSetDomain = "Give an application a domain on one of its hosts, or replace what it already serves under " +
	"that name: proxied to service (defaulting to the application's own name) and port, or a 308 redirect when " +
	"redirect_to is set. Requires the act scope and records an action event naming the caller. Configuring the " +
	"proxy is asynchronous -- this returns the domain's row immediately, and how the host's Caddy took the new " +
	"route set arrives as a proxy_configured or proxy_failed event; Caddy is what obtains and renews the " +
	"certificate. A domain with no dot, or ending in .local or .internal, is served over plain HTTP regardless " +
	"of tls, because no public certificate authority will ever issue one for it."

// setDomain checks the act scope, resolves app and host, and gives the
// application a domain, defaulting tls to true when the caller left it out.
func (t *toolset) setDomain(ctx context.Context, _ *mcp.CallToolRequest, in domainIn) (*mcp.CallToolResult, model.Domain, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Domain{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.Domain{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.Domain{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	tls := true
	if in.TLS != nil {
		tls = *in.TLS
	}
	domain, err := t.svc.SetDomain(ctx, t.caller(ctx), app, model.Domain{
		HostID:     host.ID,
		Domain:     in.Domain,
		Service:    in.Service,
		Port:       in.Port,
		Primary:    in.Primary,
		RedirectTo: in.RedirectTo,
		TLS:        tls,
	})
	if err != nil {
		return nil, model.Domain{}, t.toolErr(err, fmt.Sprintf("domain %q for %q", in.Domain, app.Name))
	}
	return nil, domain, nil
}

const descRemoveDomain = "Take a domain off the host that served it, named by its id or by the domain itself. " +
	"Requires the act scope and records an action event naming the caller. Returns the domain as it read just " +
	"before removal. Configuring the proxy is asynchronous -- the host's Caddy drops the route in the background, " +
	"and how that went arrives as a proxy_configured or proxy_failed event. A domain that redirected to this one " +
	"keeps its own row, now pointing nowhere."

// removeDomain checks the act scope, resolves app and domain, and removes it.
func (t *toolset) removeDomain(ctx context.Context, _ *mcp.CallToolRequest, in removeDomainIn) (*mcp.CallToolResult, model.Domain, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Domain{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.Domain{}, err
	}
	domain, err := t.svc.ResolveDomain(ctx, t.caller(ctx), app.ID, in.Domain)
	if err != nil {
		return nil, model.Domain{}, t.toolErr(err, fmt.Sprintf("domain %q for %q", in.Domain, app.Name))
	}
	if err := t.svc.RemoveDomain(ctx, t.caller(ctx), app, domain); err != nil {
		return nil, model.Domain{}, t.toolErr(err, fmt.Sprintf("domain %q for %q", in.Domain, app.Name))
	}
	return nil, domain, nil
}

const descEnableProxy = "Turn a host's proxy on or off and send it the route set it should be serving. Requires " +
	"the act scope and records an action event naming the caller. email is the address Caddy gives its " +
	"certificate authority for the account; a host serving only internal names needs none. wildcard optionally " +
	"sets or clears the domain whose DNS wildcard this host answers instant addresses under -- every application " +
	"deployed here then gets \"<application>-<environment>.<wildcard>\" as a domain at its next deploy, before " +
	"anyone sets one of its own; clearing it removes the instant addresses it had given out. Configuring the " +
	"proxy is asynchronous -- this returns the state immediately, and how the host took it arrives as a " +
	"proxy_configured or proxy_failed event; Caddy is what obtains and renews the certificates. Turning it off " +
	"takes the proxy's container down but keeps its certificates, so turning it back on resumes rather than " +
	"starts over."

// enableProxy checks the act scope, resolves host, optionally sets or clears
// its wildcard domain, and turns its proxy on or off, defaulting enabled to
// true when the caller left it out.
func (t *toolset) enableProxy(ctx context.Context, _ *mcp.CallToolRequest, in enableProxyIn) (*mcp.CallToolResult, model.ProxyState, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.ProxyState{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.ProxyState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if in.Wildcard != nil {
		if _, err := t.svc.SetHostWildcard(ctx, t.caller(ctx), host, *in.Wildcard); err != nil {
			return nil, model.ProxyState{}, t.toolErr(err, fmt.Sprintf("wildcard domain for host %q", in.Host))
		}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	var state model.ProxyState
	if enabled {
		state, err = t.svc.EnableProxy(ctx, t.caller(ctx), host, in.Email)
	} else {
		state, err = t.svc.DisableProxy(ctx, t.caller(ctx), host)
	}
	if err != nil {
		return nil, model.ProxyState{}, t.toolErr(err, fmt.Sprintf("proxy on host %q", in.Host))
	}
	return nil, state, nil
}

const descGetProxy = "Return a host's proxy state: whether the hub drives a proxy there, the address it gives its " +
	"certificate authority, and the routes it is serving."

// getProxy resolves host and returns its proxy state.
func (t *toolset) getProxy(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, model.ProxyState, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.ProxyState{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	state, err := t.svc.ProxyState(ctx, t.caller(ctx), host)
	if err != nil {
		return nil, model.ProxyState{}, t.toolErr(err, fmt.Sprintf("proxy on host %q", in.Host))
	}
	return nil, state, nil
}
