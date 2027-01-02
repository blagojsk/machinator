// Package release is the hub's only door to GitHub Releases: the versions
// machinator has published, and one release's binary for a given OS and
// architecture, verified against the release's own checksums file the same
// way deploy/install.sh verifies it. Every list and every binary is cached
// for ten minutes, so a fleet of agents asking about the same release in the
// same minute costs one call to GitHub, not one per agent.
//
// It is deliberately the only package that speaks to GitHub: [hub.Service]
// depends on it through [hub.ReleaseSource], an interface a test satisfies
// with a dozen lines of Go, so nothing else in the hub has to know GitHub's
// API shape at all.
package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/update"
)

// DefaultRepo is the repository releases are read from when the hub is not
// told otherwise: MACHINATOR_RELEASES_REPO's own default.
const DefaultRepo = "blagojsk/machinator"

// cacheTTL is how long a version list or an extracted binary is served from
// memory before the next request pays for a fresh one.
const cacheTTL = 10 * time.Minute

// maxAssetSize bounds how much of a response this package ever holds in
// memory at once: a release asset is a binary a few tens of megabytes long,
// never anywhere near this.
const maxAssetSize = 256 << 20

// metadataTimeout bounds one answer that is a page of JSON, and the wait for any answer's headers.
const metadataTimeout = 30 * time.Second

// DownloadTimeout bounds the download of one release's assets, for a hub on a slow connection.
const DownloadTimeout = 10 * time.Minute

// userAgent is sent on every request: the GitHub API refuses an
// unauthenticated request with none at all.
const userAgent = "machinator-hub/release"

// ErrNotFound is returned when a tag, an asset on it, or a checksums entry
// for it does not exist. hub.Service maps it to hub.ErrReleaseNotFound,
// which the API answers with 404.
var ErrNotFound = errors.New("release: not found")

// ErrTooSlow is returned when a release's assets did not arrive within DownloadTimeout.
var ErrTooSlow = fmt.Errorf("release: the download took longer than %s", DownloadTimeout)

// Config builds a [Source]. Every field but Repo has a working zero value.
type Config struct {
	Repo       string           // "owner/repo"; "" means DefaultRepo
	Token      string           // sent as "Authorization: token <Token>" when set; required for a private repository
	HTTPClient *http.Client     // nil means one that waits 30s for an answer's headers
	APIBase    string           // "" means https://api.github.com; a test points this at an httptest server
	Now        func() time.Time // nil means time.Now
	Logger     *slog.Logger     // nil means no log; it gets a failed download, whose caller may be gone
}

// Source lists and downloads machinator releases from GitHub, with its own
// cache. It is safe for concurrent use.
type Source struct {
	repo    string
	token   string
	http    *http.Client
	apiBase string
	now     func() time.Time
	log     *slog.Logger

	mu         sync.Mutex
	versions   []string
	versionsAt time.Time
	binaries   map[string]cachedBinary
	inflight   map[string]*binaryCall
}

// cachedBinary is one (version, os, arch)'s extracted binary, already
// checksum-verified against the release's own checksums file.
type cachedBinary struct {
	data     []byte
	sha256   string
	cachedAt time.Time
}

// binaryCall is one in-progress fetchBinary call other callers asking for
// the same key wait on instead of starting their own: data, sha256 and err
// are written once, by whichever caller registered this call, strictly
// before done is closed, and read by every other caller only after done
// receives -- the same happens-before close gives sync.Once.
type binaryCall struct {
	done   chan struct{}
	data   []byte
	sha256 string
	err    error
}

// New builds a Source over cfg.
func New(cfg Config) *Source {
	repo := cfg.Repo
	if repo == "" {
		repo = DefaultRepo
	}
	client := cfg.HTTPClient
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ResponseHeaderTimeout = metadataTimeout
		client = &http.Client{Transport: transport}
	}
	base := cfg.APIBase
	if base == "" {
		base = "https://api.github.com"
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Source{
		repo:     repo,
		token:    cfg.Token,
		http:     client,
		apiBase:  strings.TrimRight(base, "/"),
		now:      now,
		log:      logger,
		binaries: make(map[string]cachedBinary),
		inflight: make(map[string]*binaryCall),
	}
}

// Versions returns the repository's release tags, newest first as GitHub's
// own listing orders them, from the ten-minute cache or a fresh call.
func (s *Source) Versions(ctx context.Context) ([]string, error) {
	if v, ok := s.cachedVersions(); ok {
		return v, nil
	}
	releases, err := s.listReleases(ctx)
	if err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(releases))
	for _, r := range releases {
		versions = append(versions, r.TagName)
	}

	s.mu.Lock()
	s.versions = versions
	s.versionsAt = s.now()
	s.mu.Unlock()
	return versions, nil
}

func (s *Source) cachedVersions() ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.versionsAt.IsZero() || s.now().Sub(s.versionsAt) >= cacheTTL {
		return nil, false
	}
	return s.versions, true
}

// AgentBinary is Binary for the agent, whose install target is always
// Linux: install.sh refuses any other OS before it ever reaches the hub.
func (s *Source) AgentBinary(ctx context.Context, version, arch string) ([]byte, string, error) {
	return s.Binary(ctx, version, "linux", arch)
}

// Binary returns one release's binary for osName and arch, and its own
// SHA-256 -- not the checksums file's entry for the tarball, which is a
// different file, but the digest of the raw binary this returns, computed
// once here and cached alongside it. From the ten-minute cache or, on a
// miss, a download of the release's tarball and checksums assets, verified
// against each other before the binary is ever extracted.
//
// A miss is fetched at most once at a time per (version, os, arch): a
// concurrent caller asking for the same key -- fleet update's own batch is
// exactly this, every host in it usually sharing an architecture -- waits
// for that fetch instead of starting its own, which is what keeps a fleet
// of agents asking about the same release in the same minute costing GitHub
// one call rather than one per agent, cold cache included.
//
// The fetch outlives the caller that started it: an agent gives up long
// before a slow download ends, and its next try finds the binary here.
func (s *Source) Binary(ctx context.Context, version, osName, arch string) ([]byte, string, error) {
	key := version + "/" + osName + "/" + arch
	if c, ok := s.cachedBinary(key); ok {
		return c.data, c.sha256, nil
	}

	s.mu.Lock()
	call, ok := s.inflight[key]
	if !ok {
		call = &binaryCall{done: make(chan struct{})}
		s.inflight[key] = call
		go s.fetchInto(context.WithoutCancel(ctx), call, key, version, osName, arch)
	}
	s.mu.Unlock()

	select {
	case <-call.done:
		return call.data, call.sha256, call.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

// fetchInto runs the fetch call stands for and caches what it brought before it lets the waiting callers go.
func (s *Source) fetchInto(ctx context.Context, call *binaryCall, key, version, osName, arch string) {
	ctx, cancel := context.WithTimeoutCause(ctx, DownloadTimeout, ErrTooSlow)
	defer cancel()
	data, sum, err := s.fetchBinary(ctx, version, osName, arch)
	if err != nil && context.Cause(ctx) == ErrTooSlow {
		err = fmt.Errorf("%w: %w", ErrTooSlow, err)
	}
	if err != nil {
		s.log.Warn("release: download failed", "version", version, "os", osName, "arch", arch, "error", err)
	}
	call.data, call.sha256, call.err = data, sum, err

	s.mu.Lock()
	delete(s.inflight, key)
	if err == nil {
		s.binaries[key] = cachedBinary{data: data, sha256: sum, cachedAt: s.now()}
	}
	s.evictExpiredBinaries()
	s.mu.Unlock()
	close(call.done)
}

func (s *Source) cachedBinary(key string) (cachedBinary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.binaries[key]
	if !ok || s.now().Sub(c.cachedAt) >= cacheTTL {
		return cachedBinary{}, false
	}
	return c, true
}

// evictExpiredBinaries drops every cached binary past cacheTTL. Called with
// s.mu held, from the one place a fresh entry is ever added, rather than
// from a ticker of its own: a binary a caller looks up again after it
// expires is replaced anyway, so only a (version, os, arch) nobody has
// asked for since needs sweeping, and it will be, the next time anybody
// asks for a different one. Without this a long-lived hub would keep every
// distinct binary it had ever served, at a few tens of megabytes each, for
// as long as the process runs.
func (s *Source) evictExpiredBinaries() {
	now := s.now()
	for key, c := range s.binaries {
		if now.Sub(c.cachedAt) >= cacheTTL {
			delete(s.binaries, key)
		}
	}
}

// fetchBinary downloads and verifies one release's tarball for osName and
// arch, the same way deploy/install.sh's download_release does: the tarball
// and its checksums.txt asset by id, the tarball's own SHA-256 checked
// against the entry the checksums file names for it, then the "machinator"
// binary extracted out and its own SHA-256 computed for the caller to pass
// on.
func (s *Source) fetchBinary(ctx context.Context, version, osName, arch string) ([]byte, string, error) {
	rel, err := s.releaseByTag(ctx, version)
	if err != nil {
		return nil, "", err
	}

	// goreleaser's .Version strips a tag's leading "v"; only the tag and the
	// GitHub API path keep it.
	bare := strings.TrimPrefix(version, "v")
	tarballName := fmt.Sprintf("machinator_%s_%s_%s.tar.gz", bare, osName, arch)
	checksumsName := fmt.Sprintf("machinator_%s_checksums.txt", bare)

	tarballID, ok := rel.assetID(tarballName)
	if !ok {
		return nil, "", fmt.Errorf("release: asset %s on %s: %w", tarballName, version, ErrNotFound)
	}
	checksumsID, ok := rel.assetID(checksumsName)
	if !ok {
		return nil, "", fmt.Errorf("release: asset %s on %s: %w", checksumsName, version, ErrNotFound)
	}

	tarball, err := s.downloadAsset(ctx, tarballID)
	if err != nil {
		return nil, "", fmt.Errorf("release: download %s: %w", tarballName, err)
	}
	checksums, err := s.downloadAsset(ctx, checksumsID)
	if err != nil {
		return nil, "", fmt.Errorf("release: download %s: %w", checksumsName, err)
	}

	want, ok := checksumEntry(checksums, tarballName)
	if !ok {
		return nil, "", fmt.Errorf("release: %s is not listed in %s: %w", tarballName, checksumsName, ErrNotFound)
	}
	if got := update.SHA256Hex(tarball); got != want {
		return nil, "", fmt.Errorf("release: checksum mismatch for %s: got %s, want %s", tarballName, got, want)
	}

	binary, err := extractFile(tarball, "machinator")
	if err != nil {
		return nil, "", fmt.Errorf("release: extract machinator from %s: %w", tarballName, err)
	}
	return binary, update.SHA256Hex(binary), nil
}

// ghRelease is the release fields this package reads out of GitHub's JSON.
type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

// ghAsset is one release asset's id and name -- exactly what
// github_asset_id in deploy/install.sh has to recover with awk because a
// shell script has no JSON decoder; this package has one.
type ghAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (r ghRelease) assetID(name string) (int64, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.ID, true
		}
	}
	return 0, false
}

// releaseByTag reads one release's own JSON, assets included -- one call
// per release rather than paging the whole list to find its assets.
func (s *Source) releaseByTag(ctx context.Context, tag string) (ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/tags/%s", s.apiBase, s.repo, tag)
	var rel ghRelease
	if err := s.getJSON(ctx, url, &rel); err != nil {
		return ghRelease{}, err
	}
	return rel, nil
}

// listReleases reads the repository's releases, newest first, one page of
// up to 100 -- ample for what a hub ever asks about a repository's history
// of tagged versions.
func (s *Source) listReleases(ctx context.Context) ([]ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=100", s.apiBase, s.repo)
	var rels []ghRelease
	if err := s.getJSON(ctx, url, &rels); err != nil {
		return nil, err
	}
	return rels, nil
}

// get issues one authenticated GET. The token, when set, travels as GitHub's
// own "token" scheme -- not "Bearer" -- on every request this package makes,
// API and asset alike, which is what lets a private repository's asset
// download work at all: the plain browser download URL install.sh falls
// back to without a token answers 404 to a bearer credential no matter how
// valid it is, so this package never uses it.
func (s *Source) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", userAgent)
	if s.token != "" {
		req.Header.Set("Authorization", "token "+s.token)
	}
	return s.http.Do(req)
}

// getJSON GETs url and decodes its body into v.
func (s *Source) getJSON(ctx context.Context, url string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()
	resp, err := s.get(ctx, url, "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("release: GET %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("release: GET %s: %w", url, ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("release: GET %s: status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("release: GET %s: decode: %w", url, err)
	}
	return nil
}

// downloadAsset fetches one release asset's raw bytes by id -- the one path
// that honours a token against a private repository, the same reason
// deploy/install.sh's fetch_asset exists.
func (s *Source) downloadAsset(ctx context.Context, id int64) ([]byte, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/assets/%d", s.apiBase, s.repo, id)
	resp, err := s.get(ctx, url, "application/octet-stream")
	if err != nil {
		return nil, fmt.Errorf("release: GET %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("release: GET %s: status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxAssetSize))
}

// checksumEntry reads a goreleaser-style checksums.txt ("<sha256>  <name>"
// per line) and returns the digest for filename.
func checksumEntry(data []byte, filename string) (string, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if fields[1] == filename {
			return fields[0], true
		}
	}
	return "", false
}

// extractFile reads one named regular file out of a gzipped tar archive.
func extractFile(tarball []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return nil, fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != name {
			continue
		}
		return io.ReadAll(io.LimitReader(tr, maxAssetSize))
	}
	return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
}
