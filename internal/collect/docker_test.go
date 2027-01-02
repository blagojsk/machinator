package collect

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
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

func TestDockerLogsOtherError(t *testing.T) {
	d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("disk full"))
	})

	_, err := d.Logs(context.Background(), "web", 10, LogOptions{})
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
