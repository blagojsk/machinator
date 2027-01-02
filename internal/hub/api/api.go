// Package api is the hub's HTTP surface: every endpoint in the api spec's
// table, thin over [hub.Service]. A handler parses its request, calls the
// service, and encodes the result — nothing here holds state of its own or
// makes a decision Service has not already made.
package api

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
)

// HookPath and GitHubHookPath are where the deploy webhooks of 1.0.0 were. Nothing answers there any more.
const (
	HookPath       = "/api/hooks/"
	GitHubHookPath = HookPath + "github/"
)

// api is the receiver every handler and middleware hangs off. mux does the
// routing; everything else is what a handler needs to answer a request.
type api struct {
	svc     *hub.Service
	version string
	log     *slog.Logger
	mux     *http.ServeMux
}

// New returns the hub's HTTP API. It registers full paths ("/api/...") on its
// own mux, so the caller mounts it with mux.Handle("/api/", h) rather than
// http.StripPrefix — the paths registered here are already the ones a client
// requests.
//
// A nil logger discards everything, which is what a caller that does not want
// the request log gets by asking for nothing.
func New(svc *hub.Service, version string, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	a := &api{svc: svc, version: version, log: logger, mux: http.NewServeMux()}
	a.routes()
	return withLogging(logger, withRecover(logger, a))
}

// routes registers the mux from table: one HandleFunc per entry, wrapped by
// wrap according to the door it names. table is the one place a path is
// spelled; openAPIDocument reads the same rows to describe it.
func (a *api) routes() {
	for _, ep := range a.table() {
		a.mux.HandleFunc(ep.Method+" "+ep.Pattern, a.wrap(ep))
	}
}

// ServeHTTP dispatches through mux, answering with the same {"error": ...}
// JSON shape as every handler even when the path is unknown or the method is
// wrong. mux.Handler is asked first, off to the side: for those two cases it
// already returns the standard library's own NotFoundHandler or its automatic
// method-not-allowed handler, correct about which one applies and wrong only
// about the body's shape for an API that promises JSON everywhere.
func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h, pattern := a.mux.Handler(r); pattern == "" {
		fb := &fallbackWriter{}
		h.ServeHTTP(fb, r)
		if allow := fb.Header().Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		writeError(w, fb.status, strings.ToLower(http.StatusText(fb.status)))
		return
	}
	a.mux.ServeHTTP(w, r)
}

// fallbackWriter stands in for the real ResponseWriter just long enough to
// learn what mux's built-in handler decided — a status and, for a wrong
// method, the Allow header — without letting its plain-text body reach the
// client.
type fallbackWriter struct {
	header http.Header
	status int
}

func (f *fallbackWriter) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}

func (f *fallbackWriter) Write(p []byte) (int, error) { return len(p), nil }

func (f *fallbackWriter) WriteHeader(status int) { f.status = status }

// statusWriter records the status code a handler answered with, which is all
// the logging middleware needs and the one thing http.ResponseWriter does not
// expose once WriteHeader has been called.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Unwrap is what lets http.ResponseController reach the writer underneath.
// The streaming endpoints flush every frame as they write it, and a wrapper
// that hid the flusher would turn a live stream into one long buffered
// response delivered at the end.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// withLogging logs every request once it has been answered: method, path,
// status and how long it took. Debug rather than Info, because a hub polled
// every few seconds by a fleet of agents would otherwise write more log than
// anything else it does.
func withLogging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Debug("api: request", "method", r.Method, "path", r.URL.Path,
			"status", sw.status, "duration", time.Since(start))
	})
}

// withRecover turns a panicking handler into a 500 instead of a connection the
// client sees only as closed, and logs the panic at Error so it is never
// mistaken for one of the ordinary error responses a handler writes on
// purpose.
func withRecover(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Error("api: panic", "error", rec, "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
