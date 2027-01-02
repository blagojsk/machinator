package mcpserver

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

const (
	// coalesceInterval is the shortest time between two notifications of one
	// URI to one session.
	coalesceInterval = 5 * time.Second
	// maxSubscriptions is how many URIs one session may hold.
	maxSubscriptions = 32
)

// errTooManySubscriptions is what the 33rd subscription of a session is refused with.
var errTooManySubscriptions = errors.New("too many subscriptions: at most 32 per session")

// Registry holds the sessions that have subscribed to a resource, per
// organization, and fans a change out to them. The SDK keeps one server per
// session and notifies only the sessions of the server asked, so what the
// broker publishes has to reach each of those servers from outside. A session
// enters on its first accepted subscription and leaves on its last
// unsubscribe or when it ends; a server nobody subscribed through is never in
// it.
type Registry struct {
	feed  Feed
	clock Clock

	mu      sync.Mutex
	entries map[any]*entry
	orgs    map[string]*orgFan
	waiting map[any]struct{}
}

// NewRegistry returns an empty registry that reads feed and clock. It starts
// nothing until a session subscribes.
func NewRegistry(feed Feed, clock Clock) *Registry {
	return newRegistry(feed, clock)
}

func newRegistry(feed Feed, clock Clock) *Registry {
	return &Registry{
		feed: feed, clock: clock,
		entries: map[any]*entry{}, orgs: map[string]*orgFan{}, waiting: map[any]struct{}{},
	}
}

// Len is how many sessions are subscribed to something.
func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// orgFan is the one goroutine that reads an organization's broker feed for
// every entry in it.
type orgFan struct {
	entries int
	stop    chan struct{}
}

// entry is one subscribed session.
type entry struct {
	org    string
	notify func(ctx context.Context, uri string) error
	// uris maps each subscribed URI to the host id it resolved to, "" for
	// the two that name none.
	uris  map[string]string
	dirty map[string]struct{}
	last  map[string]time.Time
	wake  chan struct{}
	ctx   context.Context
	stop  context.CancelFunc
}

// subscribe registers sess's interest in uri. wait returns when the session
// ends. notify sends one resources/updated for a URI on the session's server.
func (r *Registry) subscribe(sess any, wait func() error, notify func(context.Context, string) error,
	org, uri, hostID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[sess]
	if e == nil {
		e = &entry{
			org: org, notify: notify, uris: map[string]string{}, dirty: map[string]struct{}{},
			last: map[string]time.Time{}, wake: make(chan struct{}, 1),
		}
		e.ctx, e.stop = context.WithCancel(context.Background())
	}
	if _, held := e.uris[uri]; !held && len(e.uris) >= maxSubscriptions {
		return errTooManySubscriptions
	}
	e.uris[uri] = hostID
	if r.entries[sess] != nil {
		return nil
	}
	r.entries[sess] = e
	fan := r.orgs[org]
	if fan == nil {
		fan = &orgFan{stop: make(chan struct{})}
		r.orgs[org] = fan
		updates, release := r.feed.Subscribe(org)
		go r.fanOut(org, updates, release, fan.stop)
	}
	fan.entries++
	go r.run(e)
	if _, waiting := r.waiting[sess]; !waiting {
		r.waiting[sess] = struct{}{}
		go func() {
			_ = wait()
			r.ended(sess)
		}()
	}
	return nil
}

// unsubscribe drops uri from sess, and sess itself with its last one.
func (r *Registry) unsubscribe(sess any, uri string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[sess]
	if e == nil {
		return
	}
	delete(e.uris, uri)
	delete(e.dirty, uri)
	delete(e.last, uri)
	if len(e.uris) == 0 {
		r.removeLocked(sess, e)
	}
}

// ended is what the session's end does: the entry goes and the waiter's
// bookkeeping with it.
func (r *Registry) ended(sess any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.entries[sess]; e != nil {
		r.removeLocked(sess, e)
	}
	delete(r.waiting, sess)
}

func (r *Registry) removeLocked(sess any, e *entry) {
	delete(r.entries, sess)
	e.stop()
	if fan := r.orgs[e.org]; fan != nil {
		if fan.entries--; fan.entries == 0 {
			close(fan.stop)
			delete(r.orgs, e.org)
		}
	}
}

// fanOut turns what the broker publishes into marks on the entries it
// concerns, until the organization's last entry leaves.
func (r *Registry) fanOut(org string, updates <-chan hub.Update, release func(), stop <-chan struct{}) {
	defer release()
	for {
		select {
		case u := <-updates:
			r.dispatch(org, u)
		case <-stop:
			return
		}
	}
}

// dispatch marks the URIs an update changes: an event or a sample notice
// naming a host changes that host's document and the fleet's, and an event
// changes the log's. A work notice and a stream chunk change none.
func (r *Registry) dispatch(org string, u hub.Update) {
	var hostID string
	var event bool
	switch {
	case u.Event != nil:
		hostID, event = u.Event.HostID, true
	case u.Sample != nil:
		hostID = u.Sample.HostID
	default:
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if e.org != org {
			continue
		}
		changed := false
		for uri, host := range e.uris {
			if (uri == fleetURI && hostID != "") || (uri == eventsURI && event) ||
				(host != "" && host == hostID) {
				e.dirty[uri] = struct{}{}
				changed = true
			}
		}
		if changed {
			select {
			case e.wake <- struct{}{}:
			default:
			}
		}
	}
}

// run sends an entry's notifications: at once for a URI not sent in the last
// coalesceInterval, and when the interval ends for one that changed inside it.
func (r *Registry) run(e *entry) {
	var timer <-chan time.Time
	for {
		select {
		case <-e.wake:
		case <-timer:
		case <-e.ctx.Done():
			return
		}
		now := r.clock.Now()
		var send []string
		var next time.Duration
		r.mu.Lock()
		for uri := range e.dirty {
			wait := coalesceInterval - now.Sub(e.last[uri])
			if wait <= 0 {
				send = append(send, uri)
				e.last[uri] = now
				delete(e.dirty, uri)
			} else if next == 0 || wait < next {
				next = wait
			}
		}
		r.mu.Unlock()
		slices.Sort(send)
		for _, uri := range send {
			_ = e.notify(e.ctx, uri)
		}
		timer = nil
		if next > 0 {
			timer = r.clock.After(next)
		}
	}
}

// resourceUpdated builds the one notification a session is sent.
func resourceUpdated(uri string) *mcp.ResourceUpdatedNotificationParams {
	return &mcp.ResourceUpdatedNotificationParams{URI: uri}
}
