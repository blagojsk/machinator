package model

import (
	"regexp"
	"strings"
	"time"
)

// A domain is one hostname the proxy on a host answers for. The hub keeps
// the domains; the agent keeps no state of its own, because a
// configure_proxy command carries the host's whole route set every time --
// the same reason a report is a snapshot and never a delta.

// Domain is one hostname served on one host for one application.
type Domain struct {
	ID            string `json:"id"` // eight hex characters
	OrgID         string `json:"org_id"`
	ApplicationID string `json:"application_id"`
	// HostID is one of the hosts the application runs on: a domain names
	// where it is answered as well as what answers it.
	HostID string `json:"host_id"`
	Domain string `json:"domain"`
	// Service is the compose service the request is proxied to. Docker
	// Compose gives every service a network alias of its own name on the
	// project's network, so this is what resolves once the proxy is
	// connected to it.
	Service string `json:"service"`
	Port    int    `json:"port"`
	// Primary marks the domain an application is reached by when it has
	// several. Nothing in the hub routes by it; it is what a page shows
	// first, and what an application's first custom domain takes over from
	// the instant address it had before.
	Primary bool `json:"primary"`
	// RedirectTo is the id of the domain this one answers 308 to, and "" for
	// a domain that is proxied. A redirect domain still needs a certificate,
	// which is why it is a domain and not a field on another one.
	RedirectTo string `json:"redirect_to"`
	TLS        bool   `json:"tls"`
	// Instant marks a domain the hub gave an application itself, at
	// "<application>-<environment>.<the host's wildcard domain>", rather
	// than one an operator chose. Only the deploy that creates it ever sets
	// this; nothing that accepts a domain from a caller does.
	Instant   bool      `json:"instant"`
	CreatedAt time.Time `json:"created_at"`
}

// ProxySpec is what a configure_proxy command carries: the host's complete
// route set and the address a certificate authority is given for the
// account. It is a full snapshot, never a change -- the agent renders the
// whole Caddyfile from it, so a route the hub no longer knows about is gone
// after the next command rather than left behind.
type ProxySpec struct {
	// Enabled false is the proxy turned off: the agent takes the container
	// down and leaves the certificates on their volume, so turning it back
	// on does not ask for every certificate again.
	Enabled bool         `json:"enabled"`
	Email   string       `json:"email"`
	Routes  []ProxyRoute `json:"routes"`
}

// ProxyRoute is one line of the host's route set: everything the agent needs
// to render one site block and to reach what answers it.
type ProxyRoute struct {
	Domain string `json:"domain"`
	// Service and Port are the upstream, empty and zero for a redirect.
	Service string `json:"service"`
	Port    int    `json:"port"`
	TLS     bool   `json:"tls"`
	// RedirectTo is the domain this one answers 308 to, resolved to its name
	// by the hub, and "" for a proxied route.
	RedirectTo string `json:"redirect_to"`
	// RedirectTLS is whether RedirectTo is itself served over TLS -- ServeTLS
	// over the target's own domain and tls column, resolved by the hub
	// because a redirect's target is not always on this host's own route
	// set: an agent rendering the scheme to send a browser to for a target it
	// cannot see would otherwise have to guess at it. Meaningless when
	// RedirectTo is "".
	RedirectTLS bool `json:"redirect_tls"`
	// Project is the application's compose project name, which is also the
	// key of the network the agent connects the proxy to: docker compose
	// names it "<project>_default".
	Project string `json:"project"`
	// Upstream is the address this route is proxied to instead of a compose
	// service, and "" for every ordinary route. It is a relay's own: the
	// loopback port a host behind NAT forwards its own proxy from, which is
	// not a container on this host and so has no network to join. Service,
	// Port and Project are empty when it is set.
	Upstream string `json:"upstream"`
}

// ProxyState is a host's proxy as the API and MCP present it: whether it is
// on, the ACME account address, and the routes the hub would send.
type ProxyState struct {
	HostID  string       `json:"host_id"`
	Enabled bool         `json:"enabled"`
	Email   string       `json:"email"`
	Routes  []ProxyRoute `json:"routes"`
}

// ProxyTarget is the target every configure_proxy command carries. The kind
// acts on the host itself rather than on a unit or a container, and Command
// has one Target for every kind, so this is the constant that fills it and
// passes [ValidName] like every other target.
const ProxyTarget = "proxy"

// A domain is a hostname, lower-case, each label 1-63 characters of letters,
// digits and hyphens and not starting or ending with one. It reaches Caddy
// as a site address and Docker's DNS as nothing at all, so nothing here can
// be mistaken for a directive, a scheme or a port.
var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// ValidDomain reports whether s is a hostname the proxy can be asked to
// serve. Upper case is refused rather than folded: DNS does not care, but
// this is the same rule every other name in the vocabulary follows -- reject
// before use, never sanitise -- and an operator who typed one gets a
// sentence instead of a row that does not read back as it was written.
func ValidDomain(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	return domainPattern.MatchString(s)
}

// privateSuffixes are the domain endings no public certificate authority
// will ever issue for. They are resolvable inside a machine or a LAN and
// nowhere else, so a route on one is served over plain HTTP.
var privateSuffixes = []string{".local", ".internal", ".orb.local"}

// PublicDomain reports whether s is a name a certificate authority could
// answer a challenge for: it has a dot, and it does not end in one of the
// suffixes that never leave a machine. A route whose domain is not public is
// served on port 80 however its tls flag is set, because asking for a
// certificate it cannot get would fail on every renewal instead of once.
func PublicDomain(s string) bool {
	if !strings.Contains(s, ".") {
		return false
	}
	for _, suffix := range privateSuffixes {
		if strings.HasSuffix(s, suffix) {
			return false
		}
	}
	return true
}

// ServeTLS reports whether a route on this domain is actually served over
// TLS: its tls flag, and a name a certificate authority could answer a
// challenge for. A domain that is not public is served plain however its
// flag reads -- asking for a certificate that cannot be issued fails on
// every renewal rather than once -- so this, and not the flag alone, is what
// says what a host does with a request.
func ServeTLS(domain string, tls bool) bool {
	return tls && PublicDomain(domain)
}

// ValidPort reports whether p is a port an upstream can listen on.
func ValidPort(p int) bool { return p > 0 && p < 65536 }

// InstantPort is the port an instant address proxies to. An application's
// compose service is never inspected to find what it actually listens on --
// nothing here runs on a host -- so this is the same assumption an operator
// setting a domain by hand is nudged toward with `--port 80`: a container
// answering its one public port on 80.
const InstantPort = 80

// instantLabelPattern is what survives InstantLabel's sanitising: the DNS
// label alphabet a domain's first component may use.
var instantLabelPattern = regexp.MustCompile(`[^a-z0-9]+`)

// dnsLabelMax is the longest a single DNS label may be -- RFC 1035, and the
// same ceiling ValidDomain's own pattern enforces per label.
const dnsLabelMax = 63

// InstantLabel turns an application and environment name into the DNS label
// their instant address is served on: each lower-cased on its own, every run
// of characters that are not a-z0-9 collapsed to one hyphen, and a leading or
// trailing hyphen trimmed away, since a label may not start or end with one.
// The two are then joined as one label rather than two -- "app-env", not
// "app.env" -- because the wildcard already supplies every label after it.
//
// Neither name is restricted to ValidName's alphabet -- a project's, an
// environment's and an application's name are only ever required to be
// non-empty -- so this can still come back empty, for a pair with nothing in
// either that survives sanitising. The caller reads that as "no address to
// give": the domain it would build fails ValidDomain rather than being
// served under a leading dot, so nothing else here has to single the case
// out.
//
// A DNS label is at most 63 characters, and application is what an operator
// recognises the address by, so it is truncated only if it alone overruns
// that on its own; environment is truncated, or dropped altogether, to make
// the two fit together.
func InstantLabel(application, environment string) string {
	app := sanitizeLabel(application)
	env := sanitizeLabel(environment)
	switch {
	case app == "":
		return env
	case env == "":
		return app
	}
	if len(app) > dnsLabelMax {
		return strings.TrimRight(app[:dnsLabelMax], "-")
	}
	// -1 for the hyphen joining the two.
	if room := dnsLabelMax - len(app) - 1; room <= 0 {
		return app
	} else if len(env) > room {
		env = strings.TrimRight(env[:room], "-")
	}
	if env == "" {
		return app
	}
	return app + "-" + env
}

// sanitizeLabel lower-cases s and collapses every run of characters that are
// not a-z0-9 into one hyphen, trimming a leading or trailing one away.
func sanitizeLabel(s string) string {
	return strings.Trim(instantLabelPattern.ReplaceAllString(strings.ToLower(s), "-"), "-")
}
