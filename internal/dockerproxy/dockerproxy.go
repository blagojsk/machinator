// Package dockerproxy is the read-only part of the Docker API a watched host's agent reads through: the listener
// systemd passes, the table of what is forwarded and the refusal of everything else. The request to Docker itself
// is internal/collect's.
package dockerproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/collect"
)

// ErrNoSocket is what Listener answers when systemd passed anything but one Unix stream socket to this process.
var ErrNoSocket = errors.New("docker-proxy needs one unix socket from systemd")

// Upstream sends one GET to Docker.
type Upstream func(ctx context.Context, path, query string) (*http.Response, error)

const (
	ref     = `[A-Za-z0-9][A-Za-z0-9_.-]*`
	refused = `{"message":"refused by machinator docker-proxy: read-only"}`
)

// row is one request the proxy forwards. cut rewrites a successful answer; a row without it is passed on as it
// arrives.
type row struct {
	path *regexp.Regexp
	keys []string
	cut  func([]byte) ([]byte, error)
	// required is a query key that must be present with the value "false".
	required string
	ping     bool
}

var table = []row{
	{path: regexp.MustCompile(`^/_ping$`), ping: true},
	{path: regexp.MustCompile(`^/containers/json$`), keys: []string{"all"}, cut: collect.CutContainerList},
	{path: regexp.MustCompile(`^/containers/` + ref + `/json$`), cut: collect.CutInspect},
	{path: regexp.MustCompile(`^/containers/` + ref + `/stats$`), keys: []string{"stream", "one-shot"},
		required: "stream"},
	{path: regexp.MustCompile(`^/containers/` + ref + `/logs$`),
		keys: []string{"stdout", "stderr", "tail", "since", "follow"}},
}

// Listener returns the one socket systemd passed, from the LISTEN_PID and LISTEN_FDS it set; open is asked for the
// file only once both name this process and one socket.
func Listener(listenPID, listenFDs string, pid int, open func() *os.File) (net.Listener, error) {
	if listenFDs != "1" || listenPID != strconv.Itoa(pid) {
		return nil, ErrNoSocket
	}
	file := open()
	defer file.Close() //nolint:errcheck // the listener holds a duplicate of its own
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, ErrNoSocket
	}
	if listener.Addr().Network() != "unix" {
		listener.Close() //nolint:errcheck // it was never used
		return nil, ErrNoSocket
	}
	return listener, nil
}

// Serve answers on listener until ctx is done. No write has a deadline, since a followed log never ends.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler, logger *slog.Logger) error {
	server := &http.Server{
		Handler:                      handler,
		ReadHeaderTimeout:            10 * time.Second,
		IdleTimeout:                  2 * time.Minute,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	stop := context.AfterFunc(ctx, func() { server.Close() }) //nolint:errcheck // the process is ending
	defer stop()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("docker-proxy: serve: %w", err)
	}
	return nil
}

// Handler forwards the requests of the table to upstream and answers 403 to every other.
func Handler(upstream Upstream, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		found, query, ok := match(r, path)
		if !ok {
			logger.Warn("docker-proxy: refused", "method", r.Method, "path", path)
			answer(w, http.StatusForbidden, []byte(refused))
			return
		}
		if found.ping {
			w.Header().Set(collect.ProxyHeader, collect.ProxyHeaderValue)
		}
		resp, err := upstream(r.Context(), path, query)
		if err != nil {
			logger.Warn("docker-proxy: Docker did not answer", "path", path, "error", err)
			answer(w, http.StatusBadGateway, []byte(`{"message":"docker did not answer"}`))
			return
		}
		defer resp.Body.Close() //nolint:errcheck // read as far as it is wanted
		if found.cut != nil {
			cutAnswer(w, resp, found.cut, path, logger)
			return
		}
		pass(w, resp)
	})
}

// match finds r's row and returns the query to forward, encoded again so Docker parses what was checked.
func match(r *http.Request, path string) (row, string, bool) {
	if _, upgrade := r.Header["Upgrade"]; upgrade || r.Method != http.MethodGet {
		return row{}, "", false
	}
	i := slices.IndexFunc(table, func(t row) bool { return t.path.MatchString(path) })
	if i < 0 {
		return row{}, "", false
	}
	found := table[i]
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return row{}, "", false
	}
	for key, values := range query {
		if len(values) != 1 || !slices.Contains(found.keys, key) {
			return row{}, "", false
		}
	}
	if found.required != "" && query.Get(found.required) != "false" {
		return row{}, "", false
	}
	return found, query.Encode(), true
}

// cutAnswer sends on what cut leaves of a successful answer. Docker's own error text is not passed: it is none of
// the fields the collector reads.
func cutAnswer(w http.ResponseWriter, resp *http.Response, cut func([]byte) ([]byte, error), path string,
	logger *slog.Logger) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		answer(w, resp.StatusCode, fmt.Appendf(nil, `{"message":"docker answered %d"}`, resp.StatusCode))
		return
	}
	body, err := io.ReadAll(resp.Body)
	if err == nil {
		body, err = cut(body)
	}
	if err != nil {
		// Not the error itself: a decoding error can quote what it failed on.
		logger.Warn("docker-proxy: Docker's answer could not be read", "path", path)
		answer(w, http.StatusBadGateway, []byte(`{"message":"docker's answer could not be read"}`))
		return
	}
	answer(w, resp.StatusCode, body)
}

func answer(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body) //nolint:errcheck // the caller has gone; there is nobody to tell
}

// pass copies an answer as it arrives, flushing each read so a followed log is not held back.
func pass(w http.ResponseWriter, resp *http.Response) {
	if kind := resp.Header.Get("Content-Type"); kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	w.WriteHeader(resp.StatusCode)
	flusher := http.NewResponseController(w)
	flusher.Flush() //nolint:errcheck // a followed log may have nothing to say yet
	buffer := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buffer)
		if n > 0 {
			if _, werr := w.Write(buffer[:n]); werr != nil {
				return
			}
			flusher.Flush() //nolint:errcheck // the next write reports a caller that has gone
		}
		switch {
		case errors.Is(err, io.EOF):
			return
		case err != nil:
			// Ending the handler normally would mark a cut answer as whole.
			panic(http.ErrAbortHandler)
		}
	}
}
