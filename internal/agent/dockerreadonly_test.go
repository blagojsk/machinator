package agent

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

// readOnlyDocker narrows the real collector's two log methods as internal/cli does.
type readOnlyDocker struct{ *collect.Docker }

func (d readOnlyDocker) Logs(ctx context.Context, name string, lines int, since, match string) (string, error) {
	return d.Docker.Logs(ctx, name, lines, collect.LogOptions{Since: since, Match: match})
}

func (d readOnlyDocker) Tail(ctx context.Context, name string, lines int, since, match string, w io.Writer) error {
	return d.Docker.Tail(ctx, name, lines, collect.LogOptions{Since: since, Match: match}, w)
}

type discardStreams struct{}

func (discardStreams) Open(context.Context, string) (io.WriteCloser, error) {
	return nopCloser{io.Discard}, nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func TestDockerWithoutTheProxyHeader(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	var header atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		if header.Load() {
			w.Header().Set(collect.ProxyHeader, collect.ProxyHeaderValue)
		}
		_, _ = io.WriteString(w, "[]")
	}))
	defer srv.Close()
	var log bytes.Buffer
	docker := collect.NewDocker(func(ctx context.Context) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", strings.TrimPrefix(srv.URL, "http://"))
	}).RequireReadOnlyProxy("/run/the.sock", slog.New(slog.NewTextHandler(&log, nil)))
	c := Collectors{Host: fakeHost{}, Docker: readOnlyDocker{docker}, Streams: discardStreams{}, MonitorOnly: true}

	for i := range 3 {
		rep := BuildReport(context.Background(), "v", c, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if rep.Docker || len(rep.Containers) != 0 {
			t.Fatalf("report %d: docker = %v, %d containers", i, rep.Docker, len(rep.Containers))
		}
	}
	for _, kind := range []model.CommandKind{model.ContainerLogs, model.StreamContainerLogs} {
		t.Run(string(kind), func(t *testing.T) {
			res := Execute(context.Background(), c, model.Command{ID: "1", Kind: kind, Target: "web", StreamID: "s"}, nil)
			if res.OK || res.Error != "docker not available" {
				t.Errorf("result = %+v", res)
			}
		})
	}
	mu.Lock()
	if len(seen) == 0 || slices.ContainsFunc(seen, func(p string) bool { return p != "/_ping" }) {
		t.Errorf("the socket was sent %q, want pings alone", seen)
	}
	mu.Unlock()
	warnings := func(want int) {
		t.Helper()
		got := strings.Count(log.String(), "level=WARN")
		if got != want || strings.Count(log.String(), "socket=/run/the.sock") != want {
			t.Errorf("%d warnings, want %d naming the socket:\n%s", got, want, log.String())
		}
	}
	warnings(1)

	header.Store(true)
	for range 2 {
		rep := BuildReport(context.Background(), "v", c, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if !rep.Docker {
			t.Fatal("docker = false with the header back")
		}
		warnings(2)
	}
}
