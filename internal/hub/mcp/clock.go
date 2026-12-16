package mcpserver

import (
	"time"

	"github.com/blagojsk/machinator/internal/hub"
)

// Clock is the time this package reads: the 10-minute progress window, the
// 15-second re-read and the 5-second coalescing all take it as a parameter,
// so a test advances it rather than sleeping.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// SystemClock is the Clock of a running hub.
type SystemClock struct{}

// Now returns the wall clock's time.
func (SystemClock) Now() time.Time { return time.Now() }

// After waits on the wall clock.
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Feed is the subscriber broker, as far as this package reads it. A
// *[hub.Service] is one, which is what a running hub uses.
type Feed interface {
	Subscribe(orgID string) (<-chan hub.Update, func())
}

// Options is what [NewServerWithOptions] and [HandlerWithOptions] take beyond
// the arguments [NewServer] and [Handler] do: the clock, and the registry of
// subscribed sessions a handler shares between the servers it builds. A zero
// Options is what NewServer and Handler use.
type Options struct {
	// Clock is nil for the wall clock.
	Clock Clock
	// Registry is nil for a registry of the server's own; a handler builds
	// one and passes it to every server it creates.
	Registry *Registry
	// Feed is nil for the service's own broker.
	Feed Feed
	// ResourceMetadataURL, when set, is named in the challenge a 401 carries so a client can discover how to
	// authenticate; empty answers the bare 401.
	ResourceMetadataURL string
}
