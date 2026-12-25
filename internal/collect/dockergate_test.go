package collect

import (
	"bytes"
	"context"
	"errors"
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

	"github.com/blagojsk/machinator/internal/model"
)

// gateDaemon answers like Docker, and like the proxy while header is set, and records every request.
type gateDaemon struct {
	header atomic.Bool
	mu     sync.Mutex
	seen   []string
}

func (g *gateDaemon) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.seen)
}

func (g *gateDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.seen = append(g.seen, r.Method+" "+r.URL.Path)
	g.mu.Unlock()
	switch {
	case r.URL.Path == "/_ping":
		if g.header.Load() {
			w.Header().Set(ProxyHeader, ProxyHeaderValue)
		}
		_, _ = io.WriteString(w, "OK")
	case r.URL.Path == "/containers/json":
		_, _ = io.WriteString(w, "[]")
	case strings.HasSuffix(r.URL.Path, "/logs"):
		_, _ = io.WriteString(w, "a line\n")
	default:
		_, _ = io.WriteString(w, "{}")
	}
}

func gated(t *testing.T, header bool) (*Docker, *gateDaemon, *bytes.Buffer) {
	t.Helper()
	daemon := &gateDaemon{}
	daemon.header.Store(header)
	srv := httptest.NewServer(daemon)
	t.Cleanup(srv.Close)
	var log bytes.Buffer
	d := newDockerWith(srv.Client(), srv.URL).
		RequireReadOnlyProxy("/run/the.sock", slog.New(slog.NewTextHandler(&log, nil)))
	return d, daemon, &log
}

func TestDockerReadOnlyProxyGate(t *testing.T) {
	ctx := context.Background()
	methods := []struct {
		name string
		call func(d *Docker) error
	}{
		{"Containers", func(d *Docker) error { _, err := d.Containers(ctx); return err }},
		{"Stats", func(d *Docker) error { _, _, err := d.Stats(ctx, "web"); return err }},
		{"Exit", func(d *Docker) error { _, err := d.Exit(ctx, "web"); return err }},
		{"Logs", func(d *Docker) error { _, err := d.Logs(ctx, "web", 10, LogOptions{}); return err }},
		{"Tail", func(d *Docker) error { return d.Tail(ctx, "web", 10, LogOptions{}, io.Discard) }},
		{"Restart", func(d *Docker) error { _, err := d.Restart(ctx, "web"); return err }},
		{"Start", func(d *Docker) error { _, err := d.Start(ctx, "web"); return err }},
		{"Stop", func(d *Docker) error { _, err := d.Stop(ctx, "web"); return err }},
		{"StopStack", func(d *Docker) error { _, err := d.StopStack(ctx, "shop"); return err }},
		{"Prune", func(d *Docker) error {
			return errors.New(d.Prune(ctx, []model.PruneKind{model.PruneImages})[0].Error)
		}},
		{"ExecCommand", func(d *Docker) error { _, err := d.ExecCommand(ctx, "web", []string{"true"}); return err }},
		{"startExec", func(d *Docker) error { _, _, err := d.startExec(ctx, "abc"); return err }},
		{"attachExec", func(d *Docker) error { return d.attachExec(ctx, "web", "abc", strings.NewReader(""), io.Discard) }},
		{"Exec terminal", func(d *Docker) error { return d.Exec(ctx, "web", 80, 24, strings.NewReader(""), io.Discard) }},
	}
	for _, m := range methods {
		t.Run("without the header/"+m.name, func(t *testing.T) {
			d, daemon, _ := gated(t, false)
			err := m.call(d)
			if err == nil || !strings.Contains(err.Error(), "docker not available") {
				t.Errorf("error = %v, want docker not available", err)
			}
			requests := daemon.requests()
			if len(requests) == 0 || slices.ContainsFunc(requests, func(r string) bool { return r != "GET /_ping" }) {
				t.Errorf("the socket was sent %q, want pings alone", requests)
			}
			if d.Available(ctx) {
				t.Error("Available = true")
			}
		})
	}

	t.Run("with the header", func(t *testing.T) {
		d, daemon, log := gated(t, true)
		if !d.Available(ctx) {
			t.Fatal("Available = false")
		}
		if _, err := d.Containers(ctx); err != nil {
			t.Fatal(err)
		}
		if _, _, err := d.Stats(ctx, "web"); err != nil {
			t.Fatal(err)
		}
		if got := daemon.requests(); len(got) != 4 {
			t.Errorf("requests = %q", got)
		}
		if log.Len() != 0 {
			t.Errorf("logged: %s", log)
		}
	})

	t.Run("pings first when it has not", func(t *testing.T) {
		d, daemon, _ := gated(t, true)
		if _, err := d.Logs(ctx, "web", 10, LogOptions{}); err != nil {
			t.Fatal(err)
		}
		want := []string{"GET /_ping", "GET /containers/web/logs"}
		if got := daemon.requests(); !slices.Equal(got, want) {
			t.Errorf("requests = %q, want %q", got, want)
		}
	})

	t.Run("the header goes and returns", func(t *testing.T) {
		d, daemon, log := gated(t, true)
		warnings := func() int { return strings.Count(log.String(), "level=WARN") }
		steps := []struct {
			header   bool
			warnings int
		}{{true, 0}, {false, 1}, {false, 1}, {true, 2}, {true, 2}, {false, 3}}
		for i, step := range steps {
			daemon.header.Store(step.header)
			if got := d.Available(ctx); got != step.header {
				t.Fatalf("step %d: Available = %v", i, got)
			}
			before := len(daemon.requests())
			_, err := d.Containers(ctx)
			if (err == nil) != step.header {
				t.Fatalf("step %d: Containers = %v", i, err)
			}
			for _, r := range daemon.requests()[before:] {
				if !step.header && r != "GET /_ping" {
					t.Errorf("step %d: sent %q", i, r)
				}
			}
			if got := warnings(); got != step.warnings {
				t.Errorf("step %d: %d warnings, want %d:\n%s", i, got, step.warnings, log)
			}
		}
		if !strings.Contains(log.String(), "socket=/run/the.sock") {
			t.Errorf("no warning names the socket:\n%s", log)
		}
	})

	t.Run("a ping that fails clears what was seen", func(t *testing.T) {
		daemon := &gateDaemon{}
		daemon.header.Store(true)
		srv := httptest.NewServer(daemon)
		defer srv.Close()
		var down atomic.Bool
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if down.Load() {
					return nil, errors.New("down")
				}
				var dialer net.Dialer
				return dialer.DialContext(ctx, network, address)
			}}}
		d := newDockerWith(client, srv.URL).RequireReadOnlyProxy("s", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if !d.Available(ctx) {
			t.Fatal("Available = false")
		}
		down.Store(true)
		if d.Available(ctx) {
			t.Fatal("Available = true with the socket down")
		}
		down.Store(false)
		daemon.header.Store(false)
		before := len(daemon.requests())
		if _, err := d.Containers(ctx); err == nil {
			t.Error("Containers ran on what an earlier ping had seen")
		}
		if got := daemon.requests()[before:]; !slices.Equal(got, []string{"GET /_ping"}) {
			t.Errorf("sent %q", got)
		}
	})
}
