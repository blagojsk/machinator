package cloud_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
)

// sent is what one fake provider received.
type sent struct {
	method, path, body, contentType string
}

func TestRebootServer(t *testing.T) {
	t.Parallel()
	const token = "reboot-secret-token"
	tests := []struct {
		name       string
		build      func(url string) cloud.Provider
		status     int
		fixture    string
		wantMethod string
		wantPath   string
		wantBody   string
		wantErr    string
	}{
		{"hetzner accepts", func(u string) cloud.Provider { return cloud.NewHetzner(u, token, nil) },
			http.StatusCreated, "hetzner_reboot.json", "POST", "/servers/42/actions/reboot", "", ""},
		{"digitalocean accepts", func(u string) cloud.Provider { return cloud.NewDigitalOcean(u, token, nil) },
			http.StatusCreated, "digitalocean_reboot.json", "POST", "/droplets/42/actions", `{"type":"reboot"}`, ""},
		{"hetzner not found", func(u string) cloud.Provider { return cloud.NewHetzner(u, token, nil) },
			http.StatusNotFound, "hetzner_error.json", "POST", "/servers/42/actions/reboot", "",
			"hetzner: server_type is invalid (status 404)"},
		{"hetzner unprocessable", func(u string) cloud.Provider { return cloud.NewHetzner(u, token, nil) },
			http.StatusUnprocessableEntity, "hetzner_error.json", "POST", "/servers/42/actions/reboot", "",
			"hetzner: server_type is invalid (status 422)"},
		{"hetzner unavailable", func(u string) cloud.Provider { return cloud.NewHetzner(u, token, nil) },
			http.StatusServiceUnavailable, "hetzner_error.json", "POST", "/servers/42/actions/reboot", "",
			"hetzner: server_type is invalid (status 503)"},
		{"digitalocean not found", func(u string) cloud.Provider { return cloud.NewDigitalOcean(u, token, nil) },
			http.StatusNotFound, "digitalocean_error.json", "POST", "/droplets/42/actions", `{"type":"reboot"}`,
			"digitalocean: size is invalid (status 404)"},
		{"digitalocean unprocessable", func(u string) cloud.Provider { return cloud.NewDigitalOcean(u, token, nil) },
			http.StatusUnprocessableEntity, "digitalocean_error.json", "POST", "/droplets/42/actions",
			`{"type":"reboot"}`, "digitalocean: size is invalid (status 422)"},
		{"digitalocean unavailable", func(u string) cloud.Provider { return cloud.NewDigitalOcean(u, token, nil) },
			http.StatusServiceUnavailable, "digitalocean_error.json", "POST", "/droplets/42/actions",
			`{"type":"reboot"}`, "digitalocean: size is invalid (status 503)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got sent
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				checkBearer(t, r, token)
				body, _ := io.ReadAll(r.Body)
				got = sent{r.Method, r.URL.Path, strings.TrimSpace(string(body)), r.Header.Get("Content-Type")}
				w.WriteHeader(tt.status)
				writeFixture(t, w, tt.fixture)
			}))
			t.Cleanup(srv.Close)

			err := tt.build(srv.URL).RebootServer(context.Background(), "42")

			if got.method != tt.wantMethod || got.path != tt.wantPath {
				t.Errorf("sent %s %s, want %s %s", got.method, got.path, tt.wantMethod, tt.wantPath)
			}
			if got.body != tt.wantBody {
				t.Errorf("body = %q, want %q", got.body, tt.wantBody)
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("RebootServer: %v", err)
				}
				return
			}
			var cerr *cloud.Error
			if !errors.As(err, &cerr) || cerr.Status != tt.status {
				t.Fatalf("error = %v, want a *cloud.Error with status %d", err, tt.status)
			}
			if err.Error() != tt.wantErr {
				t.Errorf("error = %q, want %q", err.Error(), tt.wantErr)
			}
			if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "reboot") {
				t.Errorf("error %q carries the token or the request body", err)
			}
		})
	}
}
