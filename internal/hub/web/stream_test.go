package web

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// openStream opens GET /ui/stream against srv with the given cookies. The
// caller must close the returned response's body. A real server is needed
// here, not httptest.ResponseRecorder: the handler streams for as long as the
// connection stays open, which a ResponseRecorder has no notion of.
func openStream(t *testing.T, ctx context.Context, client *http.Client, url string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	return resp
}

// readFrame reads one SSE frame -- the lines up to and including the blank
// line that ends it -- and returns its event name (empty for the server's
// initial "retry:" preamble, which names none) and its data line.
func readFrame(t *testing.T, r *bufio.Reader) (event, data string) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE frame: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return event, data
		}
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

// readNamedFrame reads frames until one names an event, skipping the
// preamble -- the frame a test that triggered a single Emit is waiting for.
func readNamedFrame(t *testing.T, r *bufio.Reader) (event, data string) {
	t.Helper()
	for {
		event, data = readFrame(t, r)
		if event != "" {
			return event, data
		}
	}
}

// readUntilEvent reads frames until one is named want, ignoring the preamble
// and any other frame in between -- an Ingest against a host that already
// carries a failed unit or an exited container also emits the diff's own
// events, and this is the frame a test asserting on the sample notice
// actually cares about.
func readUntilEvent(t *testing.T, r *bufio.Reader, want string) string {
	t.Helper()
	for {
		event, data := readFrame(t, r)
		if event == want {
			return data
		}
	}
}

// TestStreamDeliversEventInViewerOrganization covers the broker's main job:
// an Emit in the viewer's own organization reaches an open stream as an
// "event" frame carrying the event's JSON.
func TestStreamDeliversEventInViewerOrganization(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	session := f.signIn(t, f.owner)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := openStream(t, ctx, srv.Client(), srv.URL+"/ui/stream", session)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/stream = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	if err := f.svc.Emit(context.Background(), f.orgID, model.Event{
		Kind: "sse_test_event", Message: "hello from the test", Severity: model.Info,
	}); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	event, data := readNamedFrame(t, bufio.NewReader(resp.Body))
	if event != "event" {
		t.Fatalf("event = %q, want %q; data: %s", event, "event", data)
	}
	if !strings.Contains(data, "sse_test_event") {
		t.Errorf("event frame does not carry the event's kind: %s", data)
	}
}

// TestStreamScopedToOrganization covers the tenancy boundary on the stream
// itself: an event emitted into another organization never reaches a
// viewer's own connection.
func TestStreamScopedToOrganization(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	session := f.signIn(t, f.owner)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	resp := openStream(t, ctx, srv.Client(), srv.URL+"/ui/stream", session)
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	readFrame(t, r) // the "retry:" preamble

	if err := f.svc.Emit(context.Background(), f.otherOrgID, model.Event{
		Kind: "other_org_event", Message: "must not cross", Severity: model.Info,
	}); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	if line, err := r.ReadString('\n'); err == nil {
		t.Fatalf("the stream carried something from another organization: %q", line)
	}
}

// TestStreamDeliversSampleOnIngest covers the other half of the broker: a
// report accepted for a host in the viewer's organization arrives as a
// "sample" frame naming that host.
func TestStreamDeliversSampleOnIngest(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	session := f.signIn(t, f.owner)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := openStream(t, ctx, srv.Client(), srv.URL+"/ui/stream", session)
	defer resp.Body.Close()

	host, err := f.org.HostByName(context.Background(), f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if _, err := f.svc.Ingest(context.Background(), host, model.Report{
		Host:   model.HostInfo{Hostname: f.hostName},
		Sample: model.Sample{CPUPercent: 5},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	data := readUntilEvent(t, bufio.NewReader(resp.Body), "sample")
	if !strings.Contains(data, f.hostName) {
		t.Errorf("sample frame does not name the host: %s", data)
	}
}

// TestStreamPerUserLimit covers the cap of five open streams per user: the
// sixth answers 429 while the first five are still open.
func TestStreamPerUserLimit(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	session := f.signIn(t, f.owner)
	client := srv.Client()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var resps []*http.Response
	defer func() {
		for _, resp := range resps {
			resp.Body.Close()
		}
	}()
	for i := 0; i < maxStreamsPerUser; i++ {
		resp := openStream(t, ctx, client, srv.URL+"/ui/stream", session)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d = %d, want %d", i, resp.StatusCode, http.StatusOK)
		}
		resps = append(resps, resp)
	}

	sixth := openStream(t, ctx, client, srv.URL+"/ui/stream", session)
	defer sixth.Body.Close()
	if sixth.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("the 6th stream = %d, want %d", sixth.StatusCode, http.StatusTooManyRequests)
	}
}

// TestStreamIgnoresWorkNotices covers the one kind of update the page has no
// frame for: a work notice is for the MCP endpoint's progress, and nothing
// about it is written to the connection.
func TestStreamIgnoresWorkNotices(t *testing.T) {
	kinds := []string{
		hub.WorkDeployment, hub.WorkBackup, hub.WorkRestore, hub.WorkDatabase, hub.WorkCloudServer, hub.WorkRunbookRun,
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			var buf bytes.Buffer
			ok := writeUpdate(&buf, "", hub.Update{Work: &hub.WorkNotice{Kind: kind, ID: "abc", State: "running"}})
			if !ok {
				t.Error("writeUpdate ended the stream on a work notice")
			}
			if buf.Len() != 0 {
				t.Errorf("a work notice wrote %q to the stream", buf.String())
			}
		})
	}
}

// TestStreamEndsWhenTheHubStops covers an open dashboard tab: a feed that only waits and one that follows a tail both
// end with the hub, the second after it was told why its stream ended.
func TestStreamEndsWhenTheHubStops(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	session := f.signIn(t, f.owner)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rec := f.get(t, "/hosts/"+f.hostName+"/units/api.service/tail", session)
	_, rest, found := strings.Cut(rec.Body.String(), `/ui/stream?stream=`)
	if !found {
		t.Fatalf("the tail page names no stream:\n%s", rec.Body)
	}
	id, _, _ := strings.Cut(rest, `"`)

	type ending struct {
		body string
		err  error
	}
	follow := func(url string) <-chan ending {
		resp := openStream(t, ctx, srv.Client(), url, session)
		ended := make(chan ending, 1)
		go func() {
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			ended <- ending{string(body), err}
		}()
		return ended
	}
	tests := []struct {
		name  string
		ended <-chan ending
		want  string
	}{
		{"a feed that names no stream", follow(srv.URL + "/ui/stream"), "retry:"},
		{"a feed that follows a tail", follow(srv.URL + "/ui/stream?stream=" + id), "the hub is stopping"},
	}

	f.svc.Stop()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			select {
			case got := <-tt.ended:
				if got.err != nil {
					t.Errorf("the feed ended with %v, want a clean end", got.err)
				}
				if !strings.Contains(got.body, tt.want) {
					t.Errorf("the feed said %q, want %q in it", got.body, tt.want)
				}
			case <-time.After(5 * time.Second):
				t.Error("the feed did not end with the hub")
			}
		})
	}
}

// TestStreamFramesStayOnTheirOwnConnection covers what the organization's feed
// carries to whom. Every chunk is published to the whole organization, and a
// page without a stream of its own -- every other page anybody has open -- must
// be sent none of them: without this filter a viewer, who may not read every
// container's log, would receive every line of somebody else's tail.
func TestStreamFramesStayOnTheirOwnConnection(t *testing.T) {
	tests := []struct {
		name     string
		streamID string
		update   hub.Update
		want     bool
	}{
		{
			name: "this connection's own stream", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s1", Data: "a line"}}, want: true,
		},
		{
			name: "somebody else's stream", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", Data: "a line"}}, want: false,
		},
		{
			name:   "a connection watching nothing",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", Data: "a line"}}, want: false,
		},
		{
			name: "somebody else's end frame", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", End: true, Reason: "idle"}}, want: false,
		},
		{
			name: "an event, which every connection gets", streamID: "s1",
			update: hub.Update{Event: &model.Event{Kind: model.EventHostOffline}}, want: true,
		},
		{
			name: "a sample notice, the same", streamID: "s1",
			update: hub.Update{Sample: &hub.SampleNotice{HostName: "web-1"}}, want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			if !writeUpdate(&out, tt.streamID, tt.update) {
				t.Fatal("writeUpdate reported the connection was gone")
			}
			if got := out.Len() > 0; got != tt.want {
				t.Errorf("wrote %q, want written = %v", out.String(), tt.want)
			}
		})
	}
}
