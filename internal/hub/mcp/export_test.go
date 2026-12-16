package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
)

// ToolScopes is toolScopes, for the tests in package mcpserver_test.
var ToolScopes = toolScopes

// The names below are the unexported machinery the progress and registry tests
// drive directly, with a clock and a broker of their own.

type (
	// ProgressCall is progressCall.
	ProgressCall = progressCall
	// Follower is follower.
	Follower = follower
)

// The limits the spec names, for the test that holds them to the plan.
const (
	ProgressWindow   = progressWindow
	ProgressReread   = progressReread
	CoalesceInterval = coalesceInterval
	MaxSubscriptions = maxSubscriptions
)

// NewProgressCall is newProgressCall.
func NewProgressCall(feed Feed, orgID string, token any, clock Clock, notify func(context.Context, *mcp.ProgressNotificationParams) error,
) *ProgressCall {
	return newProgressCall(feed, orgID, token, clock, notify)
}

// Follow is progressCall.follow.
func (p *progressCall) Follow(ctx context.Context, total int, rows []Follower) {
	p.follow(ctx, total, rows)
}

// Close is progressCall.close.
func (p *progressCall) Close() { p.close() }

// NewStateFollower is a stateFollower over the given states, in order.
func NewStateFollower(kind, id, label string, running, ends []string, read func(context.Context) (string, error),
) Follower {
	return &stateFollower{kind: kind, id: id, label: label, rank: ranksOf(running, ends...), read: read}
}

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
