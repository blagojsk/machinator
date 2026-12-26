package collect

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/blagojsk/machinator/internal/model"
)

// ProxyHeader and ProxyHeaderValue are what machinator docker-proxy puts on its answer to a ping, and Docker's own
// daemon never does.
const (
	ProxyHeader      = "Machinator-Docker-Proxy"
	ProxyHeaderValue = "read-only"
)

// proxyGate is what a Docker that must reach the read-only proxy has seen on its socket.
type proxyGate struct {
	socket string
	logger *slog.Logger

	mu      sync.Mutex
	seen    bool // the last ping answered 200 with the header
	missing bool // the last answered ping had no header
}

// RequireReadOnlyProxy makes d send its socket nothing but the ping until a ping has answered as machinator
// docker-proxy, and returns d. socket is only named in the warning logger gets when that changes.
func (d *Docker) RequireReadOnlyProxy(socket string, logger *slog.Logger) *Docker {
	d.gate = &proxyGate{socket: socket, logger: logger}
	return d
}

// send is the one way a request reaches client, so that no method can pass the gate by. A terminal's exec, which
// dials instead, asks confirmProxy itself.
func (d *Docker) send(req *http.Request) (*http.Response, error) {
	if d.gate != nil {
		if req.URL.Path == "/_ping" {
			return d.gatedPing(req)
		}
		if err := d.confirmProxy(req.Context()); err != nil {
			return nil, err
		}
	}
	return d.client.Do(req)
}

// confirmProxy returns nil once the socket has answered as the read-only proxy, pinging it first when it has not.
func (d *Docker) confirmProxy(ctx context.Context) error {
	if d.gate == nil || d.gate.confirmed() {
		return nil
	}
	resp, err := d.do(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return fmt.Errorf("%w: %w", model.ErrDockerUnavailable, err)
	}
	io.Copy(io.Discard, resp.Body) //nolint:errcheck // only the header and status matter
	resp.Body.Close()              //nolint:errcheck // as above
	if !d.gate.confirmed() {
		return model.ErrDockerUnavailable
	}
	return nil
}

func (d *Docker) gatedPing(req *http.Request) (*http.Response, error) {
	resp, err := d.client.Do(req)
	if err != nil {
		d.gate.forget()
		return nil, err
	}
	if !d.gate.record(resp.Header.Get(ProxyHeader) == ProxyHeaderValue, resp.StatusCode == http.StatusOK) {
		resp.Body.Close() //nolint:errcheck // nothing of it is used
		return nil, model.ErrDockerUnavailable
	}
	return resp, nil
}

func (g *proxyGate) confirmed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.seen
}

func (g *proxyGate) forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seen = false
}

// record takes one ping's answer, warns when the header goes missing or returns, and reports whether it was there.
func (g *proxyGate) record(header, ok bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seen = header && ok
	switch {
	case !header && !g.missing:
		g.logger.Warn("docker: the socket does not answer as the read-only proxy; it is not used", "socket", g.socket)
	case header && g.missing:
		g.logger.Warn("docker: the socket answers as the read-only proxy again", "socket", g.socket)
	}
	g.missing = !header
	return header
}
