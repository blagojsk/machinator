package collect

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// newTestDocker serves handler over a TCP httptest server and wraps it in a
// Docker. See newDockerWith's doc comment for why this package's tests never
// exercise the real Unix-socket transport.
func newTestDocker(t *testing.T, handler http.HandlerFunc) *Docker {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return newDockerWith(srv.Client(), srv.URL)
}

func TestDockerAvailable(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   bool
	}{
		{"ping ok", http.StatusOK, true},
		{"ping fails", http.StatusInternalServerError, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/_ping" {
					t.Errorf("path = %q, want /_ping", r.URL.Path)
				}
				w.WriteHeader(tt.status)
			})
			if got := d.Available(context.Background()); got != tt.want {
				t.Errorf("Available() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDockerAvailableNoSocket(t *testing.T) {
	d := NewDocker(nil)
	if d.Available(context.Background()) {
		t.Error("Available() = true for an empty socket path, want false")
	}
}

func TestDockerContainers(t *testing.T) {
	fixture, err := os.ReadFile("testdata/docker_containers.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			t.Errorf("path = %q, want /containers/json", r.URL.Path)
		}
		if r.URL.Query().Get("all") != "1" {
			t.Errorf("all = %q, want 1", r.URL.Query().Get("all"))
		}
		w.Write(fixture)
	})

	containers, err := d.Containers(context.Background())
	if err != nil {
		t.Fatalf("Containers() error = %v", err)
	}
	want := []model.Container{
		{ID: "abc123def456", Name: "web", Image: "nginx:1.27", State: "running", Status: "Up 3 hours", Created: time.Unix(1690000000, 0),
			Labels: map[string]string{"com.docker.compose.project": "demo", "com.docker.compose.service": "web"}},
		{ID: "789xyz000111", Name: "worker", Image: "myapp:latest", State: "exited", Status: "Exited (1) 5 minutes ago", Created: time.Unix(1690001000, 0),
			Labels: map[string]string{}},
	}
	if len(containers) != len(want) {
		t.Fatalf("got %d containers, want %d: %+v", len(containers), len(want), containers)
	}
	for i := range want {
		got, w := containers[i], want[i]
		same := got.ID == w.ID && got.Name == w.Name && got.Image == w.Image &&
			got.State == w.State && got.Status == w.Status && got.Created.Equal(w.Created) &&
			maps.Equal(got.Labels, w.Labels)
		if !same {
			t.Errorf("container[%d] = %+v, want %+v", i, got, w)
		}
	}
}

// TestSanitizeLabels checks the two bounds a report's labels are kept inside:
// a key at or over maxLabelKeyBytes is dropped, and only the lowest
// maxLabels keys survive when there are more than that many, so which ones
// come through is deterministic rather than whatever order a map happened to
// range over.
func TestSanitizeLabels(t *testing.T) {
	t.Run("no labels", func(t *testing.T) {
		got := sanitizeLabels(nil)
		if len(got) != 0 {
			t.Errorf("sanitizeLabels(nil) = %v, want empty", got)
		}
	})

	t.Run("long key dropped", func(t *testing.T) {
		longKey := strings.Repeat("k", maxLabelKeyBytes)
		got := sanitizeLabels(map[string]string{longKey: "v", "short": "ok"})
		want := map[string]string{"short": "ok"}
		if !maps.Equal(got, want) {
			t.Errorf("sanitizeLabels() = %v, want %v", got, want)
		}
	})

	t.Run("capped at maxLabels, lowest keys kept", func(t *testing.T) {
		labels := make(map[string]string, maxLabels+10)
		for i := 0; i < maxLabels+10; i++ {
			labels[fmt.Sprintf("label-%03d", i)] = "v"
		}
		got := sanitizeLabels(labels)
		if len(got) != maxLabels {
			t.Fatalf("len(sanitizeLabels()) = %d, want %d", len(got), maxLabels)
		}
		for i := 0; i < maxLabels; i++ {
			key := fmt.Sprintf("label-%03d", i)
			if _, ok := got[key]; !ok {
				t.Errorf("sanitizeLabels() missing %q, want the lowest %d keys kept", key, maxLabels)
			}
		}
	})
}

// TestDockerStats drives two Stats calls for the same container id through
// the fixture readings in testdata/docker_stats.json and
// testdata/docker_stats_2.json: the first has no previous reading and must
// report 0 CPU percent; the second reports the delta the hand-checked
// comment below works out. Both calls hit the same inspect fixture, so
// Restarts is the same on both.
func TestDockerStats(t *testing.T) {
	stats1, err := os.ReadFile("testdata/docker_stats.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	stats2, err := os.ReadFile("testdata/docker_stats_2.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	inspect, err := os.ReadFile("testdata/docker_inspect.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	var call int32
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/stats"):
			if r.URL.Query().Get("stream") != "false" || r.URL.Query().Get("one-shot") != "true" {
				t.Errorf("stats query = %q, want stream=false&one-shot=true", r.URL.RawQuery)
			}
			if atomic.AddInt32(&call, 1) == 1 {
				w.Write(stats1)
				return
			}
			w.Write(stats2)
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.Write(inspect)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})

	first, _, err := d.Stats(context.Background(), "web")
	if err != nil {
		t.Fatalf("Stats() (first) error = %v", err)
	}
	if first.CPUPercent != 0 {
		t.Errorf("first CPUPercent = %v, want 0 (no previous reading)", first.CPUPercent)
	}
	if first.ContainerID != "web" {
		t.Errorf("first ContainerID = %q, want %q", first.ContainerID, "web")
	}
	if want := uint64(104857600 - 20971520); first.MemUsed != want {
		t.Errorf("first MemUsed = %d, want %d", first.MemUsed, want)
	}
	if first.MemLimit != 536870912 {
		t.Errorf("first MemLimit = %d, want %d", first.MemLimit, 536870912)
	}
	if first.NetRx != 1500 || first.NetTx != 2300 {
		t.Errorf("first net = %d/%d, want 1500/2300 (summed over both interfaces)", first.NetRx, first.NetTx)
	}
	if first.Restarts != 2 {
		t.Errorf("first Restarts = %d, want 2", first.Restarts)
	}

	// total_usage delta 1,600,000,000 - 600,000,000 = 1,000,000,000;
	// system_cpu_usage delta 110,000,000,000 - 100,000,000,000 = 10,000,000,000;
	// (1e9 / 1e10) * 4 online CPUs * 100 = 40.
	second, _, err := d.Stats(context.Background(), "web")
	if err != nil {
		t.Fatalf("Stats() (second) error = %v", err)
	}
	if second.CPUPercent != 40 {
		t.Errorf("second CPUPercent = %v, want 40", second.CPUPercent)
	}
}

func TestDockerStatsInvalidName(t *testing.T) {
	called := false
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) { called = true })

	_, _, err := d.Stats(context.Background(), "bad;name")
	if !errors.Is(err, model.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if called {
		t.Fatal("expected no request for an invalid name")
	}
}

func TestDockerStatsTracksPerContainer(t *testing.T) {
	stats1, err := os.ReadFile("testdata/docker_stats.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	inspect, err := os.ReadFile("testdata/docker_inspect.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stats") {
			w.Write(stats1)
			return
		}
		w.Write(inspect)
	})

	// Two different containers, both on their first call: each gets its own
	// previous-reading slot, so neither sees the other's counters and both
	// report 0.
	a, _, err := d.Stats(context.Background(), "web")
	if err != nil {
		t.Fatalf("Stats(web): %v", err)
	}
	b, _, err := d.Stats(context.Background(), "worker")
	if err != nil {
		t.Fatalf("Stats(worker): %v", err)
	}
	if a.CPUPercent != 0 || b.CPUPercent != 0 {
		t.Errorf("first readings = %v/%v, want 0/0", a.CPUPercent, b.CPUPercent)
	}
}

func TestDockerRestart(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/containers/web/restart" {
			t.Errorf("path = %q, want /containers/web/restart", r.URL.Path)
		}
		if r.URL.Query().Get("t") != "10" {
			t.Errorf("t = %q, want 10", r.URL.Query().Get("t"))
		}
		w.WriteHeader(http.StatusNoContent)
	})

	out, err := d.Restart(context.Background(), "web")
	if err != nil {
		t.Fatalf("Restart() error = %v", err)
	}
	if out != "restarted web" {
		t.Errorf("output = %q, want %q", out, "restarted web")
	}
}

func TestDockerRestartInvalidName(t *testing.T) {
	called := false
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) { called = true })

	_, err := d.Restart(context.Background(), "bad;name")
	if !errors.Is(err, model.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if called {
		t.Fatal("expected no request for an invalid name")
	}
}

func TestDockerRestartNotFound(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message":"no such container"}`))
	})

	_, err := d.Restart(context.Background(), "missing")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want it to mention 'not found'", err)
	}
}

func TestDockerRestartOtherError(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("disk full"))
	})

	_, err := d.Restart(context.Background(), "web")
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want it to mention the status and body", err)
	}
}

func TestDockerLogsMultiplexed(t *testing.T) {
	frame := func(streamType byte, payload string) []byte {
		header := make([]byte, 8)
		header[0] = streamType
		binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
		return append(header, payload...)
	}
	var body []byte
	body = append(body, frame(1, "stdout line\n")...)
	body = append(body, frame(2, "stderr line\n")...)

	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/web/logs" {
			t.Errorf("path = %q, want /containers/web/logs", r.URL.Path)
		}
		if got := r.URL.Query().Get("tail"); got != "100" {
			t.Errorf("tail = %q, want 100 (the default)", got)
		}
		if r.URL.Query().Get("stdout") != "1" || r.URL.Query().Get("stderr") != "1" {
			t.Errorf("stdout/stderr not both requested: %s", r.URL.RawQuery)
		}
		w.Write(body)
	})

	out, err := d.Logs(context.Background(), "web", 0, LogOptions{})
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if want := "stdout line\nstderr line"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func TestDockerLogsRaw(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("tail"); got != "50" {
			t.Errorf("tail = %q, want 50", got)
		}
		w.Write([]byte("plain tty output\n"))
	})

	out, err := d.Logs(context.Background(), "web", 50, LogOptions{})
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if want := "plain tty output"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func TestDockerLogsNotFound(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	_, err := d.Logs(context.Background(), "missing", 10, LogOptions{})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want it to mention 'not found'", err)
	}
}

func TestDockerLogsInvalidName(t *testing.T) {
	called := false
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) { called = true })

	_, err := d.Logs(context.Background(), "bad name", 10, LogOptions{})
	if !errors.Is(err, model.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if called {
		t.Fatal("expected no request for an invalid name")
	}
}

// TestDockerLogsSince checks the since query parameter Docker's logs
// endpoint is given: absent when LogOptions.Since is empty, an RFC 3339
// value converted to its own unix-seconds instant, and a duration or day
// count converted relative to a fixed "now" so the test is not racing the
// wall clock.
func TestDockerLogsSince(t *testing.T) {
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		in     string
		want   int64
		wantOK bool
	}{
		{"empty means no since", "", 0, false},
		{"RFC 3339", "2024-06-01T11:00:00Z", now.Add(-time.Hour).Unix(), true},
		{"duration", "30m", now.Add(-30 * time.Minute).Unix(), true},
		{"already signed", "-30m", now.Add(-30 * time.Minute).Unix(), true},
		{"day count", "1d", now.Add(-24 * time.Hour).Unix(), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := dockerSince(now, tt.in)
			if err != nil {
				t.Fatalf("dockerSince() error = %v", err)
			}
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("dockerSince() = (%d, %v), want (%d, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestDockerLogsSinceInvalid(t *testing.T) {
	if _, _, err := dockerSince(time.Now(), "not a duration"); err == nil {
		t.Fatal("dockerSince() error = nil, want an error for garbage input")
	}
}

// TestDockerPruneImages checks the path, method and filters query
// /images/prune is called with, and that SpaceReclaimed is read back.
func TestDockerPruneImages(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/images/prune" {
			t.Errorf("path = %q, want /images/prune", r.URL.Path)
		}
		if got := r.URL.Query().Get("filters"); got != `{"dangling":{"false":true}}` {
			t.Errorf("filters = %q, want %q", got, `{"dangling":{"false":true}}`)
		}
		w.Write([]byte(`{"ImagesDeleted":null,"SpaceReclaimed":104857600}`))
	})

	reclaimed, err := d.pruneOne(context.Background(), model.PruneImages)
	if err != nil {
		t.Fatalf("pruneOne(images) error = %v", err)
	}
	if reclaimed != 104857600 {
		t.Errorf("reclaimed = %d, want 104857600", reclaimed)
	}
}

// TestDockerPruneContainers checks /containers/prune is called with no
// filters: the default already prunes every stopped container.
func TestDockerPruneContainers(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/containers/prune" {
			t.Errorf("path = %q, want /containers/prune", r.URL.Path)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("query = %q, want none", r.URL.RawQuery)
		}
		w.Write([]byte(`{"ContainersDeleted":null,"SpaceReclaimed":2048}`))
	})

	reclaimed, err := d.pruneOne(context.Background(), model.PruneContainers)
	if err != nil {
		t.Fatalf("pruneOne(containers) error = %v", err)
	}
	if reclaimed != 2048 {
		t.Errorf("reclaimed = %d, want 2048", reclaimed)
	}
}

// TestDockerPruneVolumes checks /volumes/prune is called with no "all"
// filter: only anonymous, unreferenced volumes are pruned, never a named
// one nothing currently attaches to.
func TestDockerPruneVolumes(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/volumes/prune" {
			t.Errorf("path = %q, want /volumes/prune", r.URL.Path)
		}
		if r.URL.Query().Has("all") {
			t.Errorf("query = %q, want no \"all\" filter", r.URL.RawQuery)
		}
		w.Write([]byte(`{"VolumesDeleted":null,"SpaceReclaimed":4096}`))
	})

	reclaimed, err := d.pruneOne(context.Background(), model.PruneVolumes)
	if err != nil {
		t.Fatalf("pruneOne(volumes) error = %v", err)
	}
	if reclaimed != 4096 {
		t.Errorf("reclaimed = %d, want 4096", reclaimed)
	}
}

// TestDockerPruneBuildCache checks /build/prune is called with no filters.
func TestDockerPruneBuildCache(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/build/prune" {
			t.Errorf("path = %q, want /build/prune", r.URL.Path)
		}
		w.Write([]byte(`{"CachesDeleted":null,"SpaceReclaimed":8192}`))
	})

	reclaimed, err := d.pruneOne(context.Background(), model.PruneBuildCache)
	if err != nil {
		t.Fatalf("pruneOne(build-cache) error = %v", err)
	}
	if reclaimed != 8192 {
		t.Errorf("reclaimed = %d, want 8192", reclaimed)
	}
}

// TestDockerPruneRunsEveryKindInOrder drives Prune with all four kinds and
// checks each one's endpoint was hit, in PruneKinds' order, and that the
// result names each kind with its own reclaimed figure.
func TestDockerPruneRunsEveryKindInOrder(t *testing.T) {
	var paths []string
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Write([]byte(`{"SpaceReclaimed":100}`))
	})

	results := d.Prune(context.Background(), model.PruneKinds)
	wantPaths := []string{"/images/prune", "/containers/prune", "/volumes/prune", "/build/prune"}
	if len(paths) != len(wantPaths) {
		t.Fatalf("called %v, want %v", paths, wantPaths)
	}
	for i, want := range wantPaths {
		if paths[i] != want {
			t.Errorf("call[%d] path = %q, want %q", i, paths[i], want)
		}
	}
	if len(results) != len(model.PruneKinds) {
		t.Fatalf("got %d results, want %d", len(results), len(model.PruneKinds))
	}
	for i, k := range model.PruneKinds {
		if results[i].Kind != k || results[i].Error != "" || results[i].Reclaimed != 100 {
			t.Errorf("results[%d] = %+v, want kind %q, 100 bytes reclaimed, no error", i, results[i], k)
		}
	}
}

// TestDockerPruneContinuesPastAFailure checks that one kind's endpoint
// answering an error does not stop the kinds after it from running: build
// cache pruning needs BuildKit, which not every daemon has, and that alone
// should not cost the images and volumes pruned beside it.
func TestDockerPruneContinuesPastAFailure(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/volumes/prune" {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte("no such endpoint"))
			return
		}
		w.Write([]byte(`{"SpaceReclaimed":100}`))
	})

	results := d.Prune(context.Background(), []model.PruneKind{model.PruneImages, model.PruneVolumes, model.PruneBuildCache})
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	if results[0].Error != "" || results[0].Reclaimed != 100 {
		t.Errorf("results[0] (images) = %+v, want no error and 100 bytes reclaimed", results[0])
	}
	if results[1].Error == "" {
		t.Error("results[1] (volumes) has no error, want the 500 to surface")
	}
	if results[2].Error != "" || results[2].Reclaimed != 100 {
		t.Errorf("results[2] (build-cache) = %+v, want no error and 100 bytes reclaimed despite volumes failing", results[2])
	}
}

// TestDockerLogsMatch checks that a match filter pulls the full 5000-line
// cap regardless of how many lines were asked for, then keeps only the
// matching lines, case-insensitively, trimmed to the last N.
func TestDockerLogsMatch(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("tail"); got != "5000" {
			t.Errorf("tail = %q, want 5000 when match is set", got)
		}
		w.Write([]byte("INFO starting\nERROR disk full\nINFO steady\nerror retrying\n"))
	})

	out, err := d.Logs(context.Background(), "web", 1, LogOptions{Match: "error"})
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if want := "error retrying"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func TestDockerStartAndStop(t *testing.T) {
	tests := []struct {
		name     string
		verb     string
		status   int
		wantPath string
		wantOut  string
		wantErr  string
	}{
		{"start", "start", http.StatusNoContent, "/containers/web/start", "started web", ""},
		{"start already running", "start", http.StatusNotModified, "/containers/web/start",
			"web is already running", ""},
		{"start missing", "start", http.StatusNotFound, "/containers/web/start", "", "web: not found"},
		{"start broken", "start", http.StatusInternalServerError, "/containers/web/start", "", "status 500: boom"},
		{"stop", "stop", http.StatusNoContent, "/containers/web/stop", "stopped web", ""},
		{"stop already stopped", "stop", http.StatusNotModified, "/containers/web/stop",
			"web is already stopped", ""},
		{"stop missing", "stop", http.StatusNotFound, "/containers/web/stop", "", "web: not found"},
		{"stop broken", "stop", http.StatusInternalServerError, "/containers/web/stop", "", "status 500: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != tt.wantPath {
					t.Errorf("request = %s %s, want POST %s", r.Method, r.URL.Path, tt.wantPath)
				}
				wantQuery := ""
				if tt.verb == "stop" {
					wantQuery = "t=10"
				}
				if r.URL.RawQuery != wantQuery {
					t.Errorf("query = %q, want %q", r.URL.RawQuery, wantQuery)
				}
				w.WriteHeader(tt.status)
				if tt.status == http.StatusInternalServerError {
					w.Write([]byte("boom"))
				}
			})
			call := d.Start
			if tt.verb == "stop" {
				call = d.Stop
			}
			out, err := call(context.Background(), "web")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("err = %v, want it to say %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || out != tt.wantOut {
				t.Errorf("out, err = %q, %v, want %q", out, err, tt.wantOut)
			}
		})
	}
}

func TestDockerStartAndStopInvalidName(t *testing.T) {
	for _, verb := range []string{"start", "stop"} {
		t.Run(verb, func(t *testing.T) {
			called := false
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) { called = true })
			call := d.Start
			if verb == "stop" {
				call = d.Stop
			}
			if _, err := call(context.Background(), "bad;name"); !errors.Is(err, model.ErrInvalidName) {
				t.Fatalf("err = %v, want ErrInvalidName", err)
			}
			if called {
				t.Fatal("expected no request for an invalid name")
			}
		})
	}
}

func TestDockerRefusesItsOwnContainer(t *testing.T) {
	list, err := os.ReadFile("testdata/docker_containers_shared_network.json")
	if err != nil {
		t.Fatal(err)
	}
	const ownID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const otherID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	tests := []struct {
		name      string
		mountinfo string
		target    string
		inspectID string
		refused   bool
	}{
		{"by full id", "container", ownID, ownID, true},
		{"by prefix", "container", ownID[:12], ownID, true},
		{"by name", "container", "machinator-agent", ownID, true},
		{"data-root on its own volume", "container-own-volume", ownID, ownID, true},
		{"another container", "container", "web", otherID, false},
		{"joined to its network by name", "container", "agent", strings.Repeat("a", 64), true},
		{"joined to its network by full id", "container", "worker", strings.Repeat("b", 64), true},
		{"joined to its network by id prefix", "container", "sidecar", strings.Repeat("c", 64), true},
		{"joined to another container's network", "container", "other", strings.Repeat("d", 64), false},
		{"unrelated to it", "container", "web", strings.Repeat("e", 64), false},
		{"a host process", "host", "machinator-agent", ownID, false},
		{"an empty file", "empty", "machinator-agent", ownID, false},
		{"a missing file", "missing", "machinator-agent", ownID, false},
		{"no path", "", "machinator-agent", ownID, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stops := 0
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/containers/json":
					w.Write(list) //nolint:errcheck // a test server's write
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/json"):
					fmt.Fprintf(w, `{"Id":%q}`, tt.inspectID)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
					stops++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			})
			if tt.mountinfo != "" {
				d.RefuseOwnContainer("testdata/mountinfo/" + tt.mountinfo)
			}
			_, err := d.Stop(context.Background(), tt.target)
			if tt.refused {
				if !errors.Is(err, ErrOwnContainer) || err.Error() != "refused: the agent's own container" {
					t.Errorf("err = %v, want ErrOwnContainer", err)
				}
				if stops != 0 {
					t.Errorf("stop requests = %d, want 0", stops)
				}
				return
			}
			if err != nil || stops != 1 {
				t.Errorf("err = %v, stops = %d, want one stop", err, stops)
			}
		})
	}
}

func TestDockerStartOfItsOwnContainerIsNotRefused(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotModified) })
	d.RefuseOwnContainer("testdata/mountinfo/container")
	out, err := d.Start(context.Background(), "machinator-agent")
	if err != nil || out != "machinator-agent is already running" {
		t.Errorf("out, err = %q, %v, want it not refused", out, err)
	}
}

// stackFixture is one container of GET /containers/json for the stack tests.
type stackFixture struct {
	id, name, project string
	netMode           string // HostConfig.NetworkMode; empty leaves it out
	labels            int    // extra labels, named a000, a001, ... so they sort before the compose label
}

// stackList serves the containers as Docker's list endpoint answers them.
func stackList(w http.ResponseWriter, fixtures []stackFixture) {
	type entry struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		State  string            `json:"State"`
		Labels map[string]string `json:"Labels"`
		Host   *struct {
			NetworkMode string `json:"NetworkMode"`
		} `json:"HostConfig,omitempty"`
	}
	out := make([]entry, 0, len(fixtures))
	for _, f := range fixtures {
		labels := map[string]string{}
		if f.project != "" {
			labels["com.docker.compose.project"] = f.project
		}
		for i := 0; i < f.labels; i++ {
			labels[fmt.Sprintf("a%03d", i)] = "x"
		}
		e := entry{ID: f.id, Names: []string{"/" + f.name}, State: "running", Labels: labels}
		if f.netMode != "" {
			e.Host = &struct {
				NetworkMode string `json:"NetworkMode"`
			}{f.netMode}
		}
		out = append(out, e)
	}
	json.NewEncoder(w).Encode(out) //nolint:errcheck // a test server's write
}

// stackRecorder is a Docker that lists fixtures and records every other request line.
type stackRecorder struct {
	mu       sync.Mutex
	requests []string
	lists    []string
}

// seen returns copies of the recorded act and list request lines.
func (r *stackRecorder) seen() (requests, lists []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests), slices.Clone(r.lists)
}

func (r *stackRecorder) handler(t *testing.T, fixtures []stackFixture, answer func(req *http.Request) int) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		if req.Method == http.MethodGet {
			r.lists = append(r.lists, req.URL.RequestURI())
		} else {
			r.requests = append(r.requests, req.Method+" "+req.URL.RequestURI())
		}
		r.mu.Unlock()
		if req.Method == http.MethodGet {
			if req.URL.Path != "/containers/json" {
				t.Errorf("unexpected GET %s", req.URL.RequestURI())
			}
			stackList(w, fixtures)
			return
		}
		status := http.StatusNoContent
		if answer != nil {
			status = answer(req)
		}
		w.WriteHeader(status)
		if status == http.StatusInternalServerError {
			w.Write([]byte("boom")) //nolint:errcheck // a test server's write
		}
	}
}

func TestDockerStackVerbs(t *testing.T) {
	fixtures := []stackFixture{
		{id: "bbb2", name: "shop-web-1", project: "shop"},
		{id: "aaa1", name: "shop-db-1", project: "shop"},
		{id: "ccc3", name: "blog-web-1", project: "blog"},
		{id: "ddd4", name: "bare"},
	}
	tests := []struct {
		name     string
		verb     string
		answer   func(req *http.Request) int
		wantOut  string
		wantErr  string
		wantReqs []string
	}{
		{"start", "start", nil, "started shop-db-1\nstarted shop-web-1", "",
			[]string{"POST /containers/aaa1/start", "POST /containers/bbb2/start"}},
		{"stop", "stop", nil, "stopped shop-db-1\nstopped shop-web-1", "",
			[]string{"POST /containers/aaa1/stop?t=10", "POST /containers/bbb2/stop?t=10"}},
		{"restart", "restart", nil, "restarted shop-db-1\nrestarted shop-web-1", "",
			[]string{"POST /containers/aaa1/restart?t=10", "POST /containers/bbb2/restart?t=10"}},
		{"start settled", "start", func(*http.Request) int { return http.StatusNotModified },
			"shop-db-1 is already running\nshop-web-1 is already running", "",
			[]string{"POST /containers/aaa1/start", "POST /containers/bbb2/start"}},
		{"stop settled", "stop", func(*http.Request) int { return http.StatusNotModified },
			"shop-db-1 is already stopped\nshop-web-1 is already stopped", "",
			[]string{"POST /containers/aaa1/stop?t=10", "POST /containers/bbb2/stop?t=10"}},
		{"one fails and the other is still acted on", "stop", func(req *http.Request) int {
			if strings.Contains(req.URL.Path, "aaa1") {
				return http.StatusInternalServerError
			}
			return http.StatusNoContent
		}, "shop-db-1: docker: status 500: boom\nstopped shop-web-1", "1 of 2 containers failed",
			[]string{"POST /containers/aaa1/stop?t=10", "POST /containers/bbb2/stop?t=10"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &stackRecorder{}
			d := newTestDocker(t, rec.handler(t, fixtures, tt.answer))
			call := map[string]func(context.Context, string) (string, error){
				"start": d.StartStack, "stop": d.StopStack, "restart": d.RestartStack,
			}[tt.verb]
			out, err := call(context.Background(), "shop")
			if out != tt.wantOut {
				t.Errorf("output = %q, want %q", out, tt.wantOut)
			}
			if tt.wantErr == "" && err != nil {
				t.Errorf("err = %v, want none", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want it to say %q", err, tt.wantErr)
			}
			requests, lists := rec.seen()
			sort.Strings(requests)
			if !slices.Equal(requests, tt.wantReqs) {
				t.Errorf("requests = %q, want %q", requests, tt.wantReqs)
			}
			if !slices.Equal(lists, []string{"/containers/json?all=1"}) {
				t.Errorf("list requests = %q, want one unfiltered list", lists)
			}
			for _, line := range append(requests, lists...) {
				if strings.Contains(line, "shop") {
					t.Errorf("request line %q carries the project name", line)
				}
			}
		})
	}
}

func TestDockerStackSelection(t *testing.T) {
	tests := []struct {
		name     string
		fixtures []stackFixture
		project  string
		wantOut  string
		wantErr  string
	}{
		{"a label past the 64th is still selected", []stackFixture{{id: "aaa1", name: "web", project: "shop", labels: 70}},
			"shop", "stopped web", ""},
		{"an underscore name is acted on", []stackFixture{{id: "aaa1", name: "web", project: "my_app"}},
			"my_app", "stopped web", ""},
		{"no container of the project", []stackFixture{{id: "aaa1", name: "web", project: "blog"}},
			"shop", "", "no containers in stack shop"},
		{"a project that is a prefix of another is not it", []stackFixture{{id: "aaa1", name: "web", project: "shop-2"}},
			"shop", "", "no containers in stack shop"},
		{"a name Docker would treat as a filter is refused", nil, `shop","x":["y`, "", model.ErrInvalidName.Error()},
		{"a flag is refused", nil, "--force", "", model.ErrInvalidName.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &stackRecorder{}
			d := newTestDocker(t, rec.handler(t, tt.fixtures, nil))
			out, err := d.StopStack(context.Background(), tt.project)
			if out != tt.wantOut {
				t.Errorf("output = %q, want %q", out, tt.wantOut)
			}
			if tt.wantErr == "" && err != nil {
				t.Errorf("err = %v, want none", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want it to say %q", err, tt.wantErr)
			}
			if requests, lists := rec.seen(); errors.Is(err, model.ErrInvalidName) && len(lists)+len(requests) != 0 {
				t.Errorf("an invalid name made requests: %q %q", lists, requests)
			}
		})
	}
}

func TestDockerStackActsFourAtATime(t *testing.T) {
	var fixtures []stackFixture
	for i := 0; i < 10; i++ {
		fixtures = append(fixtures, stackFixture{id: fmt.Sprintf("id%02d", i), name: fmt.Sprintf("web-%02d", i), project: "shop"})
	}
	var inFlight, peak atomic.Int32
	rec := &stackRecorder{}
	d := newTestDocker(t, rec.handler(t, fixtures, func(*http.Request) int {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		return http.StatusNoContent
	}))
	out, err := d.StartStack(context.Background(), "shop")
	if err != nil || strings.Count(out, "started ") != 10 {
		t.Fatalf("out, err = %q, %v, want ten started lines", out, err)
	}
	if got := peak.Load(); got != 4 {
		t.Errorf("peak requests in flight = %d, want 4", got)
	}
}

func TestDockerStackDeadline(t *testing.T) {
	var fixtures []stackFixture
	for i := 0; i < 6; i++ {
		fixtures = append(fixtures, stackFixture{id: fmt.Sprintf("id%02d", i), name: fmt.Sprintf("web-%02d", i), project: "shop"})
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	rec := &stackRecorder{}
	d := newTestDocker(t, rec.handler(t, fixtures, func(req *http.Request) int {
		select {
		case <-release:
		case <-req.Context().Done():
		}
		return http.StatusNoContent
	}))
	d.stackDeadline = 100 * time.Millisecond
	start := time.Now()
	out, err := d.StopStack(context.Background(), "shop")
	if time.Since(start) > 2*time.Second {
		t.Errorf("returned after %s, want inside the deadline", time.Since(start))
	}
	want := "no answer: web-00\nno answer: web-01\nno answer: web-02\nno answer: web-03\nnot reached: web-04\nnot reached: web-05"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if err == nil {
		t.Error("err = nil, want a failure")
	}
	if requests, _ := rec.seen(); len(requests) > 4 {
		t.Errorf("requests = %d, want at most 4 sent", len(requests))
	}
}

func TestDockerStackRefusesItsOwnProject(t *testing.T) {
	const ownID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const otherID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	fixtures := []stackFixture{
		{id: ownID, name: "machinator-agent", project: "ops"},
		{id: "aaa1", name: "ops-db-1", project: "ops"},
		{id: otherID, name: "shop-web-1", project: "shop"},
		{id: "bbb1", name: "vpn-1", project: "net", netMode: "bridge"},
		{id: strings.Repeat("a", 64), name: "agent-1", project: "ops2", netMode: "container:machinator-agent"},
		{id: strings.Repeat("b", 64), name: "jobs-1", project: "jobs", netMode: "container:" + ownID},
		{id: strings.Repeat("c", 64), name: "side-1", project: "side", netMode: "container:" + ownID[:12]},
		{id: strings.Repeat("d", 64), name: "other-1", project: "elsewhere", netMode: "container:somebody-else"},
	}
	tests := []struct {
		name      string
		verb      string
		mountinfo string
		project   string
		refused   bool
		wantReqs  int
	}{
		{"stop of the own project", "stop", "container", "ops", true, 0},
		{"restart of the own project", "restart", "container", "ops", true, 0},
		{"start of the own project", "start", "container", "ops", false, 2},
		{"stop of another project", "stop", "container", "shop", false, 1},
		{"stop of the own project with no path", "stop", "", "ops", false, 2},
		{"stop of the stack of a container sharing its network, by name", "stop", "container", "ops2", true, 0},
		{"restart of the stack of a container sharing its network, by id", "restart", "container", "jobs", true, 0},
		{"stop of the stack of a container sharing its network, by id prefix", "stop", "container", "side", true, 0},
		{"stop of a stack sharing another container's network", "stop", "container", "elsewhere", false, 1},
		{"start of the stack of a container sharing its network", "start", "container", "ops2", false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &stackRecorder{}
			d := newTestDocker(t, rec.handler(t, fixtures, nil))
			if tt.mountinfo != "" {
				d.RefuseOwnContainer("testdata/mountinfo/" + tt.mountinfo)
			}
			call := map[string]func(context.Context, string) (string, error){
				"start": d.StartStack, "stop": d.StopStack, "restart": d.RestartStack,
			}[tt.verb]
			_, err := call(context.Background(), tt.project)
			if tt.refused {
				if !errors.Is(err, ErrOwnStack) || err.Error() != "refused: the agent's own stack" {
					t.Errorf("err = %v, want ErrOwnStack", err)
				}
			} else if err != nil {
				t.Errorf("err = %v, want none", err)
			}
			requests, lists := rec.seen()
			if len(requests) != tt.wantReqs {
				t.Errorf("act requests = %d (%q), want %d", len(requests), requests, tt.wantReqs)
			}
			if len(lists) != 1 {
				t.Errorf("list requests = %d, want only the one list", len(lists))
			}
		})
	}
}

func TestDockerStatsHealth(t *testing.T) {
	stats, err := os.ReadFile("testdata/docker_stats.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	tests := []struct {
		name    string
		inspect string // fixture; empty answers 500
		want    string
		wantErr bool
	}{
		{"unhealthy", "docker_inspect_unhealthy.json", "unhealthy", false},
		{"healthy", "docker_inspect_healthy.json", "healthy", false},
		{"starting", "docker_inspect_starting.json", "starting", false},
		{"no Health object", "docker_inspect.json", "none", false},
		{"Health status none", "docker_inspect_health_none.json", "none", false},
		{"inspect fails", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var inspects int32
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/stats"):
					w.Write(stats)
				case strings.HasSuffix(r.URL.Path, "/json") && r.URL.Path != "/containers/json":
					atomic.AddInt32(&inspects, 1)
					if tt.inspect == "" {
						http.Error(w, "boom", http.StatusInternalServerError)
						return
					}
					body, err := os.ReadFile("testdata/" + tt.inspect)
					if err != nil {
						t.Errorf("read fixture: %v", err)
					}
					w.Write(body)
				default:
					t.Errorf("unexpected path %q: the list call must not be made", r.URL.Path)
				}
			})
			_, got, err := d.Stats(context.Background(), "web")
			if (err != nil) != tt.wantErr {
				t.Fatalf("Stats() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got.Health != tt.want {
				t.Errorf("health = %q, want %q", got.Health, tt.want)
			}
			if n := atomic.LoadInt32(&inspects); n != 1 {
				t.Errorf("inspect requests = %d, want exactly 1", n)
			}
		})
	}
}

// TestDockerListStatusIsNotParsed: a list Status of "Up 3 hours (healthy)" is prose, and the container's Health
// stays empty -- it comes from the inspect alone.
func TestDockerListStatusIsNotParsed(t *testing.T) {
	list, err := os.ReadFile("testdata/docker_containers_healthy_status.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	stats, err := os.ReadFile("testdata/docker_stats.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	inspect, err := os.ReadFile("testdata/docker_inspect.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			w.Write(list)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			w.Write(stats)
		default:
			w.Write(inspect)
		}
	})
	containers, err := d.Containers(context.Background())
	if err != nil || len(containers) != 1 {
		t.Fatalf("Containers() = %+v, %v, want one container", containers, err)
	}
	if !strings.Contains(containers[0].Status, "(healthy)") || containers[0].Health != "" {
		t.Errorf("container = %+v, want a (healthy) Status and an empty Health", containers[0])
	}
	if _, got, err := d.Stats(context.Background(), "web"); err != nil || got.Health != "none" {
		t.Errorf("Stats() health = %q, %v, want none: the inspect carries no health check", got.Health, err)
	}
}

func TestDockerExit(t *testing.T) {
	tests := []struct {
		name    string
		inspect string
		list    string // the list Status text, which is never read
		want    model.ContainerExit
		wantErr bool
	}{
		{"zero, no policy in the inspect", "docker_inspect_exited_0.json", "Exited (0) 3 hours ago",
			model.ContainerExit{RestartPolicy: "no"}, false},
		{"zero under always", "docker_inspect_exited_0_always.json", "Exited (0) 3 hours ago",
			model.ContainerExit{Code: 0, RestartPolicy: "always"}, false},
		{"one under on-failure", "docker_inspect_exited_1_on_failure.json", "Exited (1) 3 hours ago",
			model.ContainerExit{Code: 1, RestartPolicy: "on-failure"}, false},
		{"one", "docker_inspect_exited_1.json", "Exited (1) 3 hours ago",
			model.ContainerExit{Code: 1, RestartPolicy: "no"}, false},
		{"the list says 0, the inspect says 1", "docker_inspect_exited_1.json", "Exited (0) 3 hours ago",
			model.ContainerExit{Code: 1, RestartPolicy: "no"}, false},
		{"inspect fails", "", "", model.ContainerExit{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path != "/containers/migrate/json" {
					t.Errorf("path = %q, want only the inspect", r.URL.Path)
				}
				if tt.inspect == "" {
					http.Error(w, "boom", http.StatusInternalServerError)
					return
				}
				body, err := os.ReadFile("testdata/" + tt.inspect)
				if err != nil {
					t.Errorf("read fixture: %v", err)
				}
				w.Write(body)
			})
			got, err := d.Exit(context.Background(), "migrate")
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("Exit() = %+v, %v, want %+v, error %v", got, err, tt.want, tt.wantErr)
			}
			if requests != 1 {
				t.Errorf("requests = %d, want the one inspect", requests)
			}
		})
	}
	t.Run("an invalid name is refused before any request", func(t *testing.T) {
		called := false
		d := newTestDocker(t, func(http.ResponseWriter, *http.Request) { called = true })
		if _, err := d.Exit(context.Background(), "bad;name"); !errors.Is(err, model.ErrInvalidName) || called {
			t.Errorf("err = %v, called = %v, want ErrInvalidName and no request", err, called)
		}
	})
}

// TestDockerStatsRestartPolicy covers the policy a running container's inspect answers, an unset one included: Docker
// spells it as an empty name, which would otherwise read as not known.
func TestDockerStatsRestartPolicy(t *testing.T) {
	stats, err := os.ReadFile("testdata/docker_stats.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	tests := []struct{ name, inspect, want string }{
		{"unless-stopped", `{"HostConfig":{"RestartPolicy":{"Name":"unless-stopped"}}}`, "unless-stopped"},
		{"no", `{"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, "no"},
		{"an empty name", `{"HostConfig":{"RestartPolicy":{"Name":""}}}`, "no"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/stats") {
					w.Write(stats)
					return
				}
				io.WriteString(w, tt.inspect)
			})
			_, got, err := d.Stats(context.Background(), "web")
			if err != nil {
				t.Fatalf("Stats: %v", err)
			}
			if got.RestartPolicy != tt.want {
				t.Errorf("restart policy = %q, want %q", got.RestartPolicy, tt.want)
			}
		})
	}
}
