package cloud_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
)

// digitalOceanFixture starts a test server standing in for the DigitalOcean
// API, serving one testdata file per route.
func digitalOceanFixture(t *testing.T, token string) (cloud.Provider, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /droplets", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		w.WriteHeader(http.StatusAccepted)
		writeFixture(t, w, "digitalocean_create.json")
	})
	mux.HandleFunc("GET /droplets/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		if r.PathValue("id") == "999" {
			w.WriteHeader(http.StatusNotFound)
			writeFixture(t, w, "digitalocean_error.json")
			return
		}
		writeFixture(t, w, "digitalocean_get.json")
	})
	mux.HandleFunc("DELETE /droplets/{id}", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /regions", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "digitalocean_regions.json")
	})
	mux.HandleFunc("GET /sizes", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		writeFixture(t, w, "digitalocean_sizes.json")
	})
	mux.HandleFunc("GET /images", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, token)
		if got := r.URL.Query().Get("type"); got != "distribution" {
			t.Errorf("images requested with type=%q, want distribution", got)
		}
		writeFixture(t, w, "digitalocean_images.json")
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return cloud.NewDigitalOcean(srv.URL, token, srv.Client()), srv
}

func TestDigitalOceanCreateServer(t *testing.T) {
	t.Parallel()
	provider, _ := digitalOceanFixture(t, "test-token")
	got, err := provider.CreateServer(context.Background(), cloud.CreateRequest{
		Name: "web-1", Region: "nyc1", Size: "s-1vcpu-1gb", Image: "ubuntu-24-04-x64", UserData: "#cloud-config\n",
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	// A brand-new droplet's fixture carries no v4 network yet, exactly as a
	// real one has none until it finishes booting.
	want := cloud.Server{ID: "123456789", Name: "web-1", Status: "new", IPv4: ""}
	if got != want {
		t.Errorf("CreateServer = %+v, want %+v", got, want)
	}
}

func TestDigitalOceanGetServer(t *testing.T) {
	t.Parallel()
	provider, _ := digitalOceanFixture(t, "test-token")
	got, err := provider.GetServer(context.Background(), "123456789")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	// The public v4 address is the one this package returns; the private
	// one in the same fixture is not.
	want := cloud.Server{ID: "123456789", Name: "web-1", Status: "active", IPv4: "203.0.113.99"}
	if got != want {
		t.Errorf("GetServer = %+v, want %+v", got, want)
	}
}

func TestDigitalOceanDeleteServer(t *testing.T) {
	t.Parallel()
	provider, _ := digitalOceanFixture(t, "test-token")
	if err := provider.DeleteServer(context.Background(), "123456789"); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
}

func TestDigitalOceanOptions(t *testing.T) {
	t.Parallel()
	provider, _ := digitalOceanFixture(t, "test-token")
	regions, sizes, images, err := provider.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	if len(regions) != 3 || regions[0].ID != "nyc1" || regions[0].Name != "New York 1" {
		t.Errorf("regions = %+v", regions)
	}
	if len(sizes) != 2 || sizes[0].ID != "s-1vcpu-1gb" {
		t.Errorf("sizes = %+v", sizes)
	}
	if len(images) != 2 || images[0].ID != "ubuntu-24-04-x64" {
		t.Errorf("images = %+v", images)
	}
}

// TestDigitalOceanOptionsFollowsPagination is [P2] Follow pagination when
// listing provider options: an account with more than one page of regions
// must see every one of them, not just the first that links.pages.next
// promises more of.
func TestDigitalOceanOptionsFollowsPagination(t *testing.T) {
	t.Parallel()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /regions", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			io.WriteString(w, `{"regions":[{"slug":"fra1","name":"Frankfurt 1"}]}`)
			return
		}
		fmt.Fprintf(w, `{"regions":[{"slug":"nyc1","name":"New York 1"}],
			"links":{"pages":{"next":"%s/regions?page=2"}}}`, srv.URL)
	})
	mux.HandleFunc("GET /sizes", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		io.WriteString(w, `{"sizes":[{"slug":"s-1vcpu-1gb"}]}`)
	})
	mux.HandleFunc("GET /images", func(w http.ResponseWriter, r *http.Request) {
		checkBearer(t, r, "test-token")
		io.WriteString(w, `{"images":[{"slug":"ubuntu-24-04-x64","name":"Ubuntu"}]}`)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	provider := cloud.NewDigitalOcean(srv.URL, "test-token", srv.Client())

	regions, _, _, err := provider.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %v", err)
	}
	if len(regions) != 2 || regions[0].ID != "nyc1" || regions[1].ID != "fra1" {
		t.Errorf("regions = %+v, want nyc1 (page 1) and fra1 (page 2)", regions)
	}
}

func TestDigitalOceanErrorBody(t *testing.T) {
	t.Parallel()
	provider, _ := digitalOceanFixture(t, "test-token")
	_, err := provider.GetServer(context.Background(), "999")
	if err == nil {
		t.Fatal("GetServer: want an error")
	}
	var cerr *cloud.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("error is %T, want *cloud.Error", err)
	}
	if cerr.Provider != "digitalocean" {
		t.Errorf("Provider = %q, want digitalocean", cerr.Provider)
	}
	if cerr.Status != http.StatusNotFound {
		t.Errorf("Status = %d, want 404", cerr.Status)
	}
	if cerr.Message != "size is invalid" {
		t.Errorf("Message = %q, want the fixture's own message", cerr.Message)
	}
}

// TestDigitalOceanTokenNeverAppearsInAnErrorOrALog mirrors
// TestHetznerTokenNeverAppearsInAnErrorOrALog for the second provider.
func TestDigitalOceanTokenNeverAppearsInAnErrorOrALog(t *testing.T) {
	t.Parallel()
	const token = "do-secret-token-should-never-leak"
	provider, _ := digitalOceanFixture(t, token)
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
