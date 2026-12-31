package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// startTail asks the API to follow something and returns the stream id it
// answered with, failing the test on anything but the 202 it promises.
func (h *testHub) startTail(t *testing.T, path string, payload any) string {
	t.Helper()
	resp := h.do(http.MethodPost, path, h.readToken, payload)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST %s: status = %d, body = %s", path, resp.StatusCode, body(t, resp))
	}
	out := decode[struct {
		StreamID string `json:"stream_id"`
	}](t, resp)
	if out.StreamID == "" {
		t.Fatalf("POST %s: no stream_id in the answer", path)
	}
	return out.StreamID
}

// watchStream opens GET /api/streams/{id} and returns a reader over its
// frames together with the func that closes it. The request is not made with
// testHub.do: this response never ends on its own, so it has to be read while
// it is open rather than after it.
func (h *testHub) watchStream(t *testing.T, id, bearer string) (*bufio.Reader, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.server.URL+"/api/streams/"+id, nil)
	if err != nil {
		cancel()
		t.Fatalf("NewRequest: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/streams/%s: %v", id, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		cancel()
		t.Fatalf("GET /api/streams/%s: status = %d", id, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		defer resp.Body.Close()
		cancel()
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	return bufio.NewReader(resp.Body), func() {
		cancel()
		resp.Body.Close() //nolint:errcheck // the request is already cancelled
	}
}

// readFrame reads one non-empty Server-Sent Events frame, returning its event
// name (empty for the default one) and its data line.
func readFrame(t *testing.T, r *bufio.Reader) (event, data string) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			return event, strings.TrimPrefix(line, "data: ")
		}
	}
}

// TestStreamRelaysWhatTheHostWrites is the whole primitive over HTTP: a tail
// is started, a host posts lines into the stream it named, and the API's
// Server-Sent Events route relays each one and then says the stream ended.
func TestStreamRelaysWhatTheHostWrites(t *testing.T) {
	h := newTestHub(t)
	h.report(t) // the host must be online before a tail is accepted

	id := h.startTail(t, "/api/hosts/web-1/units/nginx.service/tail", map[string]any{"lines": 10})

	frames, closeStream := h.watchStream(t, id, h.readToken)
	defer closeStream()

	// The host's own end: a request body that stays open while it writes.
	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/agent/streams/"+id, pr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.hostSecret)
	req.ContentLength = -1
	posted := make(chan *http.Response, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("POST /api/agent/streams/%s: %v", id, err)
			posted <- nil
			return
		}
		posted <- resp
	}()

	if _, err := io.WriteString(pw, "the first line\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if event, data := readFrame(t, frames); event != "" || data != `"the first line\n"` {
		t.Fatalf("frame = %q/%s, want the line as the default event", event, data)
	}
	if _, err := io.WriteString(pw, "the second line\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, data := readFrame(t, frames); data != `"the second line\n"` {
		t.Fatalf("second frame = %s, want the second line", data)
	}

	// The host finishing is one of the ways a stream ends, and the watcher
	// is told so rather than left holding an idle connection.
	pw.Close() //nolint:errcheck // the reader is the request body, closed with it
	if event, _ := readFrame(t, frames); event != "end" {
		t.Fatalf("last frame event = %q, want end", event)
	}
	select {
	case resp := <-posted:
		if resp != nil {
			resp.Body.Close() //nolint:errcheck // nothing is read from it
			if resp.StatusCode != http.StatusNoContent {
				t.Errorf("the host's request answered %d, want 204", resp.StatusCode)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the host's own request never came back")
	}
}

// TestStreamRouteDoors covers the credential the stream endpoints take: the
// watch needs an API token, the host's end needs a host token, and neither
// tells an unauthenticated caller anything but 401.
func TestStreamRouteDoors(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	id := h.startTail(t, "/api/hosts/web-1/units/nginx.service/tail", nil)

	tests := []struct {
		name   string
		method string
		path   string
		bearer string
		want   int
	}{
		{"the watch with no token at all", http.MethodGet, "/api/streams/" + id, "", http.StatusUnauthorized},
		{"the watch with a host token", http.MethodGet, "/api/streams/" + id, h.hostSecret, http.StatusUnauthorized},
		{"the watch from another organization", http.MethodGet, "/api/streams/" + id, h.bReadToken, http.StatusNotFound},
		{"the watch of a stream that does not exist", http.MethodGet, "/api/streams/beefbeefbeefbeef", h.readToken, http.StatusNotFound},
		{"the host's end with no token", http.MethodPost, "/api/agent/streams/" + id, "", http.StatusUnauthorized},
		{"the host's end with an API token", http.MethodPost, "/api/agent/streams/" + id, h.readToken, http.StatusUnauthorized},
		{"a tail with no token", http.MethodPost, "/api/hosts/web-1/units/nginx.service/tail", "", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer, nil)
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

// TestTailAcrossOrganizations covers the rule every other host path is under:
// a host in another organization is not found, not forbidden.
func TestTailAcrossOrganizations(t *testing.T) {
	h := newTestHub(t)
	resp := h.do(http.MethodPost, "/api/hosts/web-2/units/nginx.service/tail", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

// TestTailOfflineHost covers the answer a host that is not polling gets: the
// same 503 a restart or a log fetch gets, decided before a stream is opened.
func TestTailOfflineHost(t *testing.T) {
	h := newTestHub(t)
	if err := h.org.SetHostOnline(context.Background(), h.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	resp := h.do(http.MethodPost, "/api/hosts/web-1/containers/app/tail", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}

// TestTailBadSince covers the one thing a tail's body can get wrong: a since
// no collector could parse is refused here rather than on the host.
func TestTailBadSince(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	resp := h.do(http.MethodPost, "/api/hosts/web-1/units/nginx.service/tail", h.readToken,
		map[string]any{"since": "the day before yesterday"})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// TestStreamSendsTheHostHomeWhenTheLastWatcherLeaves covers the other end of
// the same connection: closing the watch ends the stream, and the host's own
// open request comes back so its tail stops rather than following a log
// nobody is reading.
func TestStreamSendsTheHostHomeWhenTheLastWatcherLeaves(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	id := h.startTail(t, "/api/hosts/web-1/units/nginx.service/tail", nil)

	frames, closeStream := h.watchStream(t, id, h.readToken)

	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/agent/streams/"+id, pr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.hostSecret)
	req.ContentLength = -1
	posted := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			resp.Body.Close() //nolint:errcheck // nothing is read from it
		}
		posted <- err
	}()

	if _, err := io.WriteString(pw, "still watching\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, data := readFrame(t, frames); data != `"still watching\n"` {
		t.Fatalf("frame = %s, want the line", data)
	}

	closeStream()
	select {
	case err := <-posted:
		if err != nil {
			t.Fatalf("the host's request came back with %v, want the hub's own answer", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the host's request was left open after the last watcher went away")
	}

	// And the writer, which is the tail on a real host, is told the same way.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := io.WriteString(pw, "nobody is listening\n"); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("writing to the stream still succeeded after the hub ended it")
}

// TestStreamEndsWhenTheHubStops covers a client that follows a tail through the API: it is told why, and the response
// ends.
func TestStreamEndsWhenTheHubStops(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	id := h.startTail(t, "/api/hosts/web-1/units/nginx.service/tail", nil)
	r, stop := h.watchStream(t, id, h.readToken)
	defer stop()
	h.svc.Stop()
	for {
		event, data := readFrame(t, r)
		if event == "ping" {
			continue
		}
		if event != "end" || !strings.Contains(data, "the hub is stopping") {
			t.Errorf("frame = %q %q, want the end and its reason", event, data)
		}
		break
	}
	if rest, err := io.ReadAll(r); err != nil || strings.TrimSpace(string(rest)) != "" {
		t.Errorf("after the end came %q, %v; want the response to end", rest, err)
	}
}
