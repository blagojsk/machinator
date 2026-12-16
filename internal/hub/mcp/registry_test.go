package mcpserver_test

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeSession stands in for an SDK session: a key for the registry, a Wait
// that returns when the test ends it, and a record of what it was sent.
type fakeSession struct {
	ended chan struct{}
	once  sync.Once
	sent  chan string
}

func newFakeSession() *fakeSession {
	return &fakeSession{ended: make(chan struct{}), sent: make(chan string, 256)}
}

func (s *fakeSession) wait() error { <-s.ended; return nil }

func (s *fakeSession) end() { s.once.Do(func() { close(s.ended) }) }

func (s *fakeSession) notify(_ context.Context, uri string) error {
	s.sent <- uri
	return nil
}

// got reads n notifications and returns them sorted.
func (s *fakeSession) got(t *testing.T, n int) []string {
	t.Helper()
	var out []string
	for range n {
		select {
		case uri := <-s.sent:
			out = append(out, uri)
		case <-time.After(5 * time.Second):
			t.Fatalf("got %v, wanted %d notifications", out, n)
		}
	}
	sort.Strings(out)
	return out
}

// quiet fails if anything more was sent.
func (s *fakeSession) quiet(t *testing.T) {
	t.Helper()
	select {
	case uri := <-s.sent:
		t.Errorf("unexpected notification of %s", uri)
	case <-time.After(50 * time.Millisecond):
	}
}

// orgFeeds is a broker with one feed per organization.
type orgFeeds struct {
	mu         sync.Mutex
	chans      map[string]chan hub.Update
	subscribed atomic.Int32
	released   atomic.Int32
}

func newOrgFeeds() *orgFeeds { return &orgFeeds{chans: map[string]chan hub.Update{}} }

func (f *orgFeeds) Subscribe(org string) (<-chan hub.Update, func()) {
	f.subscribed.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan hub.Update, 64)
	f.chans[org] = ch
	return ch, func() { f.released.Add(1) }
}

func (f *orgFeeds) publish(org string, u hub.Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chans[org] <- u
}

func eventOn(hostID string) hub.Update { return hub.Update{Event: &model.Event{HostID: hostID}} }

func sampleOn(hostID string) hub.Update { return hub.Update{Sample: &hub.SampleNotice{HostID: hostID}} }

func settle(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRegistryLifecycle(t *testing.T) {
	newReg := func() (*mcpserver.Registry, *orgFeeds) {
		feeds := newOrgFeeds()
		return mcpserver.NewRegistry(feeds, newFakeClock()), feeds
	}
	add := func(t *testing.T, r *mcpserver.Registry, s *fakeSession, uri string) {
		t.Helper()
		if err := r.Subscribe(s, s.wait, s.notify, "org", uri, ""); err != nil {
			t.Fatalf("Subscribe(%s): %v", uri, err)
		}
	}

	t.Run("a subscription adds one entry and the last unsubscribe removes it", func(t *testing.T) {
		r, feeds := newReg()
		s := newFakeSession()
		t.Cleanup(s.end)
		add(t, r, s, "machinator://fleet")
		add(t, r, s, "machinator://events")
		if r.Len() != 1 {
			t.Fatalf("Len = %d, want 1 entry for a session with two URIs", r.Len())
		}
		r.Unsubscribe(s, "machinator://fleet")
		if r.Len() != 1 {
			t.Fatalf("Len = %d after one of two unsubscribes, want 1", r.Len())
		}
		r.Unsubscribe(s, "machinator://events")
		if r.Len() != 0 {
			t.Fatalf("Len = %d after the last unsubscribe, want 0", r.Len())
		}
		settle(t, func() bool { return feeds.released.Load() == 1 }, "the broker feed to be released")
	})

	t.Run("a session that ends without unsubscribing is removed", func(t *testing.T) {
		r, feeds := newReg()
		s := newFakeSession()
		add(t, r, s, "machinator://fleet")
		s.end()
		settle(t, func() bool { return r.Len() == 0 }, "the ended session to leave")
		settle(t, func() bool { return feeds.released.Load() == 1 }, "the broker feed to be released")
	})

	t.Run("the broker feed is shared by an organization and released with its last entry", func(t *testing.T) {
		r, feeds := newReg()
		a, b := newFakeSession(), newFakeSession()
		t.Cleanup(a.end)
		t.Cleanup(b.end)
		add(t, r, a, "machinator://fleet")
		add(t, r, b, "machinator://fleet")
		if feeds.subscribed.Load() != 1 {
			t.Errorf("%d broker subscriptions for two sessions of one organization, want 1", feeds.subscribed.Load())
		}
		r.Unsubscribe(a, "machinator://fleet")
		if feeds.released.Load() != 0 {
			t.Error("the feed was released while a session still used it")
		}
		r.Unsubscribe(b, "machinator://fleet")
		settle(t, func() bool { return feeds.released.Load() == 1 }, "the feed to be released")
	})

	t.Run("the 33rd subscription is refused with its reason, and a held URI is not a new one", func(t *testing.T) {
		r, _ := newReg()
		s := newFakeSession()
		t.Cleanup(s.end)
		for i := range mcpserver.MaxSubscriptions {
			add(t, r, s, fmt.Sprintf("machinator://hosts/h%d", i))
		}
		add(t, r, s, "machinator://hosts/h0")
		err := r.Subscribe(s, s.wait, s.notify, "org", "machinator://hosts/extra", "")
		if err == nil || err.Error() != "too many subscriptions: at most 32 per session" {
			t.Errorf("error = %v, want too many subscriptions: at most 32 per session", err)
		}
		r.Unsubscribe(s, "machinator://hosts/h0")
		add(t, r, s, "machinator://hosts/extra")
	})

	t.Run("repeated subscribe and unsubscribe cycles leave the goroutines flat", func(t *testing.T) {
		r, feeds := newReg()
		s := newFakeSession()
		t.Cleanup(s.end)
		cycle := func() {
			add(t, r, s, "machinator://fleet")
			r.Unsubscribe(s, "machinator://fleet")
		}
		cycle()
		settle(t, func() bool { return feeds.released.Load() == feeds.subscribed.Load() }, "the first cycle to wind down")
		base := runtime.NumGoroutine()
		for range 200 {
			cycle()
		}
		settle(t, func() bool { return feeds.released.Load() == feeds.subscribed.Load() }, "the cycles to wind down")
		settle(t, func() bool { return runtime.NumGoroutine() <= base+2 },
			fmt.Sprintf("goroutines to return to about %d, have %d", base, runtime.NumGoroutine()))
	})

	t.Run("concurrent subscribe, unsubscribe, fan-out and ending do not race", func(t *testing.T) {
		r, feeds := newReg()
		var wg sync.WaitGroup
		for i := range 8 {
			s := newFakeSession()
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := range 50 {
					uri := fmt.Sprintf("machinator://hosts/h%d", j%4)
					_ = r.Subscribe(s, s.wait, s.notify, "org", uri, "h")
					r.Dispatch("org", sampleOn("h"))
					if j%3 == 0 {
						r.Unsubscribe(s, uri)
					}
				}
				if i%2 == 0 {
					s.end()
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				feeds.mu.Lock()
				ch := feeds.chans["org"]
				feeds.mu.Unlock()
				if ch != nil {
					select {
					case ch <- sampleOn("h"):
					default:
					}
				}
			}
		}()
		wg.Wait()
	})
}

func TestRegistryFanOut(t *testing.T) {
	type sub struct{ uri, host string }
	subscribe := func(t *testing.T, org string, r *mcpserver.Registry, subs ...sub) *fakeSession {
		t.Helper()
		s := newFakeSession()
		t.Cleanup(s.end)
		for _, u := range subs {
			if err := r.Subscribe(s, s.wait, s.notify, org, u.uri, u.host); err != nil {
				t.Fatalf("Subscribe: %v", err)
			}
		}
		return s
	}
	host := sub{"machinator://hosts/web1", "h1"}
	hostByID := sub{"machinator://hosts/h1", "h1"}
	otherHost := sub{"machinator://hosts/web2", "h2"}
	fleet := sub{"machinator://fleet", ""}
	events := sub{"machinator://events", ""}

	tests := []struct {
		name   string
		subs   []sub
		update hub.Update
		want   []string
	}{
		{"an event on a host notifies the host, the fleet and the log", []sub{host, fleet, events},
			eventOn("h1"), []string{events.uri, fleet.uri, host.uri}},
		{"a sample on a host notifies the host and the fleet, not the log", []sub{host, fleet, events},
			sampleOn("h1"), []string{fleet.uri, host.uri}},
		{"a host subscribed by name and by id is notified under both", []sub{host, hostByID},
			sampleOn("h1"), []string{hostByID.uri, host.uri}},
		{"another host's change notifies not this host", []sub{otherHost, fleet},
			sampleOn("h1"), []string{fleet.uri}},
		{"an event naming no host changes the log only", []sub{host, fleet, events},
			eventOn(""), []string{events.uri}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := mcpserver.NewRegistry(newOrgFeeds(), newFakeClock())
			s := subscribe(t, "org", r, tt.subs...)
			r.Dispatch("org", tt.update)
			got := s.got(t, len(tt.want))
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("notified %v, want %v", got, tt.want)
				}
			}
			s.quiet(t)
		})
	}

	t.Run("a work notice and a stream chunk update nothing", func(t *testing.T) {
		r := mcpserver.NewRegistry(newOrgFeeds(), newFakeClock())
		s := subscribe(t, "org", r, host, fleet, events)
		r.Dispatch("org", hub.Update{Work: &hub.WorkNotice{Kind: hub.WorkDeployment, ID: "1", State: "running"}})
		r.Dispatch("org", hub.Update{Stream: &hub.StreamChunk{}})
		s.quiet(t)
	})

	t.Run("another organization's subscriber receives nothing", func(t *testing.T) {
		r := mcpserver.NewRegistry(newOrgFeeds(), newFakeClock())
		mine := subscribe(t, "org", r, fleet)
		theirs := subscribe(t, "other", r, fleet)
		r.Dispatch("org", sampleOn("h1"))
		mine.got(t, 1)
		theirs.quiet(t)
	})

	t.Run("nothing is sent after the unsubscribe", func(t *testing.T) {
		r := mcpserver.NewRegistry(newOrgFeeds(), newFakeClock())
		s := subscribe(t, "org", r, fleet, events)
		r.Unsubscribe(s, fleet.uri)
		r.Dispatch("org", eventOn("h1"))
		if got := s.got(t, 1); got[0] != events.uri {
			t.Errorf("notified %v, want only the log", got)
		}
		s.quiet(t)
	})

	t.Run("what the broker publishes reaches the session", func(t *testing.T) {
		feeds := newOrgFeeds()
		r := mcpserver.NewRegistry(feeds, newFakeClock())
		s := subscribe(t, "org", r, fleet)
		feeds.publish("org", sampleOn("h1"))
		s.got(t, 1)
	})
}

func TestRegistryCoalescesPerURI(t *testing.T) {
	clock := newFakeClock()
	r := mcpserver.NewRegistry(newOrgFeeds(), clock)
	s := newFakeSession()
	t.Cleanup(s.end)
	if err := r.Subscribe(s, s.wait, s.notify, "org", "machinator://fleet", ""); err != nil {
		t.Fatal(err)
	}

	r.Dispatch("org", sampleOn("h1"))
	if got := s.got(t, 1); got[0] != "machinator://fleet" {
		t.Fatalf("first change: %v", got)
	}
	for range 4 {
		clock.Advance(time.Second)
		r.Dispatch("org", sampleOn("h1"))
	}
	clock.WaitTimers(t, 1)
	s.quiet(t)

	clock.Advance(mcpserver.CoalesceInterval)
	if got := s.got(t, 1); got[0] != "machinator://fleet" {
		t.Fatalf("second notification: %v", got)
	}
	s.quiet(t)

	clock.Advance(mcpserver.CoalesceInterval)
	r.Dispatch("org", sampleOn("h1"))
	if got := s.got(t, 1); got[0] != "machinator://fleet" {
		t.Fatalf("a change after a quiet interval is sent at once: %v", got)
	}
}
