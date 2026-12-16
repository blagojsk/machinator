// Package cloud reaches Hetzner Cloud and DigitalOcean to create and delete
// servers for cloud provisioning (the cloud-provisioning spec). A
// provider is reached from here and nowhere else: everything above this
// package holds a [Provider] and cannot tell which gateway it is talking to,
// the same discipline internal/payments/agentaos keeps for a payment
// provider.
//
// Nothing here has been verified against a real Hetzner Cloud or
// DigitalOcean account -- see the cloud-provisioning spec for what that
// means and the change verify-cloud-providers for verifying it.
package cloud

import (
	"context"
	"fmt"
)

// CreateRequest is what [Provider.CreateServer] takes: a name, where to
// create it, what to create, and the cloud-init body every provider hands
// the new machine on first boot. SSHKeys is Hetzner's own optional field --
// DigitalOcean's request in the cloud-provisioning spec's table carries
// none -- and is simply unused by a provider that has nowhere to put it.
type CreateRequest struct {
	Name     string
	Region   string
	Size     string
	Image    string
	UserData string // the #cloud-config body
	SSHKeys  []string
}

// Server is one provisioned machine as a provider reports it, the shape
// every provider's response is read into regardless of the field names on
// the wire.
type Server struct {
	ID     string // the provider's own id, never machinator's
	Name   string
	Status string // the provider's own status word, e.g. "running" or "active"
	IPv4   string // "" until the provider has assigned one
}

// Option is one choice in a provider's own list of regions, sizes or
// images -- an id to send back on [CreateRequest] and a name to show someone
// choosing between them.
type Option struct {
	ID   string
	Name string
}

// Provider is a cloud host provider machinator can create and delete a
// server at. Every call takes a context and every failure is an [*Error],
// carrying the provider's own message and nothing else: not a request body,
// which may carry the cloud-init that embeds a host token, and not the
// bearer token that reached it.
type Provider interface {
	// CreateServer starts creating a server and returns it as the provider
	// answers immediately -- usually still provisioning, with no IPv4 yet.
	CreateServer(ctx context.Context, req CreateRequest) (Server, error)
	// GetServer returns one server's current state, by the provider's own id.
	GetServer(ctx context.Context, id string) (Server, error)
	// DeleteServer asks the provider to delete a server, by its own id.
	DeleteServer(ctx context.Context, id string) error
	// RebootServer asks the provider for a soft reboot of a server, by its own
	// id: the ACPI signal a machine may honour or ignore, never a power cycle.
	RebootServer(ctx context.Context, id string) error
	// Options lists what a caller may pass as CreateRequest's Region, Size
	// and Image: the provider's own regions (or locations), server sizes (or
	// types) and images, each an id and a display name.
	Options(ctx context.Context) (regions, sizes, images []Option, err error)
}

// Error is what every provider call fails with, over an HTTP request that
// itself succeeded: a rate limit, a validation failure, an unknown server
// id. Status is the HTTP status the provider answered with; Message is its
// own error text, read out of its own error shape and never a raw response
// body, which could carry more than the one field a caller is meant to see.
type Error struct {
	Provider string
	Status   int
	Message  string
}

// Error satisfies the error interface.
func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s (status %d)", e.Provider, e.Message, e.Status)
}
