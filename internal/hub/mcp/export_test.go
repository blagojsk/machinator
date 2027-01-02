package mcpserver

import (
	"context"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// ToolScopes is toolScopes, for the tests in package mcpserver_test.
var ToolScopes = toolScopes

// The limits the spec names, for the test that holds them to the plan.
const (
	CoalesceInterval = coalesceInterval
	MaxSubscriptions = maxSubscriptions
)

// The methods below are the unexported machinery the registry tests drive
// directly, with a clock and a broker of their own.

// Subscribe is Registry.subscribe.
func (r *Registry) Subscribe(sess any, wait func() error, notify func(context.Context, string) error,
	org, uri, hostID string) error {
	return r.subscribe(sess, wait, notify, org, uri, hostID)
}

// Unsubscribe is Registry.unsubscribe.
func (r *Registry) Unsubscribe(sess any, uri string) { r.unsubscribe(sess, uri) }

// Dispatch is Registry.dispatch.
func (r *Registry) Dispatch(org string, u hub.Update) { r.dispatch(org, u) }

// KnownErr is knownErr, for the tests in package mcpserver_test.
var KnownErr = knownErr
