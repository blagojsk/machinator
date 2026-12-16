package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// StreamOpener opens the sink one command's output is written to while it
// runs. The agent's own is a chunked POST to the hub — outbound, like
// everything else it does — and SSH mode's writes into the hub's own
// broker with no HTTP hop at all; nothing above this interface can tell the
// two apart.
//
// A stream ends from either side: the writer closes it when the work is
// over, and a write fails once the hub has ended it because nobody is
// watching any more.
type StreamOpener interface {
	Open(ctx context.Context, streamID string) (io.WriteCloser, error)
}

// errStreamClosedByHub is what a write returns once the hub has answered the
// stream's own request: the stream is over, and the tail feeding it has
// nowhere left to write.
var errStreamClosedByHub = errors.New("agent: the hub closed the stream")

// streamCloseWait bounds how long closing a stream waits for the hub to
// answer the request that carried it. The answer only decides what a result
// says about how the stream ended, so a hub that is slow to send it delays
// the result rather than the next command.
const streamCloseWait = 10 * time.Second

// streamProbeInterval is how often a follow with nothing to say checks that
// the stream it is writing to is still there. Short enough that a tail of a
// quiet unit does not outlive its reader by long, long enough to be nothing
// on the wire: an empty write carries no chunk at all.
const streamProbeInterval = 5 * time.Second

// hubStreams is the agent's StreamOpener: one chunked POST per stream, on a
// client with no timeout of its own — a tail may run for as long as somebody
// watches it, which is far longer than any other request the agent makes.
type hubStreams struct {
	hub  *hubClient
	http *http.Client
}

// newHubStreams builds the opener over hub's own transport, so a stream
// shares the connection pool every other request uses and differs only in
// having no deadline.
func newHubStreams(hub *hubClient) *hubStreams {
	var transport http.RoundTripper
	if hub.http != nil {
		transport = hub.http.Transport
	}
	return &hubStreams{hub: hub, http: &http.Client{Transport: transport}}
}

// Open starts POST /api/agent/streams/{id} with a body that stays open, and
// returns the writer each line goes into. The request is sent chunked, which
// is what makes every Write reach the hub as it happens rather than when
// some buffer happens to fill.
func (s *hubStreams) Open(ctx context.Context, streamID string) (io.WriteCloser, error) {
	pr, pw := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.hub.base+"/api/agent/streams/"+url.PathEscape(streamID), pr)
	if err != nil {
		pr.Close() //nolint:errcheck // nothing has been written to either end yet
		pw.Close() //nolint:errcheck // the same
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.hub.token)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	// -1 rather than a length nobody can know in advance: it is what makes
	// net/http send the body chunked, and a request body written chunked is
	// flushed a chunk at a time instead of waiting for a full buffer.
	req.ContentLength = -1

	w := &hubStream{pw: pw, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		resp, err := s.http.Do(req)
		if err != nil {
			pw.CloseWithError(fmt.Errorf("agent: stream %s: %w", streamID, err)) //nolint:errcheck // CloseWithError never fails
			return
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, maxStreamResponse)) //nolint:errcheck // the body is an error message at most
		resp.Body.Close()                                                 //nolint:errcheck // nothing is read from it after this
		if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
			pw.CloseWithError(fmt.Errorf("agent: stream %s: status %d", streamID, resp.StatusCode)) //nolint:errcheck // as above
			return
		}
		// The hub answered. Either this writer closed the body a moment ago,
		// in which case the pipe is closed already and this changes nothing,
		// or the hub ended the stream while the tail was still writing --
		// and then the next write is what tells the tail to stop.
		pw.CloseWithError(errStreamClosedByHub) //nolint:errcheck // as above
	}()
	return w, nil
}

// maxStreamResponse bounds how much of the hub's answer to a stream request
// is ever read: it is a status and, at most, one line of JSON saying what
// went wrong.
const maxStreamResponse = 4096

// hubStream is one open stream: the writing half of the request body, and
// the signal that the hub has answered it.
type hubStream struct {
	pw   *io.PipeWriter
	done chan struct{}
}

// Write sends p to the hub as one chunk. It fails, once and from then on,
// as soon as the hub has ended the stream.
func (w *hubStream) Write(p []byte) (int, error) { return w.pw.Write(p) }

// Close ends the request body, which is how the hub learns the agent has
// finished, and waits briefly for the answer so that whatever reads the
// stream's result afterwards is not racing it.
func (w *hubStream) Close() error {
	w.pw.Close() //nolint:errcheck // closing a pipe writer twice reports that it was; there is nothing to act on
	timer := time.NewTimer(streamCloseWait)
	defer timer.Stop()
	select {
	case <-w.done:
	case <-timer.C:
	}
	return nil
}

// stopOnError is what a follow writes through: it counts the bytes, and on
// the first failed write it cancels the context the follow runs under.
// `journalctl -f` has no other way of learning that the destination is gone
// — it would otherwise go on producing lines with nowhere to put them for as
// long as the command's own timeout allows.
type stopOnError struct {
	w    io.Writer
	stop context.CancelFunc

	mu  sync.Mutex
	n   int64
	err error
}

func (s *stopOnError) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	s.mu.Lock()
	s.n += int64(n)
	if err != nil && s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
	if err != nil {
		s.stop()
	}
	return n, err
}

// sent returns how much reached the stream and the write failure that ended
// it, if one did.
func (s *stopOnError) sent() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n, s.err
}

// probeStream writes nothing to w every streamProbeInterval until done is
// closed. The write itself is what matters: it fails once the hub has ended
// the stream, and stopOnError turns that into the end of the follow.
func probeStream(done <-chan struct{}, w io.Writer) {
	ticker := time.NewTicker(streamProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if _, err := w.Write(nil); err != nil {
				return
			}
		}
	}
}

// runStream opens the command's stream, follows into it, and returns the one
// line a streaming command's result carries: how much was sent and why it
// stopped. Every command produces exactly one result, a stream included —
// it just produces it when the stream is over.
func runStream(ctx context.Context, streams StreamOpener, streamID string,
	tail func(ctx context.Context, w io.Writer) error) (string, error) {
	if streams == nil {
		return "", errors.New("streaming is not available on this agent")
	}
	if streamID == "" {
		return "", errors.New("no stream in the command")
	}
	sink, err := streams.Open(ctx, streamID)
	if err != nil {
		return "", err
	}
	defer sink.Close() //nolint:errcheck // Close only waits for the hub's answer; it has nothing of its own to fail at

	tctx, stop := context.WithCancel(ctx)
	defer stop()
	w := &stopOnError{w: sink, stop: stop}

	// A tail learns the stream is over from a failed write, and a quiet unit
	// gives it nothing to fail on: it would follow a log nobody is reading
	// until it finally had a line to send. So it writes nothing, regularly,
	// which the hub answers exactly as it answers a line.
	probing := make(chan struct{})
	defer close(probing)
	go probeStream(probing, w)

	tailErr := tail(tctx, w)

	sent, writeErr := w.sent()
	switch {
	case writeErr != nil:
		return fmt.Sprintf("streamed %d bytes; the hub closed the stream", sent), nil
	case ctx.Err() != nil:
		return fmt.Sprintf("streamed %d bytes; the agent stopped", sent), nil
	case tailErr != nil:
		return fmt.Sprintf("streamed %d bytes", sent), tailErr
	}
	return fmt.Sprintf("streamed %d bytes; the tail ended", sent), nil
}
