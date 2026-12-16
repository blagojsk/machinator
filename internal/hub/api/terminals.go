package api

import (
	"io"
	"net/http"
)

// agentTerminalInput handles GET /api/agent/terminals/{id}/input: the host's
// own end of a terminal's keystrokes, a response body the hub writes them into
// for as long as the session lasts. It is the second half of what a terminal
// is made of — the first is the stream carrying the output — and both are
// requests the agent opens, so a shell on a host still needs no inbound port.
//
// There is no route here for a person: a terminal is opened from the dashboard
// and typed into through /ui/*, because Service refuses one to a token
// outright. This endpoint authenticates a host, never a token, like every
// other /api/agent/* route.
func (a *api) agentTerminalInput(w http.ResponseWriter, r *http.Request) {
	input, err := a.svc.AttachTerminalInput(hostFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	defer input.Close()

	// The connection is closed with the response, for the reason a stream's is:
	// the hub ending the session has to reach a host that is not reading
	// anything else, and a connection carrying a terminal was never worth
	// keeping.
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	// ResponseController rather than a type assertion, since the logging
	// middleware wraps every ResponseWriter. The first flush is what lets the
	// agent's own request return: the headers would otherwise wait for a
	// keystroke, and the shell cannot start until the input channel is open.
	rc := http.NewResponseController(w)
	rc.Flush() //nolint:errcheck // a writer that cannot flush still delivers, just later
	// Flushed on every write after that: a keystroke held in a buffer is a
	// keystroke the shell has not seen.
	input.Relay(r.Context(), &flushingWriter{w: w, rc: rc})
}

// flushingWriter pushes every write out to the client as it is made. A
// terminal's input is a few bytes at a time and there is nothing else coming
// to fill a buffer.
type flushingWriter struct {
	w  io.Writer
	rc *http.ResponseController
}

func (f *flushingWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil {
		return n, err
	}
	return n, f.rc.Flush()
}
