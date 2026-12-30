package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
)

// maxStreamsPerUser caps how many /ui/stream connections one signed-in user
// may hold open at once, in this process's memory: a runaway or forgotten
// tab must not let one user hold an unbounded number of the hub's goroutines
// and file descriptors.
const maxStreamsPerUser = 5

// streamPingInterval is how often an otherwise idle stream sends a comment
// frame, which is what keeps a reverse proxy from deciding a connection that
// has carried no bytes in a while is dead and closing it.
const streamPingInterval = 25 * time.Second

// streamLimiter counts open streams per user. It is deliberately simple —
// an int per user under one mutex — because five is a small number and this
// only ever runs in one hub process.
type streamLimiter struct {
	mu   sync.Mutex
	open map[string]int
}

func newStreamLimiter() *streamLimiter {
	return &streamLimiter{open: make(map[string]int)}
}

// acquire reserves one of userID's slots and reports whether there was one
// to take. release must be called exactly once for every acquire that
// returned true.
func (l *streamLimiter) acquire(userID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[userID] >= maxStreamsPerUser {
		return false
	}
	l.open[userID]++
	return true
}

func (l *streamLimiter) release(userID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open[userID]--
	if l.open[userID] <= 0 {
		delete(l.open, userID)
	}
}

// streamFrame is the "stream" event's data: one piece of a live stream,
// named by the stream's own id so a page showing one tail ignores every
// other. End says the stream is over and Reason says what ended it, which is
// what a page prints at the bottom of the log rather than leaving it looking
// as though nothing more has happened yet.
type streamFrame struct {
	ID     string `json:"id"`
	Data   string `json:"data,omitempty"`
	End    bool   `json:"end,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// sampleFrame is the "sample" event's data: a report was accepted for a
// host, named by its human-readable name so a page's own JavaScript can
// match it against the host it is showing without a second lookup.
type sampleFrame struct {
	Host string    `json:"host"`
	At   time.Time `json:"at"`
}

// handleStream serves GET /ui/stream: a Server-Sent Events feed of the
// viewer's organization, replacing the dashboard's ten-second poll wherever
// JavaScript can reach it. It never ends on its own -- only when the
// visitor's browser closes the connection, which cancels the request
// context, or when the hub itself shuts down.
//
// It sits behind requireViewer exactly like every other /ui/* route, so an
// unauthenticated request already answers 401 before this handler runs.
func (s *server) handleStream(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	userID := viewer.User.ID
	if !s.streams.acquire(userID) {
		http.Error(w, "too many open streams", http.StatusTooManyRequests)
		return
	}
	defer s.streams.release(userID)

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.serverError(w, errors.New("web: response writer does not support flushing"))
		return
	}

	// A page showing a live stream names it here, on the one connection the
	// layout opens, rather than opening a second: this connection is what
	// holds that stream open, so closing the page is what ends it.
	updates, streamID, release, ok := s.subscribeStream(w, r, viewer)
	if !ok {
		return
	}
	defer release()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	if !writeFrame(w, "retry: 5000\n\n") {
		return
	}
	flusher.Flush()

	ping := time.NewTicker(streamPingInterval)
	defer ping.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.svc.Stopping():
			// What is queued goes out first: the end of the stream this feed follows is part of it.
			for {
				select {
				case u := <-updates:
					if !writeUpdate(w, streamID, u) {
						return
					}
				default:
					flusher.Flush()
					return
				}
			}
		case u := <-updates:
			if !writeUpdate(w, streamID, u) {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if !writeFrame(w, "event: ping\ndata: {}\n\n") {
				return
			}
			flusher.Flush()
		}
	}
}

// subscribeStream opens the feed this connection reads: the organization's
// own, and, when the request names a stream, a watch on that stream — which
// is the same feed plus the accounting that keeps the stream alive for as
// long as this connection lasts. It returns the stream this connection asked
// for, "" for none, so what it may be sent is decided once, here. A stream in
// another organization, or one that has already ended, is a 404 like every
// other resource that is not this viewer's to see.
func (s *server) subscribeStream(w http.ResponseWriter, r *http.Request, viewer hub.Viewer) (<-chan hub.Update, string, func(), bool) {
	id := r.URL.Query().Get("stream")
	if id == "" {
		updates, unsubscribe := s.svc.Subscribe(viewer.Current.ID)
		return updates, "", unsubscribe, true
	}
	watch, err := s.svc.WatchStream(viewer.Principal(), id)
	if err != nil {
		notFound(w, "stream")
		return nil, "", nil, false
	}
	return watch.Updates(), id, watch.Close, true
}

// writeUpdate encodes one hub.Update as an SSE frame. Exactly one of its
// fields is set, by construction of everything that publishes one.
//
// streamID is the stream this connection asked for, and a chunk of any other
// is dropped here rather than left for the page to ignore. The feed is the
// whole organization's, so without this every signed-in member with a tab
// open would be sent every byte of somebody else's terminal — which the page
// would not show and the browser would still have received.
func writeUpdate(w io.Writer, streamID string, u hub.Update) bool {
	switch {
	case u.Event != nil:
		return writeSSE(w, "event", u.Event)
	case u.Sample != nil:
		return writeSSE(w, "sample", sampleFrame{Host: u.Sample.HostName, At: u.Sample.At})
	case u.Stream != nil:
		if u.Stream.ID != streamID {
			return true
		}
		return writeSSE(w, "stream", streamFrame{
			ID: u.Stream.ID, Data: u.Stream.Data, End: u.Stream.End, Reason: u.Stream.Reason,
		})
	default:
		return true
	}
}

// writeSSE writes one named event with data JSON-encoded on a single line, as
// the format requires. A JSON encoding failure is not a reason to end the
// stream over one frame; a write failure -- the connection is gone -- is.
func writeSSE(w io.Writer, event string, data any) bool {
	payload, err := json.Marshal(data)
	if err != nil {
		return true
	}
	return writeFrame(w, fmt.Sprintf("event: %s\ndata: %s\n\n", event, payload))
}

func writeFrame(w io.Writer, frame string) bool {
	_, err := io.WriteString(w, frame)
	return err == nil
}
