package mcpserver_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
)

// fakeFeed is a subscriber broker a test publishes into by hand, and counts
// how many subscriptions it handed out and how many were given back.
type fakeFeed struct {
	ch         chan hub.Update
	subscribed atomic.Int32
	released   atomic.Int32
}

func newFakeFeed() *fakeFeed { return &fakeFeed{ch: make(chan hub.Update, 64)} }

func (f *fakeFeed) Subscribe(string) (<-chan hub.Update, func()) {
	f.subscribed.Add(1)
	return f.ch, func() { f.released.Add(1) }
}

func work(kind, id, state string) hub.Update {
	return hub.Update{Work: &hub.WorkNotice{Kind: kind, ID: id, State: state}}
}

// followHarness runs one progress call's follow on a goroutine.
type followHarness struct {
	feed   *fakeFeed
	clock  *fakeClock
	sent   chan *mcp.ProgressNotificationParams
	done   chan struct{}
	cancel context.CancelFunc
}

func startFollow(t *testing.T, total int, rows ...mcpserver.Follower) *followHarness {
	t.Helper()
	h := &followHarness{
		feed: newFakeFeed(), clock: newFakeClock(),
		sent: make(chan *mcp.ProgressNotificationParams, 64), done: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	t.Cleanup(cancel)
	call := mcpserver.NewProgressCall(h.feed, "org", "tok-1", h.clock,
		func(_ context.Context, p *mcp.ProgressNotificationParams) error {
			h.sent <- p
			return nil
		})
	go func() {
		defer close(h.done)
		defer call.Close()
		call.Follow(ctx, total, rows)
	}()
	h.clock.WaitTimers(t, 2)
	return h
}

func (h *followHarness) expect(t *testing.T, progress, total float64, message string) {
	t.Helper()
	select {
	case p := <-h.sent:
		if p.ProgressToken != "tok-1" || p.Progress != progress || p.Total != total || p.Message != message {
			t.Fatalf("notification = %+v, want token tok-1 progress %v total %v message %q", p, progress, total, message)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no notification, wanted progress %v %q", progress, message)
	}
}

func (h *followHarness) finished(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not return")
	}
	if extra := len(h.sent); extra != 0 {
		t.Errorf("%d more notifications than expected", extra)
	}
	if h.feed.subscribed.Load() != 1 || h.feed.released.Load() != 1 {
		t.Errorf("broker subscriptions opened %d, released %d, want 1 and 1",
			h.feed.subscribed.Load(), h.feed.released.Load())
	}
}

func deploymentRow(id, label string, read func(context.Context) (string, error)) mcpserver.Follower {
	return mcpserver.NewStateFollower(hub.WorkDeployment, id, label, []string{"running"}, []string{"succeeded", "failed"}, read)
}

func TestFollowSendsProgressFromNotices(t *testing.T) {
	never := func(context.Context) (string, error) { return "queued", nil }

	t.Run("each notice for an own row is one notification, rising, with the total", func(t *testing.T) {
		h := startFollow(t, 4, deploymentRow("1", "deployment 7 on web-1", never), deploymentRow("2", "deployment 7 on web-2", never))
		h.feed.ch <- work(hub.WorkDeployment, "1", "running")
		h.expect(t, 1, 4, "deployment 7 on web-1: running")
		h.feed.ch <- work(hub.WorkDeployment, "2", "running")
		h.expect(t, 2, 4, "deployment 7 on web-2: running")
		h.feed.ch <- work(hub.WorkDeployment, "1", "succeeded")
		h.expect(t, 3, 4, "deployment 7 on web-1: succeeded")
		h.feed.ch <- work(hub.WorkDeployment, "2", "failed")
		h.expect(t, 4, 4, "deployment 7 on web-2: failed")
		h.finished(t)
	})

	t.Run("a notice for another row, another kind or a non-work update sends nothing", func(t *testing.T) {
		h := startFollow(t, 2, deploymentRow("1", "deployment 7 on web-1", never))
		h.feed.ch <- work(hub.WorkDeployment, "9", "running")
		h.feed.ch <- work(hub.WorkBackup, "1", "succeeded")
		h.feed.ch <- hub.Update{Sample: &hub.SampleNotice{HostID: "h"}}
		h.feed.ch <- work(hub.WorkDeployment, "1", "running")
		h.expect(t, 1, 2, "deployment 7 on web-1: running")
		h.feed.ch <- work(hub.WorkDeployment, "1", "succeeded")
		h.expect(t, 2, 2, "deployment 7 on web-1: succeeded")
		h.finished(t)
	})

	t.Run("a late notice for a state already reported is not counted twice", func(t *testing.T) {
		h := startFollow(t, 2, deploymentRow("1", "deployment 7 on web-1", never))
		h.feed.ch <- work(hub.WorkDeployment, "1", "running")
		h.feed.ch <- work(hub.WorkDeployment, "1", "running")
		h.expect(t, 1, 2, "deployment 7 on web-1: running")
		h.feed.ch <- work(hub.WorkDeployment, "1", "succeeded")
		h.expect(t, 2, 2, "deployment 7 on web-1: succeeded")
		h.finished(t)
	})
}

func TestFollowRereadsWhatTheBrokerDropped(t *testing.T) {
	t.Run("a dropped notice is found by the re-read and reported once", func(t *testing.T) {
		var state atomic.Value
		state.Store("queued")
		read := func(context.Context) (string, error) { return state.Load().(string), nil }
		h := startFollow(t, 4, deploymentRow("1", "deployment 7 on web-1", read), deploymentRow("2", "deployment 7 on web-2", read))

		h.clock.Advance(mcpserver.ProgressReread)
		h.clock.WaitTimers(t, 2)
		if len(h.sent) != 0 {
			t.Fatalf("a row that has not moved was reported: %d notifications", len(h.sent))
		}
		state.Store("succeeded")
		h.clock.Advance(mcpserver.ProgressReread)
		h.expect(t, 1, 4, "deployment 7 on web-1: succeeded")
		h.expect(t, 2, 4, "deployment 7 on web-2: succeeded")
		h.finished(t)
	})

	t.Run("a notice that arrives after the re-read found the state sends nothing more", func(t *testing.T) {
		var done atomic.Bool
		readA := func(context.Context) (string, error) {
			if done.Load() {
				return "succeeded", nil
			}
			return "queued", nil
		}
		never := func(context.Context) (string, error) { return "queued", nil }
		h := startFollow(t, 4, deploymentRow("1", "A", readA), deploymentRow("2", "B", never))
		done.Store(true)
		h.clock.Advance(mcpserver.ProgressReread)
		h.expect(t, 1, 4, "A: succeeded")
		h.feed.ch <- work(hub.WorkDeployment, "1", "succeeded")
		h.feed.ch <- work(hub.WorkDeployment, "2", "running")
		h.expect(t, 2, 4, "B: running")
		h.feed.ch <- work(hub.WorkDeployment, "2", "succeeded")
		h.expect(t, 3, 4, "B: succeeded")
		h.finished(t)
	})

	t.Run("a row that cannot be re-read ends without a notification", func(t *testing.T) {
		gone := func(context.Context) (string, error) { return "", errors.New("not found") }
		h := startFollow(t, 2, deploymentRow("1", "A", gone))
		h.clock.Advance(mcpserver.ProgressReread)
		h.finished(t)
	})
}

func TestFollowEnds(t *testing.T) {
	never := func(context.Context) (string, error) { return "queued", nil }

	t.Run("at the end of the window, with the work still running", func(t *testing.T) {
		h := startFollow(t, 2, deploymentRow("1", "A", never))
		h.clock.Advance(mcpserver.ProgressWindow)
		h.finished(t)
	})

	t.Run("when the call is cancelled", func(t *testing.T) {
		h := startFollow(t, 2, deploymentRow("1", "A", never))
		h.cancel()
		h.finished(t)
	})
}

func TestFollowOfNoCallIsANoop(t *testing.T) {
	var call *mcpserver.ProgressCall
	call.Follow(context.Background(), 2, []mcpserver.Follower{deploymentRow("1", "A", nil)})
	call.Close()
}
