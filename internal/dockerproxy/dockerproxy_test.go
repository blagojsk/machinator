package dockerproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// upstream records every request made of the fake Docker.
type upstream struct {
	handle func(w http.ResponseWriter, r *http.Request)
	mu     sync.Mutex
	seen   []string
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	entry := r.Method + " " + r.URL.RequestURI()
	if len(body) > 0 {
		entry += " body=" + string(body)
	}
	if r.Header.Get("X-Caller") != "" {
		entry += " caller-header"
	}
	u.seen = append(u.seen, entry)
	u.mu.Unlock()
	u.handle(w, r)
}

func (u *upstream) requests() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.seen)
}

func dialTo(srv *httptest.Server) collect.Dial {
	address := srv.Listener.Addr().String()
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", address)
	}
}

func proxyTo(t *testing.T, handle func(http.ResponseWriter, *http.Request)) (*httptest.Server, *upstream,
	*syncBuffer) {
	t.Helper()
	u := &upstream{handle: handle}
	daemon := httptest.NewServer(u)
	t.Cleanup(daemon.Close)
	log := &syncBuffer{}
	proxy := httptest.NewServer(Handler(collect.DockerUpstream(dialTo(daemon)),
		slog.New(slog.NewTextHandler(log, nil))))
	t.Cleanup(proxy.Close)
	return proxy, u, log
}

func send(t *testing.T, proxy *httptest.Server, method, target string, body string,
	header http.Header) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, proxy.URL+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(got)
}

func TestForwarded(t *testing.T) {
	tests := []struct {
		name, target, upstream, answer, want string
	}{
		{"ping", "/_ping", "GET /_ping", "OK", "OK"},
		{"list", "/containers/json?all=1", "GET /containers/json?all=1", "[]", "[]"},
		{"inspect", "/containers/web_1.a-b/json", "GET /containers/web_1.a-b/json", "{}",
			`{"RestartCount":0,"State":{"ExitCode":0,"Health":null},"HostConfig":{"RestartPolicy":{"Name":""}}}`},
		{"stats", "/containers/web/stats?stream=false&one-shot=true",
			"GET /containers/web/stats?one-shot=true&stream=false", `{"a":1}`, `{"a":1}`},
		{"stats without one-shot", "/containers/web/stats?stream=false", "GET /containers/web/stats?stream=false",
			"{}", "{}"},
		{"logs", "/containers/web/logs?stdout=1&stderr=1&tail=5&since=9&follow=1",
			"GET /containers/web/logs?follow=1&since=9&stderr=1&stdout=1&tail=5", "line\n", "line\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy, u, _ := proxyTo(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tt.answer) })
			resp, body := send(t, proxy, http.MethodGet, tt.target, "a request body", http.Header{"X-Caller": {"1"}})
			if resp.StatusCode != http.StatusOK || body != tt.want {
				t.Errorf("answer = %d %q, want 200 %q", resp.StatusCode, body, tt.want)
			}
			if got := u.requests(); !slices.Equal(got, []string{tt.upstream}) {
				t.Errorf("upstream saw %q, want %q", got, tt.upstream)
			}
			if got := resp.Header.Get(collect.ProxyHeader); (got == "read-only") != (tt.name == "ping") {
				t.Errorf("%s = %q", collect.ProxyHeader, got)
			}
		})
	}
}

func TestUpstreamStatus(t *testing.T) {
	tests := []struct{ name, target, want string }{
		{"a passed answer", "/containers/web/logs", "no SENTINEL here"},
		{"an inspect", "/containers/web/json", `{"message":"docker answered 404"}`},
		{"a list", "/containers/json", `{"message":"docker answered 404"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy, _, _ := proxyTo(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, "no SENTINEL here")
			})
			resp, body := send(t, proxy, http.MethodGet, tt.target, "", nil)
			if resp.StatusCode != http.StatusNotFound || body != tt.want {
				t.Errorf("answer = %d %q", resp.StatusCode, body)
			}
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	proxy, u, _ := proxyTo(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/images/json", http.StatusMovedPermanently)
	})
	proxy.Client().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	send(t, proxy, http.MethodGet, "/_ping", "", nil)
	if got := u.requests(); !slices.Equal(got, []string{"GET /_ping"}) {
		t.Errorf("upstream saw %q", got)
	}
}

func TestRefused(t *testing.T) {
	const get, post = http.MethodGet, http.MethodPost
	upgrade := http.Header{"Upgrade": {"tcp"}, "Connection": {"Upgrade"}}
	tests := []struct {
		name, method, target string
		header               http.Header
	}{
		{"restart", post, "/containers/web/restart?t=10", nil},
		{"start", post, "/containers/web/start", nil},
		{"stop", post, "/containers/web/stop", nil},
		{"kill", post, "/containers/web/kill", nil},
		{"create", post, "/containers/create", nil},
		{"exec create", post, "/containers/db/exec", nil},
		{"exec start", post, "/exec/abc/start", nil},
		{"post on a read path", post, "/containers/json", nil},
		{"delete", http.MethodDelete, "/containers/web", nil},
		{"delete on a read path", http.MethodDelete, "/containers/web/json", nil},
		{"put archive", http.MethodPut, "/containers/web/archive?path=/etc", nil},
		{"head ping", http.MethodHead, "/_ping", nil},
		{"options", http.MethodOptions, "/_ping", nil},
		{"archive", get, "/containers/web/archive?path=/etc", nil},
		{"export", get, "/containers/web/export", nil},
		{"top", get, "/containers/web/top", nil},
		{"attach", get, "/containers/web/attach/ws", nil},
		{"changes", get, "/containers/web/changes", nil},
		{"exec inspect", get, "/exec/abc/json", nil},
		{"images", get, "/images/json", nil},
		{"volumes", get, "/volumes", nil},
		{"networks", get, "/networks", nil},
		{"secrets", get, "/secrets", nil},
		{"swarm", get, "/swarm", nil},
		{"events", get, "/events", nil},
		{"info", get, "/info", nil},
		{"version", get, "/version", nil},
		{"versioned path", get, "/v1.44/containers/json", nil},
		{"trailing slash", get, "/containers/json/", nil},
		{"doubled slash", get, "//containers/json", nil},
		{"ref with a slash", get, "/containers/a/b/json", nil},
		{"ref with an encoded slash", get, "/containers/a%2Fb/json", nil},
		{"ref that is dot dot", get, "/containers/../json", nil},
		{"ref with an encoded dot dot", get, "/containers/%2E%2E/json", nil},
		{"ref that starts with a dot", get, "/containers/.a/json", nil},
		{"key outside its row", get, "/containers/json?all=1&filters=x", nil},
		{"key on a row without keys", get, "/containers/web/json?size=1", nil},
		{"ping with a key", get, "/_ping?x=1", nil},
		{"key twice", get, "/containers/json?all=1&all=0", nil},
		{"malformed query", get, "/containers/json?all=1;size=1", nil},
		{"bad escape in the query", get, "/containers/json?all=%zz", nil},
		{"stats streaming", get, "/containers/web/stats?stream=true", nil},
		{"stats with no query", get, "/containers/web/stats", nil},
		{"stats with one-shot alone", get, "/containers/web/stats?one-shot=true", nil},
		{"stats with stream twice", get, "/containers/web/stats?stream=false&stream=true", nil},
		{"upgrade", get, "/containers/web/logs", upgrade},
		{"empty upgrade header", get, "/_ping", http.Header{"Upgrade": {""}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy, u, log := proxyTo(t, func(http.ResponseWriter, *http.Request) {})
			header := http.Header{"X-Caller": {"HEADERSECRET"}}
			for k, v := range tt.header {
				header[k] = v
			}
			resp, body := send(t, proxy, tt.method, tt.target, "BODYSECRET", header)
			want := `{"message":"refused by machinator docker-proxy: read-only"}`
			if tt.method == http.MethodHead {
				want = ""
			}
			if resp.StatusCode != http.StatusForbidden || body != want {
				t.Errorf("answer = %d %q", resp.StatusCode, body)
			}
			if got := u.requests(); len(got) != 0 {
				t.Errorf("upstream saw %q", got)
			}
			line := log.String()
			path, query, _ := strings.Cut(tt.target, "?")
			if strings.Count(line, "\n") != 1 || !strings.Contains(line, "method="+tt.method) ||
				!strings.Contains(line, path) {
				t.Errorf("log = %q", line)
			}
			for _, absent := range []string{"BODYSECRET", "HEADERSECRET", "X-Caller", query} {
				if absent != "" && strings.Contains(line, absent) {
					t.Errorf("log holds %q: %q", absent, line)
				}
			}
		})
	}
}

// keys lists every key of a decoded answer as a dotted path.
func keys(prefix string, v any, into map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			into[prefix+k] = true
			if k != "Labels" {
				keys(prefix+k+".", child, into)
			}
		}
	case []any:
		for _, child := range v {
			keys(prefix, child, into)
		}
	}
}

func TestAnswersAreCut(t *testing.T) {
	const inspect = `{"Id":"abc","RestartCount":3,"Args":["SENTINEL-args"],"Path":"SENTINEL-path",
		"Config":{"Env":["P=SENTINEL-env"],"Cmd":["SENTINEL-cmd"],"Entrypoint":["SENTINEL-entry"],
			"Healthcheck":{"Test":["SENTINEL-health"]},"Labels":{"l":"SENTINEL-label"}},
		"State":{"ExitCode":7,"Pid":5,"Health":{"Status":"unhealthy","Log":[{"Output":"SENTINEL-log"}]}},
		"HostConfig":{"Binds":["SENTINEL-bind"],"RestartPolicy":{"Name":"always","MaximumRetryCount":2}}}`
	const list = `[{"Id":"abc","Names":["/web"],"Image":"img","State":"running","Status":"Up","Created":5,
		"Labels":{"com.docker.compose.project":"shop","x":"y"},"Command":"SENTINEL-command",
		"Mounts":[{"Source":"SENTINEL-mount"}],"Ports":[],"HostConfig":{"NetworkMode":"bridge","Binds":["SENTINEL-b"]}}]`
	tests := []struct {
		name, target, answer, want string
		keys                       []string
	}{
		{"inspect", "/containers/web/json", inspect,
			`{"RestartCount":3,"State":{"ExitCode":7,"Health":{"Status":"unhealthy"}},` +
				`"HostConfig":{"RestartPolicy":{"Name":"always"}}}`,
			[]string{"RestartCount", "State", "State.ExitCode", "State.Health", "State.Health.Status", "HostConfig",
				"HostConfig.RestartPolicy", "HostConfig.RestartPolicy.Name"}},
		{"list", "/containers/json?all=1", list,
			`[{"Id":"abc","Names":["/web"],"Image":"img","State":"running","Status":"Up","Created":5,` +
				`"Labels":{"com.docker.compose.project":"shop","x":"y"},"HostConfig":{"NetworkMode":"bridge"}}]`,
			[]string{"Id", "Names", "Image", "State", "Status", "Created", "Labels", "HostConfig",
				"HostConfig.NetworkMode"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy, _, _ := proxyTo(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tt.answer) })
			resp, body := send(t, proxy, http.MethodGet, tt.target, "", nil)
			if resp.StatusCode != http.StatusOK || body != tt.want {
				t.Errorf("answer = %d %s\nwant %s", resp.StatusCode, body, tt.want)
			}
			if strings.Contains(body, "SENTINEL") {
				t.Errorf("a secret passed: %s", body)
			}
			var decoded any
			if err := json.Unmarshal([]byte(body), &decoded); err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			keys("", decoded, got)
			for k := range got {
				if !slices.Contains(tt.keys, k) {
					t.Errorf("key %q passed", k)
				}
			}
		})
	}
}

func TestBadGateway(t *testing.T) {
	for _, tt := range []struct{ name, target, answer string }{
		{"a list that does not decode", "/containers/json", `{"Env":"SENTINEL"}`},
		{"an inspect that does not decode", "/containers/web/json", `SENTINEL`},
		{"an inspect cut short", "/containers/web/json", `{"RestartCount":1,"Env":"SENTINEL"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			proxy, _, log := proxyTo(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tt.answer) })
			resp, body := send(t, proxy, http.MethodGet, tt.target, "", nil)
			if resp.StatusCode != http.StatusBadGateway || strings.Contains(body+log.String(), "SENTINEL") {
				t.Errorf("answer = %d %q, log %q", resp.StatusCode, body, log)
			}
		})
	}
	for _, target := range []string{"/_ping", "/containers/json?all=1", "/containers/web/logs"} {
		t.Run("nothing listens for "+target, func(t *testing.T) {
			daemon := httptest.NewServer(http.NotFoundHandler())
			dial := dialTo(daemon)
			daemon.Close()
			proxy := httptest.NewServer(Handler(collect.DockerUpstream(dial), slog.New(slog.DiscardHandler)))
			defer proxy.Close()
			resp, _ := send(t, proxy, http.MethodGet, target, "", nil)
			if resp.StatusCode != http.StatusBadGateway {
				t.Errorf("status = %d", resp.StatusCode)
			}
		})
	}
}

func TestFollowedLogArrivesAsItIsWritten(t *testing.T) {
	release := make(chan struct{})
	proxy, _, _ := proxyTo(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-release
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxy.URL+"/containers/web/logs?follow=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "first\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}
}

type narrowed struct{ *collect.Docker }

func (d narrowed) Logs(ctx context.Context, name string, lines int, since, match string) (string, error) {
	return d.Docker.Logs(ctx, name, lines, collect.LogOptions{Since: since, Match: match})
}

func (d narrowed) Tail(ctx context.Context, name string, lines int, since, match string, w io.Writer) error {
	return d.Docker.Tail(ctx, name, lines, collect.LogOptions{Since: since, Match: match}, w)
}

type host struct{}

func (host) Info(string) model.HostInfo          { return model.HostInfo{} }
func (host) Sample(time.Time) model.Sample       { return model.Sample{} }
func (host) Processes(time.Time) []model.Process { return nil }
func (host) Listeners() []model.Listener         { return nil }

// TestTheCollectorThroughTheProxy runs the agent's own collector against a fake daemon through the proxy, so an
// endpoint the collector gains and the table lacks fails here.
func TestTheCollectorThroughTheProxy(t *testing.T) {
	proxy, _, log := proxyTo(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			_, _ = io.WriteString(w, `[{"Id":"aaa","Names":["/web"],"State":"running"},
				{"Id":"bbb","Names":["/job"],"State":"exited","Labels":{"com.docker.compose.project":"shop"}}]`)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			_, _ = io.WriteString(w, `{"memory_stats":{"usage":100,"limit":200}}`)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = io.WriteString(w, `{"State":{"ExitCode":3,"Health":{"Status":"healthy"}}}`)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			_, _ = io.WriteString(w, "a log line\n")
		default:
			_, _ = io.WriteString(w, "OK")
		}
	})
	docker := collect.NewDocker(dialTo(proxy)).RequireReadOnlyProxy("s", slog.New(slog.DiscardHandler))
	c := agent.Collectors{Host: host{}, Docker: narrowed{docker}, MonitorOnly: true}
	ctx := context.Background()

	report := agent.BuildReport(ctx, "v", c, slog.New(slog.DiscardHandler))
	if !report.Docker || report.ContainersFailed || len(report.Containers) != 2 {
		t.Fatalf("report = %+v", report)
	}
	if len(report.ContainerSamples) != 1 || report.ContainerSamples[0].MemUsed != 100 ||
		report.Containers[0].Health != "healthy" {
		t.Errorf("samples = %+v, containers = %+v", report.ContainerSamples, report.Containers)
	}
	if code := report.Containers[1].ExitCode; code == nil || *code != 3 {
		t.Errorf("exit code = %v", code)
	}
	if out, err := docker.Logs(ctx, "web", 10, collect.LogOptions{Since: "1h"}); err != nil || out != "a log line" {
		t.Errorf("Logs = %q, %v", out, err)
	}
	var tailed bytes.Buffer
	if err := docker.Tail(ctx, "web", 10, collect.LogOptions{Since: "1h"}, &tailed); err != nil ||
		tailed.String() != "a log line\n" {
		t.Errorf("Tail = %q, %v", tailed.String(), err)
	}
	if strings.Contains(log.String(), "refused") {
		t.Errorf("the collector was refused: %s", log)
	}
}
