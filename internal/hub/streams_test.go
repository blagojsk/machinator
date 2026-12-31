package hub

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// onlineHost registers a host and marks it online, which is what a tail
// needs: a host that is not reporting is refused before a stream is opened.
func (f *fixture) onlineHost(t *testing.T, name string) model.Host {
	t.Helper()
	host := f.addHost(t, name)
	if err := f.org.SetHostOnline(context.Background(), host.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	host.Online = true
	return host
}

// waitChunk takes the next stream chunk off a watcher's feed, ignoring
// whatever else the organization published while it waited.
func waitChunk(t *testing.T, updates <-chan Update, timeout time.Duration) StreamChunk {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case u := <-updates:
			if u.Stream != nil {
				return *u.Stream
			}
		case <-deadline:
			t.Fatal("no stream chunk arrived")
		}
	}
}

// TestTailQueuesAStreamingCommand covers what starting a tail does: it hands
// the caller a stream id and leaves the host a command carrying the same one,
// without waiting on the agent for anything.
func TestTailQueuesAStreamingCommand(t *testing.T) {
	tests := []struct {
		name  string
		start func(f *fixture, host model.Host) (string, error)
		kind  model.CommandKind
	}{
		{
			name: "a unit",
			kind: model.StreamUnitLogs,
			start: func(f *fixture, host model.Host) (string, error) {
				return f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service",
					LogQuery{Lines: 20, Match: "boom"})
			},
		},
		{
			name: "a container",
			kind: model.StreamContainerLogs,
			start: func(f *fixture, host model.Host) (string, error) {
				return f.TailContainerLogs(context.Background(), f.principal("actor"), host, "web",
					LogQuery{Lines: 20, Match: "boom"})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.onlineHost(t, "web-1")

			id, err := tt.start(f, host)
			if err != nil {
				t.Fatalf("tail: %v", err)
			}
			if id == "" {
				t.Fatal("tail returned no stream id")
			}

			cmds, err := f.WaitCommands(context.Background(), host.ID, 0)
			if err != nil {
				t.Fatalf("WaitCommands: %v", err)
			}
			if len(cmds) != 1 {
				t.Fatalf("queued %d commands, want 1", len(cmds))
			}
			cmd := cmds[0]
			if cmd.Kind != tt.kind {
				t.Errorf("kind = %q, want %q", cmd.Kind, tt.kind)
			}
			if cmd.StreamID != id {
				t.Errorf("command StreamID = %q, want the returned %q", cmd.StreamID, id)
			}
			if cmd.Lines != 20 || cmd.Match != "boom" {
				t.Errorf("command lines/match = %d/%q, want 20/boom", cmd.Lines, cmd.Match)
			}
		})
	}
}

// TestTailRefusesAnOfflineHost covers the same promise every other command
// makes: a host that is not reporting is answered at once, rather than with a
// stream nothing will ever write to.
func TestTailRefusesAnOfflineHost(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1") // never reported

	if _, err := f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service", LogQuery{}); !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("err = %v, want ErrHostUnreachable", err)
	}
	if cmds, _ := f.WaitCommands(context.Background(), host.ID, 0); len(cmds) != 0 {
		t.Errorf("queued %d commands for an offline host, want 0", len(cmds))
	}
}

// TestStreamFansOutToWatchers covers the primitive itself: a chunk written by
// a host reaches everybody watching that stream, and the end frame says what
// ended it.
func TestStreamFansOutToWatchers(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	id, err := f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("tail: %v", err)
	}

	first, err := f.WatchStream(f.principal("actor"), id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer first.Close()
	second, err := f.WatchStream(f.principal("actor"), id)
	if err != nil {
		t.Fatalf("WatchStream (second): %v", err)
	}

	if err := f.WriteStream(id, []byte("one line\n")); err != nil {
		t.Fatalf("WriteStream: %v", err)
	}
	for i, w := range []*StreamWatch{first, second} {
		if got := waitChunk(t, w.Updates(), 2*time.Second); got.Data != "one line\n" {
			t.Errorf("watcher %d got %+v, want the written line", i, got)
		}
	}

	// One watcher letting go is not the end of the stream; the last one is.
	second.Close()
	if err := f.WriteStream(id, []byte("still here\n")); err != nil {
		t.Fatalf("WriteStream after one watcher left: %v", err)
	}
	if got := waitChunk(t, first.Updates(), 2*time.Second); got.Data != "still here\n" {
		t.Errorf("remaining watcher got %+v, want the second line", got)
	}

	first.Close()
	select {
	case <-first.Ended():
	case <-time.After(2 * time.Second):
		t.Fatal("the stream did not end when its last watcher went away")
	}
	if err := f.WriteStream(id, []byte("nobody\n")); !errors.Is(err, ErrStreamEnded) {
		t.Errorf("WriteStream after the last watcher left: %v, want ErrStreamEnded", err)
	}
}

// TestStreamDropsASlowWatcher covers what a stream inherits from the
// subscriber broker: a watcher that stops reading loses chunks rather than
// holding up the host that is writing them.
func TestStreamDropsASlowWatcher(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	id, err := f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	watch, err := f.WatchStream(f.principal("actor"), id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer watch.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < subscriberBuffer*3; i++ {
			if err := f.WriteStream(id, []byte("line\n")); err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WriteStream blocked on a watcher that was not reading")
	}
	if got := drain(watch.Updates()); got != subscriberBuffer {
		t.Errorf("the watcher kept %d chunks, want the buffer's %d", got, subscriberBuffer)
	}
}

// TestWatchStreamAcrossOrganizations covers the tenancy rule: a stream in
// another organization is not refused, it is not found, so its existence is
// not disclosed.
func TestWatchStreamAcrossOrganizations(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	id, err := f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	other, err := f.st.AddOrganization(t.Context(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}

	if _, err := f.WatchStream(model.Principal{OrgID: other.ID, Reach: model.ReachAll()}, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want store.ErrNotFound", err)
	}
	if _, err := f.WatchStream(f.principal("actor"), "not-a-stream"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown stream: err = %v, want store.ErrNotFound", err)
	}
}

// TestReceiveStreamPublishesAsItReads covers the agent's end: the request
// body is read and published as it arrives rather than collected first, and
// the call returns as soon as the stream ends so the host's next write fails.
func TestReceiveStreamPublishesAsItReads(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	id, err := f.TailUnitLogs(context.Background(), f.principal("actor"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	watch, err := f.WatchStream(f.principal("actor"), id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}

	body, writer := io.Pipe()
	received := make(chan error, 1)
	go func() { received <- f.ReceiveStream(context.Background(), host, id, body) }()

	if _, err := io.WriteString(writer, "first\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := waitChunk(t, watch.Updates(), 2*time.Second); got.Data != "first\n" {
		t.Fatalf("got %+v, want the first line before the body was closed", got)
	}

	// The last watcher going away ends the stream, which is what has to send
	// ReceiveStream home so the host learns to stop.
	watch.Close()
	select {
	case err := <-received:
		if err != nil {
			t.Fatalf("ReceiveStream: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReceiveStream did not return when the stream ended")
	}
	writer.Close() //nolint:errcheck // the reader is gone either way
}

// TestReceiveStreamRefusesAnotherHostsStream covers the agent door's own
// scoping: a host token may only write to a stream opened for that host.
func TestReceiveStreamRefusesAnotherHostsStream(t *testing.T) {
	f := newFixture(t)
	mine := f.onlineHost(t, "web-1")
	theirs := f.onlineHost(t, "web-2")
	id, err := f.TailUnitLogs(context.Background(), f.principal("actor"), mine, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("tail: %v", err)
	}

	err = f.ReceiveStream(context.Background(), theirs, id, strings.NewReader("not mine\n"))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want store.ErrNotFound", err)
	}
}

// TestStreamEndsWhenNobodyWatches covers the start grace: a stream nothing
// ever attached to ends on its own rather than waiting out the maximum with
// nowhere to send anything.
func TestStreamEndsWhenNobodyWatches(t *testing.T) {
	// Set before the service is built and put back after: New reads it once
	// into the service, so nothing already running is touched by this.
	restore := streamStartGrace
	streamStartGrace = 50 * time.Millisecond
	f := newFixture(t)
	streamStartGrace = restore

	id := f.newStream(f.orgID, "host-1", streamOptions{})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := f.WriteStream(id, []byte("anyone?\n")); errors.Is(err, ErrStreamEnded) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the stream was still open %s after it was created with no watcher", streamStartGrace)
}

// TestDeployStreamOutlivesItsWatchers covers the one difference between the
// two kinds of stream: a build log is produced whether or not anybody is
// watching, so it does not end when the last of them leaves and does not
// need one to begin with.
func TestDeployStreamOutlivesItsWatchers(t *testing.T) {
	f := newFixture(t)
	id := f.newStream(f.orgID, "host-1", streamOptions{deploymentID: "deploy-1"})

	watch, err := f.WatchStream(f.principal("actor"), id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	watch.Close()

	if err := f.WriteStream(id, []byte("still building\n")); err != nil {
		t.Fatalf("WriteStream after the last watcher left: %v, want the stream still open", err)
	}
	if got := f.streamForDeployment("deploy-1"); got != id {
		t.Errorf("streamForDeployment = %q, want %q", got, id)
	}

	f.EndStream(id, "the deploy finished")
	if got := f.streamForDeployment("deploy-1"); got != "" {
		t.Errorf("streamForDeployment after the end = %q, want it forgotten", got)
	}
}

// TestStreamsEndWhenTheHubStops covers what a live stream holds open: its watcher, the host's upload and a terminal's
// input all end, each told why.
func TestStreamsEndWhenTheHubStops(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	id, err := f.TailUnitLogs(ctx, f.principal(""), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	watch, err := f.WatchStream(f.principal(""), id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer watch.Close()
	term := f.openTerminal(t, host, "")
	input, err := f.AttachTerminalInput(host, term.ID)
	if err != nil {
		t.Fatalf("AttachTerminalInput: %v", err)
	}
	defer input.Close()

	body, upload := io.Pipe()
	defer upload.Close()
	uploaded, relayed := make(chan error, 1), make(chan error, 1)
	go func() { uploaded <- f.ReceiveStream(ctx, host, id, body) }()
	go func() { input.Relay(ctx, io.Discard); relayed <- nil }()
	if _, err := upload.Write([]byte("a line\n")); err != nil {
		t.Fatal(err)
	}
	if chunk := waitChunk(t, watch.Updates(), 5*time.Second); chunk.Data != "a line\n" {
		t.Fatalf("the watcher got %+v, want the host's line", chunk)
	}

	f.Stop()
	for name, ended := range map[string]<-chan error{"the host's upload": uploaded, "the terminal's input": relayed} {
		select {
		case err := <-ended:
			if err != nil {
				t.Errorf("%s ended with %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s did not end with the hub", name)
		}
	}
	for {
		chunk := waitChunk(t, watch.Updates(), 5*time.Second)
		if chunk.ID != id {
			continue
		}
		if !chunk.End || chunk.Reason != "the hub is stopping" {
			t.Errorf("the watcher got %+v, want the end and its reason", chunk)
		}
		break
	}
}
