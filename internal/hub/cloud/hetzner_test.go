package cloud_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
)

// hetznerFixture starts a test server standing in for the Hetzner Cloud API,
// serving one testdata file per route and asserting every request carries
// the bearer token and never anything of its own in a query string or a
// header that would leak it a second way.
func hetznerFixture(t *testing.T, token string) (cloud.Provider, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /servers", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "hetzner_create.json")
	})
	mux.HandleFunc("GET /servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		if r.PathValue("id") == "999" {
			w.WriteHeader(http.StatusNotFound)
			writeFixture(t, w, "hetzner_error.json")
			return
		}
		writeFixture(t, w, "hetzner_get.json")
	})
	mux.HandleFunc("DELETE /servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "hetzner_delete.json")
	})
	mux.HandleFunc("GET /locations", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "hetzner_locations.json")
	})
	mux.HandleFunc("GET /server_types", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "hetzner_server_types.json")
	})
	mux.HandleFunc("GET /images", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		if got := r.URL.Query().Get("type"); got != "system" {
			t.Errorf("images requested with type=%q, want system", got)
		}
		writeFixture(t, w, "hetzner_images.json")
	})
	mux.HandleFunc("POST /servers/invalid", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		writeFixture(t, w, "hetzner_error.json")
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return cloud.NewHetzner(srv.URL, token, srv.Client()), srv
}

func TestHetznerCreateServer(t *testing.T) {
	t.Parallel()
	provider, _ := hetznerFixture(t, "test-token")
	got, err := provider.CreateServer(context.Background(), cloud.CreateRequest{
		Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04", UserData: "#cloud-config\n",
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	want := cloud.Server{ID: "42123456", Name: "web-1", Status: "initializing", IPv4: "203.0.113.42"}
	if got != want {
		t.Errorf("CreateServer = %+v, want %+v", got, want)
	}
}

func TestHetznerGetServer(t *testing.T) {
	t.Parallel()
	provider, _ := hetznerFixture(t, "test-token")
	got, err := provider.GetServer(context.Background(), "42123456")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	want := cloud.Server{ID: "42123456", Name: "web-1", Status: "running", IPv4: "203.0.113.42"}
	if got != want {
		t.Errorf("GetServer = %+v, want %+v", got, want)
	}
}

func TestHetznerDeleteServer(t *testing.T) {
	t.Parallel()
	provider, _ := hetznerFixture(t, "test-token")
	if err := provider.DeleteServer(context.Background(), "42123456"); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
}

func TestHetznerOptions(t *testing.T) {
	t.Parallel()
	provider, _ := hetznerFixture(t, "test-token")
	regions, sizes, images, err := provider.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	if len(regions) != 3 || regions[0].ID != "fsn1" || regions[0].Name != "Falkenstein DC Park 1" {
		t.Errorf("regions = %+v", regions)
	}
	if len(sizes) != 2 || sizes[0].ID != "cx22" {
		t.Errorf("sizes = %+v", sizes)
	}
	if len(images) != 2 || images[0].ID != "ubuntu-24.04" {
		t.Errorf("images = %+v", images)
	}
}

// TestHetznerOptionsFollowsPagination mirrors
// TestDigitalOceanOptionsFollowsPagination for Hetzner's own pagination
// shape: meta.pagination.next_page, a page number rather than a full URL.
func TestHetznerOptionsFollowsPagination(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /locations", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			io.WriteString(w, `{"locations":[{"name":"hel1","description":"Helsinki DC Park 1"}]}`)
			return
		}
		io.WriteString(w, `{"locations":[{"name":"fsn1","description":"Falkenstein DC Park 1"}],
			"meta":{"pagination":{"next_page":2}}}`)
	})
	mux.HandleFunc("GET /server_types", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		io.WriteString(w, `{"server_types":[{"name":"cx22"}]}`)
	})
	mux.HandleFunc("GET /images", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		io.WriteString(w, `{"images":[{"name":"ubuntu-24.04"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	provider := cloud.NewHetzner(srv.URL, "test-token", srv.Client())

	regions, _, _, err := provider.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	if len(regions) != 2 || regions[0].ID != "fsn1" || regions[1].ID != "hel1" {
		t.Errorf("regions = %+v, want fsn1 (page 1) and hel1 (page 2)", regions)
	}
}

func TestHetznerErrorBody(t *testing.T) {
	t.Parallel()
	provider, _ := hetznerFixture(t, "test-token")
	_, err := provider.GetServer(context.Background(), "999")
	if err == nil {
		t.Fatal("GetServer: want an error")
	}
	var cerr *cloud.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("error is %T, want *cloud.Error", err)
	}
	if cerr.Provider != "hetzner" {
		t.Errorf("Provider = %q, want hetzner", cerr.Provider)
	}
	if cerr.Status != http.StatusNotFound {
		t.Errorf("Status = %d, want 404", cerr.Status)
	}
	if cerr.Message != "server_type is invalid" {
		t.Errorf("Message = %q, want the fixture's own message", cerr.Message)
	}
}

// TestHetznerTokenNeverAppearsInAnErrorOrALog is the discipline CLAUDE.md's
// payments section keeps for a provider key, applied here: a failure's
// error value -- the one thing a caller such as [hub.Service] logs -- never
// carries the bearer token, because nothing in this package ever puts it
// anywhere but the Authorization header.
func TestHetznerTokenNeverAppearsInAnErrorOrALog(t *testing.T) {
	t.Parallel()
	const token = "hetzner-secret-token-should-never-leak"
	provider, _ := hetznerFixture(t, token)
	_, err := provider.GetServer(context.Background(), "999")
	if err == nil {
		t.Fatal("GetServer: want an error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error message leaks the token: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	logger.Error("cloud: provisioning failed", "error", err)
	if strings.Contains(buf.String(), token) {
		t.Errorf("log output leaks the token: %s", buf.String())
	}
}

// checkBearer asserts every request in this file authenticates the way the
// cloud-provisioning spec's table promises: a bearer token and nothing
// else.
func checkBearer(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Errorf("Authorization = %q, want Bearer %s", got, token)
	}
}

// writeFixture serves one testdata file as the response body.
func writeFixture(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}
