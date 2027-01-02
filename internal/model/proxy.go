package model

import (
	"regexp"
)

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
	// RedirectTLS is whether RedirectTo is itself served over TLS, resolved by the hub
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
