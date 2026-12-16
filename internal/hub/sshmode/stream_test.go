package sshmode

import (
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/sshmode/sshtest"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestPollerStreamsUnitLogs covers the streaming primitive over SSH: the same
// command, the same stream and the same watcher as an agent's, with the hub
// writing the chunks itself because there is no process on the other end of
// the connection to post them.
func TestPollerStreamsUnitLogs(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{}, nil)
	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	runPoller(t, st, svc)
	host := waitForReport(t, org, added.ID)

	principal := model.Principal{OrgID: host.OrgID, Reach: model.ReachAll()}
	id, err := svc.TailUnitLogs(ctx, principal, host, "nginx.service", hub.LogQuery{Lines: 10})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	watch, err := svc.WatchStream(principal, id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}

	// The fixture's journalctl prints two lines and then, under -f, keeps
	// printing until it is killed -- which is what makes this a follow and
	// not a fetch.
	var got strings.Builder
	deadline := time.After(settle)
	for !strings.Contains(got.String(), "still here") {
		select {
		case u := <-watch.Updates():
			if u.Stream != nil && u.Stream.ID == id && !u.Stream.End {
				got.WriteString(u.Stream.Data)
			}
		case <-deadline:
			t.Fatalf("the follow never reached the watcher; got %q", got.String())
		}
	}
	if !strings.Contains(got.String(), "nginx[1]: ready") {
		t.Errorf("the stream carried %q, want the tail before the follow too", got.String())
	}

	// Letting go ends the stream, and the poller's own tail stops with it
	// rather than following a log nobody is reading.
	watch.Close()
	select {
	case <-watch.Ended():
	case <-time.After(settle):
		t.Fatal("the stream did not end when its last watcher went away")
	}
	if err := svc.WriteStream(id, []byte("nobody\n")); err == nil {
		t.Error("the stream was still open after its last watcher went away")
	}
}

// TestPollerStreamDoesNotHoldTheQueue covers the one thing a follow must not
// do: a tail runs for minutes, and holding this host's single command loop
// for that would stop every restart on it until the last browser tab closed.
func TestPollerStreamDoesNotHoldTheQueue(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{CommandTimeout: settle}, nil)
	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	runPoller(t, st, svc)
	host := waitForReport(t, org, added.ID)

	principal := model.Principal{OrgID: host.OrgID, Reach: model.ReachAll()}
	id, err := svc.TailUnitLogs(ctx, principal, host, "nginx.service", hub.LogQuery{Lines: 10})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	watch, err := svc.WatchStream(principal, id)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer watch.Close()
	// Wait until the follow is actually running, so the restart below is
	// asked for while it holds a session open.
	waitChunk(t, watch, id)

	res, err := svc.RestartUnit(ctx, principal, host, "nginx.service")
	if err != nil {
		t.Fatalf("RestartUnit while a tail was running: %v", err)
	}
	if !res.OK {
		t.Errorf("restart result = %+v, want it to have run", res)
	}
}

// waitChunk blocks until the stream has carried something.
func waitChunk(t *testing.T, watch *hub.StreamWatch, id string) {
	t.Helper()
	deadline := time.After(settle)
	for {
		select {
		case u := <-watch.Updates():
			if u.Stream != nil && u.Stream.ID == id && !u.Stream.End {
				return
			}
		case <-deadline:
			t.Fatal("nothing arrived on the stream")
		}
	}
}
