// Package tunnel reaches the providers that put a host with no public
// address in front of the internet -- Cloudflare today (the tunnels spec).
// A provider is reached from here and nowhere else: everything above this
// package holds a [Provider] and cannot tell which one it is talking to,
// the same discipline internal/hub/cloud keeps for a cloud host provider.
//
// Nothing here has been verified against a real Cloudflare account -- see
// the tunnels spec for what that means and the change
// verify-cloudflare-tunnel for verifying it.
//
// The relay provider has no client at all: a relay is a second machinator
// host, reached the way every host is, through a command.
package tunnel

import (
	"context"
	"fmt"
)

// ProxyService is where a tunnel sends every request it accepts: the host's
// own Caddy container, by the name internal/proxy gives it, on the network
// internal/tunnel joins them both to. It is spelled here because the hub is
// what writes a provider's ingress configuration.
const ProxyService = "http://machinator-proxy:80"

// Ingress is one rule of a tunnel's configuration: a hostname, and where
// requests for it go. Service is [ProxyService] for every rule the hub
// writes; the field exists because a provider's own configuration has one and
// a test that asserted a constant would be asserting nothing.
type Ingress struct {
	Hostname string
	Service  string
}

// IngressFor is the rule set for one host's domains, in the order given.
func IngressFor(hostnames []string) []Ingress {
	rules := make([]Ingress, 0, len(hostnames))
	for _, h := range hostnames {
		rules = append(rules, Ingress{Hostname: h, Service: ProxyService})
	}
	return rules
}

// Tunnel is one tunnel as a provider reports it: the provider's own id, the
// name it was created under, and the token the host authenticates with. The
// token is returned by [Provider.CreateTunnel] and by nothing else here, and
// it is never logged.
type Tunnel struct {
	ID    string
	Name  string
	Token string
}

// Provider is a tunnel provider the hub can create a tunnel at. Every failure
// is an [*Error] carrying the provider's own message and nothing else: not a
// request body, which carries the account token, and not the connector token
// a create answered with.
type Provider interface {
	// CreateTunnel creates a tunnel and returns it with the token the host
	// runs its connector against.
	CreateTunnel(ctx context.Context, name string) (Tunnel, error)
	// TunnelToken reads one tunnel's connector token again. The hub stores
	// no copy of it: a configure_tunnel command is built with a token read
	// here, so there is one copy of it and it is the provider's.
	TunnelToken(ctx context.Context, id string) (string, error)
	// SetIngress replaces a tunnel's whole ingress configuration. It is a
	// snapshot for the same reason a route set is: a hostname the hub no
	// longer knows about is gone after the next call rather than left behind.
	SetIngress(ctx context.Context, id string, ingress []Ingress) error
	// SetDNS points every hostname at the tunnel, creating a record or
	// correcting one that already exists.
	SetDNS(ctx context.Context, id string, hostnames []string) error
	// DeleteDNS removes the records SetDNS wrote. A hostname with no record
	// is not a failure: it is the state DeleteDNS is asked to reach.
	DeleteDNS(ctx context.Context, hostnames []string) error
	// DeleteTunnel deletes the tunnel itself, by the provider's own id.
	DeleteTunnel(ctx context.Context, id string) error
}

// Error is what every provider call fails with, over an HTTP request that
// itself succeeded: a rate limit, a validation failure, an unknown tunnel id.
// Status is the HTTP status the provider answered with; Message is its own
// error text, read out of its own error shape and never a raw response body,
// which could carry more than the one field a caller is meant to see.
// Unreadable marks an answer that is not what the provider documents, whatever
// its status: the provider's failure, and not a refusal of the request.
type Error struct {
	Provider   string
	Status     int
	Message    string
	Unreadable bool
}

// Error satisfies the error interface.
func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s (status %d)", e.Provider, e.Message, e.Status)
}
