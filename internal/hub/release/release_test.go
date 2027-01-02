package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// makeTarball builds a gzipped tar archive holding one file named "machinator"
// with content, standing in for a goreleaser release asset.
func makeTarball(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "machinator", Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fakeGitHub serves the three endpoints this package calls: the release
// list, one release by tag (with its assets), and an asset's raw bytes by
// id. It requires the Authorization header a private repository would, so a
// test without a token exercises the same 404 install.sh's own comments
// describe.
type fakeGitHub struct {
	token       string
	tag         string
	tarballName string
	checksums   string // checksums.txt content
	tarball     []byte
	requests    atomic.Int32
	// gate, when set, is received from by the release-by-tag lookup before
	// it answers -- a test's way of holding one fetchBinary call in flight
	// long enough for concurrent callers to line up behind it.
	gate chan struct{}
}

func (f *fakeGitHub) authorized(r *http.Request) bool {
	if f.token == "" {
		return true
	}
	return r.Header.Get("Authorization") == "token "+f.token
}

func (f *fakeGitHub) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/machinator/releases", func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if !f.authorized(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode([]map[string]any{{"tag_name": f.tag}})
	})
	mux.HandleFunc("/repos/acme/machinator/releases/tags/", func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if f.gate != nil {
			<-f.gate
		}
		if !f.authorized(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		tag := r.URL.Path[len("/repos/acme/machinator/releases/tags/"):]
		if tag != f.tag {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": f.tag,
			"assets": []map[string]any{
				{"id": 1, "name": f.tarballName},
				{"id": 2, "name": fmt.Sprintf("machinator_%s_checksums.txt", trimV(f.tag))},
			},
		})
	})
	mux.HandleFunc("/repos/acme/machinator/releases/assets/", func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if !f.authorized(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		id := r.URL.Path[len("/repos/acme/machinator/releases/assets/"):]
		switch id {
		case "1":
			w.Write(f.tarball)
		case "2":
			w.Write([]byte(f.checksums))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func trimV(s string) string {
	if len(s) > 0 && s[0] == 'v' {
		return s[1:]
	}
	return s
}

func TestVersionsListsAndCaches(t *testing.T) {
	fake := &fakeGitHub{tag: "v0.3.1"}
	srv := fake.server(t)

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	src := New(Config{Repo: "acme/machinator", APIBase: srv.URL, Now: func() time.Time { return now }})

	got, err := src.Versions(context.Background())
	if err != nil {
		t.Fatalf("Versions: %v", err)
	}
	if len(got) != 1 || got[0] != "v0.3.1" {
		t.Fatalf("Versions = %v, want [v0.3.1]", got)
	}
	if n := fake.requests.Load(); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}

	// Still within the cache window: no second request.
	if _, err := src.Versions(context.Background()); err != nil {
		t.Fatalf("Versions (cached): %v", err)
	}
	if n := fake.requests.Load(); n != 1 {
		t.Errorf("requests after a cached call = %d, want 1", n)
	}

	// Past the cache window: a fresh call.
	now = now.Add(11 * time.Minute)
	if _, err := src.Versions(context.Background()); err != nil {
		t.Fatalf("Versions (expired cache): %v", err)
	}
	if n := fake.requests.Load(); n != 2 {
		t.Errorf("requests after the cache expired = %d, want 2", n)
	}
}

func TestAgentBinaryVerifiesAndExtracts(t *testing.T) {
	tarball := makeTarball(t, "pretend agent binary")
	tarballName := "machinator_0.3.1_linux_amd64.tar.gz"
	fake := &fakeGitHub{
		tag:         "v0.3.1",
		tarballName: tarballName,
		checksums:   fmt.Sprintf("%s  %s\n", sha256Hex(tarball), tarballName),
		tarball:     tarball,
	}
	srv := fake.server(t)
	src := New(Config{Repo: "acme/machinator", APIBase: srv.URL})

	data, sum, err := src.AgentBinary(context.Background(), "v0.3.1", "amd64")
	if err != nil {
		t.Fatalf("AgentBinary: %v", err)
	}
	if string(data) != "pretend agent binary" {
		t.Errorf("data = %q, want the extracted binary content", data)
	}
	if sum != sha256Hex(data) {
		t.Errorf("sha256 = %q, want %q", sum, sha256Hex(data))
	}

	before := fake.requests.Load()
	if _, _, err := src.AgentBinary(context.Background(), "v0.3.1", "amd64"); err != nil {
		t.Fatalf("AgentBinary (cached): %v", err)
	}
	if after := fake.requests.Load(); after != before {
		t.Errorf("a cached AgentBinary call made %d more requests, want 0", after-before)
	}
}

func TestAgentBinaryRejectsBadChecksum(t *testing.T) {
	tarball := makeTarball(t, "corrupted in transit")
	tarballName := "machinator_0.3.1_linux_amd64.tar.gz"
	fake := &fakeGitHub{
		tag:         "v0.3.1",
		tarballName: tarballName,
		checksums:   fmt.Sprintf("%s  %s\n", sha256Hex([]byte("not the tarball")), tarballName),
		tarball:     tarball,
	}
	srv := fake.server(t)
	src := New(Config{Repo: "acme/machinator", APIBase: srv.URL})

	if _, _, err := src.AgentBinary(context.Background(), "v0.3.1", "amd64"); err == nil {
		t.Fatal("AgentBinary succeeded despite a checksum mismatch, want an error")
	}
}

func TestUnknownVersionAndAssetAreNotFound(t *testing.T) {
	fake := &fakeGitHub{tag: "v0.3.1", tarballName: "machinator_0.3.1_linux_amd64.tar.gz"}
	srv := fake.server(t)
	src := New(Config{Repo: "acme/machinator", APIBase: srv.URL})

	if _, _, err := src.AgentBinary(context.Background(), "v9.9.9", "amd64"); err == nil {
		t.Error("AgentBinary for an unknown version succeeded, want ErrNotFound")
	}
	// arm64 was never uploaded for this release, so the asset lookup itself
	// is what reports not found.
	if _, _, err := src.AgentBinary(context.Background(), "v0.3.1", "arm64"); err == nil {
		t.Error("AgentBinary for an unpublished arch succeeded, want ErrNotFound")
	}
}

func TestPrivateRepositoryRequiresToken(t *testing.T) {
	fake := &fakeGitHub{token: "secret", tag: "v0.3.1"}
	srv := fake.server(t)

	noToken := New(Config{Repo: "acme/machinator", APIBase: srv.URL})
	if _, err := noToken.Versions(context.Background()); err == nil {
		t.Error("Versions without a token succeeded against a private repository, want an error")
	}

	withToken := New(Config{Repo: "acme/machinator", APIBase: srv.URL, Token: "secret"})
	got, err := withToken.Versions(context.Background())
	if err != nil {
		t.Fatalf("Versions with the right token: %v", err)
	}
	if len(got) != 1 || got[0] != "v0.3.1" {
		t.Errorf("Versions = %v, want [v0.3.1]", got)
	}
}

// TestBinaryCoalescesConcurrentMisses drives fleet update's own shape: a
// batch of callers asking Binary for the same (version, os, arch) on a cold
// cache at once. Only the first should ever reach GitHub; the rest wait for
// it and share its answer, which is the one-call-per-release-per-fleet
// promise this package's own doc comment makes.
func TestBinaryCoalescesConcurrentMisses(t *testing.T) {
	tarball := makeTarball(t, "pretend binary")
	tarballName := "machinator_0.3.1_linux_amd64.tar.gz"
	gate := make(chan struct{})
	fake := &fakeGitHub{
		tag:         "v0.3.1",
		tarballName: tarballName,
		checksums:   fmt.Sprintf("%s  %s\n", sha256Hex(tarball), tarballName),
		tarball:     tarball,
		gate:        gate,
	}
	srv := fake.server(t)
	src := New(Config{Repo: "acme/machinator", APIBase: srv.URL})

	const n = 5
	type outcome struct {
		data []byte
		err  error
	}
	results := make(chan outcome, n)
	for i := 0; i < n; i++ {
		go func() {
			data, _, err := src.Binary(context.Background(), "v0.3.1", "linux", "amd64")
			results <- outcome{data, err}
		}()
	}

	// Long enough for all n calls to reach the tag lookup and queue up
	// behind the gate on any machine this runs on; short enough not to make
	// the suite noticeably slower.
	time.Sleep(50 * time.Millisecond)
	close(gate)

	for i := 0; i < n; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("Binary: %v", r.err)
		}
		if string(r.data) != "pretend binary" {
			t.Errorf("data = %q, want %q", r.data, "pretend binary")
		}
	}
	// One release-by-tag lookup, one tarball download, one checksums
	// download -- 3, however many of the n callers missed the cache at once.
	if got := fake.requests.Load(); got != 3 {
		t.Errorf("requests = %d, want 3 (one fetch shared by %d concurrent callers)", got, n)
	}
}

// TestEvictExpiredBinaries exercises the sweep Binary runs on every cache
// write directly, rather than through a second real release: seeding two
// entries, one already past cacheTTL and one just refreshed, and checking
// only the stale one is gone afterward.
func TestEvictExpiredBinaries(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	src := New(Config{Repo: "acme/machinator", Now: func() time.Time { return now }})

	src.binaries["v0.1.0/linux/amd64"] = cachedBinary{data: []byte("old"), cachedAt: now}
	now = now.Add(cacheTTL)
	src.binaries["v0.2.0/linux/amd64"] = cachedBinary{data: []byte("fresh"), cachedAt: now}

	src.mu.Lock()
	src.evictExpiredBinaries()
	src.mu.Unlock()

	if _, ok := src.binaries["v0.1.0/linux/amd64"]; ok {
		t.Error("expired entry v0.1.0/linux/amd64 was not evicted")
	}
	if _, ok := src.binaries["v0.2.0/linux/amd64"]; !ok {
		t.Error("fresh entry v0.2.0/linux/amd64 was evicted along with the expired one")
	}
}

// slowBody is a download that takes total to arrive.
type slowBody struct {
	io.Reader
	total time.Duration
	ctx   context.Context
}

func (b *slowBody) Read(p []byte) (int, error) {
	if b.total > 0 {
		select {
		case <-time.After(b.total):
			b.total = 0
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		}
	}
	return b.Reader.Read(p)
}

func (b *slowBody) Close() error { return nil }

// slowGitHub is a release whose tarball takes download to arrive, answered without a socket so synctest's clock runs.
func slowGitHub(t *testing.T, download time.Duration, tarballs *atomic.Int32) http.RoundTripper {
	t.Helper()
	const name = "machinator_0.3.1_linux_amd64.tar.gz"
	tarball := makeTarball(t, "pretend binary")
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		answer := func(body []byte, after time.Duration) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK,
				Body: &slowBody{Reader: bytes.NewReader(body), total: after, ctx: r.Context()}}, nil
		}
		switch path.Base(r.URL.Path) {
		case "v0.3.1":
			return answer([]byte(`{"assets":[{"id":1,"name":"`+name+
				`"},{"id":2,"name":"machinator_0.3.1_checksums.txt"}]}`), 0)
		case "1":
			tarballs.Add(1)
			return answer(tarball, download)
		default:
			return answer([]byte(sha256Hex(tarball)+"  "+name+"\n"), 0)
		}
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestASlowDownloadOutlivesItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tarballs atomic.Int32
		src := New(Config{HTTPClient: &http.Client{Transport: slowGitHub(t, 2*time.Minute, &tarballs)}})

		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if _, _, err := src.AgentBinary(ctx, "v0.3.1", "amd64"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the first caller got %v, want its own deadline", err)
		}
		time.Sleep(2 * time.Minute)
		data, _, err := src.AgentBinary(t.Context(), "v0.3.1", "amd64")
		if err != nil || string(data) != "pretend binary" {
			t.Fatalf("the next caller got %q, %v, want the binary", data, err)
		}
		if n := tarballs.Load(); n != 1 {
			t.Errorf("the tarball was downloaded %d times, want once", n)
		}
	})
}

func TestADownloadIsGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tarballs atomic.Int32
		var logs bytes.Buffer
		src := New(Config{HTTPClient: &http.Client{Transport: slowGitHub(t, time.Hour, &tarballs)},
			Logger: slog.New(slog.NewTextHandler(&logs, nil))})
		start := time.Now()
		if _, _, err := src.AgentBinary(t.Context(), "v0.3.1", "amd64"); !errors.Is(err, ErrTooSlow) {
			t.Fatalf("err = %v, want ErrTooSlow", err)
		}
		if took := time.Since(start); took != DownloadTimeout {
			t.Errorf("given up after %s, want %s", took, DownloadTimeout)
		}
		if !strings.Contains(logs.String(), "took longer than") {
			t.Errorf("log = %q, want it to say the download was too slow", logs.String())
		}
	})
}

func TestASlowListIsGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := New(Config{HTTPClient: &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK,
				Body: &slowBody{Reader: strings.NewReader("[]"), total: time.Hour, ctx: r.Context()}}, nil
		})}})
		start := time.Now()
		if _, err := src.Versions(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want a deadline", err)
		}
		if took := time.Since(start); took != metadataTimeout {
			t.Errorf("given up after %s, want %s", took, metadataTimeout)
		}
	})
}
