package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"
)

// DefaultDockerSocket is where Docker's daemon listens on a host.
const DefaultDockerSocket = "/var/run/docker.sock"

// DockerUpstream returns the one request machinator docker-proxy makes of Docker: a GET with no body and no header
// of its caller's, following no redirect.
func DockerUpstream(dial Dial) func(ctx context.Context, path, query string) (*http.Response, error) {
	transport := &http.Transport{
		DialContext:        func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		DisableCompression: true,
		IdleConnTimeout:    30 * time.Second,
	}
	return func(ctx context.Context, path, query string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		req.URL.RawQuery = query
		return transport.RoundTrip(req)
	}
}

// CutContainerList rewrites Docker's container list to the fields this package reads, and no other.
func CutContainerList(body []byte) ([]byte, error) { return recode[[]dockerContainer](body) }

// CutInspect is CutContainerList for one container's inspect answer.
func CutInspect(body []byte) ([]byte, error) { return recode[dockerInspect](body) }

// recode decodes body into the collector's own type and encodes that, so what passes is what is read.
func recode[T any](body []byte) ([]byte, error) {
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return json.Marshal(v)
}
