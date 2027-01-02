package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// streamResponse is what starting a tail answers with: where to watch it.
// The lines themselves never come back on the request that asked for them —
// a tail is not something a request waits for.
type streamResponse struct {
	StreamID string `json:"stream_id"`
}

// tailRequest is the body both tail endpoints take, and every field of it is
// optional: an empty body follows the whole of what arrives from now on,
// after the default tail of what is already there.
type tailRequest struct {
	Since string `json:"since"`
	Match string `json:"match"`
	Lines int    `json:"lines"`
}

// streamPingInterval is how often an idle Server-Sent Events response sends
// a frame of its own, so a reverse proxy in front of the hub does not decide
// a connection that has carried nothing for a while is dead. A tail of a
// quiet unit is exactly that kind of connection.
const streamPingInterval = 25 * time.Second

// tailUnitLogs handles POST /api/hosts/{host}/units/{unit}/tail: it starts
// the follow and answers 202 with the stream to watch it on.
func (a *api) tailUnitLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := tailQuery(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	id, err := a.svc.TailUnitLogs(r.Context(), principalFrom(r.Context()), host, r.PathValue("unit"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, streamResponse{StreamID: id})
}

// tailContainerLogs handles
// POST /api/hosts/{host}/containers/{container}/tail.
func (a *api) tailContainerLogs(w http.ResponseWriter, r *http.Request) {
	host, ok := a.resolveHost(w, r)
	if !ok {
		return
	}
	q, err := tailQuery(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	id, err := a.svc.TailContainerLogs(r.Context(), principalFrom(r.Context()), host, r.PathValue("container"), q)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, streamResponse{StreamID: id})
}

// tailQuery reads a tail's optional body. An absent body is the zero value
// and not an error: every field it could carry has a default.
func tailQuery(w http.ResponseWriter, r *http.Request) (hub.LogQuery, error) {
	var body tailRequest
	if err := decodeJSON(w, r, &body); err != nil && !errors.Is(err, io.EOF) {
		return hub.LogQuery{}, err
	}
	return hub.LogQuery{Lines: body.Lines, Since: body.Since, Match: body.Match}, nil
}

// streamEvents handles GET /api/streams/{id}: the lines of a live stream, as
// Server-Sent Events, until the stream ends. It is the one endpoint whose
// response is not JSON — every `data:` frame carries the raw text the host
// produced, and a final `event: end` frame says what ended it.
//
// The connection is what keeps the stream alive: closing it is how a client
// says it is done, and the stream ends with the last one to do so.
func (a *api) streamEvents(w http.ResponseWriter, r *http.Request) {
	watch, err := a.svc.WatchStream(principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	defer watch.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	// ResponseController rather than a type assertion on w: the API's own
	// logging middleware wraps every ResponseWriter, and unwrapping it is
	// what a controller does and an assertion does not.
	rc := http.NewResponseController(w)
	rc.Flush() //nolint:errcheck // a writer that cannot flush still delivers, just later; the frames below say whether the client is still there

	ping := time.NewTicker(streamPingInterval)
	defer ping.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-watch.Ended():
			// The end arrives twice -- as this channel, and as the last
			// chunk on the feed -- and the select may take the channel while
			// chunks are still queued behind it. What is already there is
			// written first: the last thing a host said before a stream
			// ended is exactly the part worth reading.
			endStream(w, rc, watch)
			return
		case u := <-watch.Updates():
			if u.Stream == nil || u.Stream.ID != watch.ID() {
				continue
			}
			if u.Stream.End {
				writeSSE(w, "end", u.Stream.Reason) //nolint:errcheck // as above
				rc.Flush()                          //nolint:errcheck // as above
				return
			}
			if err := writeSSE(w, "", u.Stream.Data); err != nil {
				return // the client is gone; its watch is released on the way out
			}
			rc.Flush() //nolint:errcheck // as above
		case <-ping.C:
			if err := writeSSE(w, "ping", ""); err != nil {
				return
			}
			rc.Flush() //nolint:errcheck // as above
		}
	}
}

// endStream writes whatever is already queued for this stream, then the one
// end frame that closes it.
func endStream(w io.Writer, rc *http.ResponseController, watch *hub.StreamWatch) {
	reason := "the stream ended"
	for {
		select {
		case u := <-watch.Updates():
			if u.Stream == nil || u.Stream.ID != watch.ID() {
				continue
			}
			if u.Stream.End {
				reason = u.Stream.Reason
				continue
			}
			if writeSSE(w, "", u.Stream.Data) != nil {
				return
			}
			rc.Flush() //nolint:errcheck // the frames themselves say whether the client is still there
		default:
			writeSSE(w, "end", reason) //nolint:errcheck // the connection is being closed either way
			rc.Flush()                 //nolint:errcheck // as above
			return
		}
	}
}

// writeSSE writes one Server-Sent Events frame. event is the frame's name,
// or "" for the default one a client reads as a plain message; data is the
// text, JSON-encoded so that a log line containing a newline stays one frame
// rather than becoming two.
func writeSSE(w io.Writer, event, data string) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return nil // a string always encodes; there is nothing here to fail on
	}
	frame := fmt.Sprintf("data: %s\n\n", payload)
	if event != "" {
		frame = fmt.Sprintf("event: %s\n%s", event, frame)
	}
	_, err = io.WriteString(w, frame)
	return err
}

// agentStream handles POST /api/agent/streams/{id}: the host's own end of a
// stream, a chunked request body it writes lines into for as long as the
// stream lasts. The response is what ends it from this side — the host's
// next write fails, and the tail producing it stops.
func (a *api) agentStream(w http.ResponseWriter, r *http.Request) {
	// The connection is closed with the response, always. A stream this hub
	// ended is answered while the host is still writing into the request
	// body, and net/http's own client holds an early response back until
	// that body is finished -- so the answer alone would not reach the host.
	// Closing does: its next write fails, which is exactly the signal the
	// tail stops on. A stream is long-lived and rare, so a connection there
	// was never worth keeping anyway.
	w.Header().Set("Connection", "close")
	err := a.svc.ReceiveStream(r.Context(), hostFrom(r.Context()), r.PathValue("id"), r.Body)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
