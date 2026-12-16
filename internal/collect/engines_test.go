package collect

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// fixtureRows reads a testdata/engines file: one row per line, fields split on a bar.
func fixtureRows(t *testing.T, name string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "engines", name))
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		rows = append(rows, strings.Split(line, "|"))
	}
	return rows
}

func fixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "engines", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// fakeQueryer answers every query from a queue of fixture rows and records the SQL it was asked.
type fakeQueryer struct {
	mu      sync.Mutex
	answers [][][]string
	err     error
	sql     []string
}

func (f *fakeQueryer) Query(_ context.Context, sql string) ([][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sql = append(f.sql, sql)
	if f.err != nil {
		return nil, f.err
	}
	if len(f.answers) == 0 {
		return nil, errors.New("fake: nothing queued")
	}
	rows := f.answers[0]
	if len(f.answers) > 1 {
		f.answers = f.answers[1:]
	}
	return rows, nil
}

type fakeGetter struct {
	mu   sync.Mutex
	body []byte
	err  error
	urls []string
}

func (f *fakeGetter) Get(_ context.Context, url string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, url)
	return f.body, f.err
}

func TestCollectPostgreSQL(t *testing.T) {
	ctx := context.Background()
	t.Run("a primary's sample, and the interval's ratio on the second", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt"),
			fixtureRows(t, "postgresql_primary_next.txt")}}
		first, reading, err := collectPostgreSQL(ctx, q, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := model.PostgreSQLSample{ConnectionsUsed: 12, ConnectionsMax: 100, DatabaseBytes: 73400320,
			XactCommit: 91822, XactRollback: 14, LongestQuerySeconds: 0.4}
		if *first != want {
			t.Errorf("first sample = %+v, want %+v (no ratio on the first)", *first, want)
		}
		second, _, err := collectPostgreSQL(ctx, q, &reading)
		if err != nil {
			t.Fatal(err)
		}
		if second.CacheHitRatio == nil || *second.CacheHitRatio != 0.9 || second.XactCommit != 92000 {
			t.Errorf("second sample = %+v, want the interval's ratio 0.9", *second)
		}
	})
	t.Run("a replica reports its lag", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_replica.txt")}}
		got, _, err := collectPostgreSQL(ctx, q, nil)
		if err != nil || !got.IsReplica || got.ReplicationLagSeconds != 3.25 {
			t.Errorf("replica = %+v, %v", got, err)
		}
	})
	t.Run("nothing active gives longest_query_seconds 0", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_idle.txt")}}
		got, _, err := collectPostgreSQL(ctx, q, nil)
		if err != nil || got.LongestQuerySeconds != 0 || got.IsReplica || got.ReplicationLagSeconds != 0 {
			t.Errorf("idle = %+v, %v", got, err)
		}
	})
	t.Run("an interval with no block traffic has no ratio", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt"),
			fixtureRows(t, "postgresql_primary_next.txt"), fixtureRows(t, "postgresql_primary_next.txt")}}
		_, r1, _ := collectPostgreSQL(ctx, q, nil)
		_, r2, _ := collectPostgreSQL(ctx, q, &r1)
		third, _, err := collectPostgreSQL(ctx, q, &r2)
		if err != nil || third.CacheHitRatio != nil {
			t.Errorf("third = %+v, %v; want no ratio, not the previous one", third, err)
		}
	})
	t.Run("counters that went back have no ratio", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary_next.txt"),
			fixtureRows(t, "postgresql_primary.txt")}}
		_, r1, _ := collectPostgreSQL(ctx, q, nil)
		second, _, err := collectPostgreSQL(ctx, q, &r1)
		if err != nil || second.CacheHitRatio != nil {
			t.Errorf("second = %+v, %v; want no ratio after a counter reset", second, err)
		}
	})
	t.Run("a malformed answer is an error", func(t *testing.T) {
		for name, rows := range map[string][][]string{
			"no rows": nil, "short row": {{"1", "2"}}, "not a number": {{"x", "1", "1", "1", "1", "1", "1", "false", "0", "0"}}} {
			q := &fakeQueryer{answers: [][][]string{rows}}
			if _, _, err := collectPostgreSQL(ctx, q, nil); err == nil {
				t.Errorf("%s: no error", name)
			}
		}
	})
}

func TestCollectNginx(t *testing.T) {
	ctx := context.Background()
	t.Run("a real stub_status body", func(t *testing.T) {
		g := &fakeGetter{body: fixtureBytes(t, "stub_status.txt")}
		got, err := collectNginx(ctx, g, "http://127.0.0.1/nginx_status")
		want := model.NginxSample{ActiveConnections: 291, Accepted: 16630948, Handled: 16630948,
			Requests: 31070465, Reading: 6, Writing: 179, Waiting: 106}
		if err != nil || *got != want {
			t.Errorf("sample = %+v, %v; want %+v", got, err, want)
		}
		if !slices.Equal(g.urls, []string{"http://127.0.0.1/nginx_status"}) {
			t.Errorf("fetched %v, want the target's URL", g.urls)
		}
	})
	for name, g := range map[string]*fakeGetter{
		"a refusal":      {err: errors.New("connection refused")},
		"a 403 or a 404": {err: errors.New("status 404")},
		"not the format": {body: fixtureBytes(t, "not_status.txt")},
		"a truncated":    {body: fixtureBytes(t, "stub_status_truncated.txt")},
		"an empty body":  {},
	} {
		t.Run(name+" is an error the collector reads as absence", func(t *testing.T) {
			if got, err := collectNginx(ctx, g, "http://x/"); err == nil || got != nil {
				t.Errorf("got %+v, %v; want an error", got, err)
			}
		})
	}
}

type fakeExec struct {
	argv [][]string
	out  string
	err  error
}

func (f *fakeExec) ExecCommand(_ context.Context, container string, argv []string) (string, error) {
	f.argv = append(f.argv, append([]string{container}, argv...))
	return f.out, f.err
}

func TestPsqlQueryer(t *testing.T) {
	t.Run("the argv is exactly psql with the user and the constant", func(t *testing.T) {
		x := &fakeExec{out: "12\x1f100\n"}
		q := psqlQueryer{exec: x, container: "machinator-db-0a1b2c3d", user: "orders"}
		rows, err := q.Query(context.Background(), postgreSQLQuery)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"machinator-db-0a1b2c3d", "psql", "-X", "-At", "-F", "\x1f", "-U", "orders", "-d", "orders",
			"-c", postgreSQLQuery}
		if len(x.argv) != 1 || !slices.Equal(x.argv[0], want) {
			t.Errorf("exec = %q, want %q", x.argv, want)
		}
		if len(rows) != 1 || !slices.Equal(rows[0], []string{"12", "100"}) {
			t.Errorf("rows = %q", rows)
		}
	})
	t.Run("a user that fails ValidName never reaches the exec", func(t *testing.T) {
		for _, user := range []string{"", "-x", "a b", "a;b", "a'b"} {
			x := &fakeExec{}
			q := psqlQueryer{exec: x, container: "machinator-db-0a1b2c3d", user: user}
			if _, err := q.Query(context.Background(), postgreSQLQuery); err == nil || len(x.argv) != 0 {
				t.Errorf("user %q: err %v, %d execs", user, err, len(x.argv))
			}
		}
	})
}

func TestHTTPGetter(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, "hello")
		case "/long":
			fmt.Fprint(w, strings.Repeat("x", 10000))
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()
	var dialed []string
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, address)
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	}
	g := newHTTPGetter(dial)
	ctx := context.Background()

	body, err := g.Get(ctx, "http://nginx.internal:81/ok")
	if err != nil || string(body) != "hello" {
		t.Fatalf("Get = %q, %v", body, err)
	}
	if !slices.Equal(dialed, []string{"nginx.internal:81"}) {
		t.Errorf("dialled %v, want the URL's host and port through the injected dial", dialed)
	}
	if long, err := g.Get(ctx, "http://nginx.internal/long"); err != nil || len(long) != 4096 {
		t.Errorf("a long body = %d bytes, %v; want 4096", len(long), err)
	}
	before := hits.Load()
	if _, err := g.Get(ctx, "http://nginx.internal/redirect"); err == nil {
		t.Error("a redirect was followed")
	}
	if hits.Load()-before != 1 {
		t.Errorf("a redirect made %d requests, want 1", hits.Load()-before)
	}
	if _, err := g.Get(ctx, "http://nginx.internal/forbidden"); err == nil {
		t.Error("a 403 was not an error")
	}
}

func TestParseNginxStatusSentences(t *testing.T) {
	if _, ok := parseStubStatus([]byte("Active connections: 1 \nserver accepts handled requests\n 1 1 1 \nReading: 0 Writing: 1 Waiting: 0 \n")); !ok {
		t.Error("a minimal body was refused")
	}
}

// ratioOf is a sample's cache hit ratio, -1 when it has none.
func ratioOf(s model.EngineSample) float64 {
	if s.PostgreSQL == nil || s.PostgreSQL.CacheHitRatio == nil {
		return -1
	}
	return *s.PostgreSQL.CacheHitRatio
}

func TestEnginesLifecycle(t *testing.T) {
	ctx := context.Background()
	pgSpec := model.EngineTargetSpec{ID: "11111111", Kind: model.EngineKindPostgreSQL, Name: "orders",
		Container: "machinator-db-0a1b2c3d", User: "orders"}
	ngSpec := model.EngineTargetSpec{ID: "22222222", Kind: model.EngineKindNginx, Name: "web", URL: "http://127.0.0.1/x"}
	newEngines := func(q *fakeQueryer, g *fakeGetter) *Engines {
		e := NewEngines(nil, nil)
		e.newQueryer = func(model.EngineTargetSpec) (Queryer, error) { return q, nil }
		e.getter = g
		e.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
		return e
	}

	t.Run("unconfigured it answers nothing", func(t *testing.T) {
		e := newEngines(&fakeQueryer{}, &fakeGetter{})
		if got := e.Collect(ctx); got != nil {
			t.Errorf("Collect = %+v, want nil", got)
		}
		if e.Revision() != "" {
			t.Errorf("Revision = %q, want empty", e.Revision())
		}
	})

	t.Run("one sample per target, in target order", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt")}}
		g := &fakeGetter{body: fixtureBytes(t, "stub_status.txt")}
		e := newEngines(q, g)
		e.Configure(model.EnginesSpec{Revision: "abcd", Targets: []model.EngineTargetSpec{pgSpec, ngSpec}})
		got := e.Collect(ctx)
		if e.Revision() != "abcd" || len(got) != 2 {
			t.Fatalf("revision %q, %d samples", e.Revision(), len(got))
		}
		if got[0].TargetID != "11111111" || !got[0].Present || got[0].PostgreSQL == nil ||
			got[0].Kind != model.EngineKindPostgreSQL || got[0].At.IsZero() {
			t.Errorf("first sample = %+v", got[0])
		}
		if got[1].TargetID != "22222222" || !got[1].Present || got[1].Nginx == nil || got[1].Nginx.Requests != 31070465 {
			t.Errorf("second sample = %+v", got[1])
		}
	})

	t.Run("absence is present false and no error", func(t *testing.T) {
		for name, q := range map[string]*fakeQueryer{
			"no container": {err: fmt.Errorf("exec: %w", ErrNoSuchContainer)},
			"a dial error": {err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}},
		} {
			e := newEngines(q, &fakeGetter{err: errors.New("refused")})
			e.Configure(model.EnginesSpec{Revision: "r", Targets: []model.EngineTargetSpec{pgSpec, ngSpec}})
			got := e.Collect(ctx)
			if len(got) != 2 || got[0].Present || got[0].PostgreSQL != nil || got[1].Present || got[1].Nginx != nil {
				t.Errorf("%s: samples = %+v, want both present false", name, got)
			}
		}
	})

	t.Run("a changed target loses its previous counters", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt"),
			fixtureRows(t, "postgresql_primary_next.txt"), fixtureRows(t, "postgresql_primary_third.txt"),
			fixtureRows(t, "postgresql_primary_third.txt")}}
		e := newEngines(q, &fakeGetter{})
		spec := model.EnginesSpec{Revision: "r1", Targets: []model.EngineTargetSpec{pgSpec}}
		e.Configure(spec)
		e.Collect(ctx)
		if second := e.Collect(ctx); ratioOf(second[0]) != 0.9 {
			t.Fatalf("second ratio = %v, want 0.9", second[0].PostgreSQL.CacheHitRatio)
		}
		same := spec
		same.Revision = "r2"
		e.Configure(same)
		if third := e.Collect(ctx); ratioOf(third[0]) != 0.9 {
			t.Errorf("an unchanged target lost its counters: ratio %v", third[0].PostgreSQL.CacheHitRatio)
		}
		changed := pgSpec
		changed.User = "other"
		e.Configure(model.EnginesSpec{Revision: "r3", Targets: []model.EngineTargetSpec{changed}})
		if fourth := e.Collect(ctx); fourth[0].PostgreSQL.CacheHitRatio != nil {
			t.Errorf("a changed target kept its counters: ratio %v", fourth[0].PostgreSQL.CacheHitRatio)
		}
	})

	t.Run("a target is built once per Configure, not once per cycle", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt")}}
		e := newEngines(q, &fakeGetter{})
		var built atomic.Int32
		e.newQueryer = func(model.EngineTargetSpec) (Queryer, error) { built.Add(1); return q, nil }
		spec := model.EnginesSpec{Revision: "r1", Targets: []model.EngineTargetSpec{pgSpec, ngSpec}}
		e.Configure(spec)
		for range 5 {
			e.Collect(ctx)
		}
		if got := built.Load(); got != 1 {
			t.Errorf("newQueryer ran %d times over one Configure and five cycles, want 1", got)
		}
		spec.Revision = "r2"
		e.Configure(spec)
		e.Collect(ctx)
		if got := built.Load(); got != 1 {
			t.Errorf("an unchanged target was built again: %d builds, want 1", got)
		}
		changed := pgSpec
		changed.User = "other"
		e.Configure(model.EnginesSpec{Revision: "r3", Targets: []model.EngineTargetSpec{changed}})
		e.Collect(ctx)
		if got := built.Load(); got != 2 {
			t.Errorf("a changed target: %d builds, want 2", got)
		}
	})

	t.Run("a target that cannot be built is absent every cycle and is not retried", func(t *testing.T) {
		var built atomic.Int32
		e := newEngines(&fakeQueryer{}, &fakeGetter{})
		e.newQueryer = func(model.EngineTargetSpec) (Queryer, error) { built.Add(1); return nil, errors.New("invalid url") }
		e.Configure(model.EnginesSpec{Revision: "r", Targets: []model.EngineTargetSpec{pgSpec}})
		for range 3 {
			if got := e.Collect(ctx); len(got) != 1 || got[0].Present {
				t.Fatalf("samples = %+v, want one absent", got)
			}
		}
		if built.Load() != 1 {
			t.Errorf("a failed build ran %d times, want 1", built.Load())
		}
	})

	t.Run("every SQL string is a constant whatever the target's name", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt")}}
		e := newEngines(q, &fakeGetter{})
		hostile := pgSpec
		hostile.Name = "x'; DROP TABLE users; --"
		e.Configure(model.EnginesSpec{Revision: "r", Targets: []model.EngineTargetSpec{hostile}})
		e.Collect(ctx)
		if len(q.sql) == 0 {
			t.Fatal("no query was run")
		}
		for _, sql := range q.sql {
			if !slices.Contains(postgreSQLQueries, sql) {
				t.Errorf("the collector ran %q, which is not one of the file's constants", sql)
			}
		}
	})

	t.Run("a target that blocks is present false and the others are unaffected", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		blocking := &blockingQueryer{release: release}
		e := NewEngines(nil, nil)
		e.timeout = 50 * time.Millisecond
		e.newQueryer = func(model.EngineTargetSpec) (Queryer, error) { return blocking, nil }
		e.getter = &fakeGetter{body: fixtureBytes(t, "stub_status.txt")}
		e.Configure(model.EnginesSpec{Revision: "r", Targets: []model.EngineTargetSpec{pgSpec, ngSpec}})
		started := time.Now()
		got := e.Collect(ctx)
		if time.Since(started) > 2*time.Second {
			t.Errorf("Collect took %v with one target blocked", time.Since(started))
		}
		if len(got) != 2 || got[0].Present || !got[1].Present {
			t.Errorf("samples = %+v, want the blocked one absent and the other present", got)
		}
	})

	t.Run("Configure returns at once during a blocked Collect", func(t *testing.T) {
		release := make(chan struct{})
		blocking := &blockingQueryer{release: release}
		e := NewEngines(nil, nil)
		e.timeout = 5 * time.Second
		e.newQueryer = func(model.EngineTargetSpec) (Queryer, error) { return blocking, nil }
		e.Configure(model.EnginesSpec{Revision: "r", Targets: []model.EngineTargetSpec{pgSpec}})
		done := make(chan struct{})
		go func() { e.Collect(ctx); close(done) }()
		blocking.waitStarted()
		configured := make(chan struct{})
		go func() { e.Configure(model.EnginesSpec{Revision: "r2"}); close(configured) }()
		select {
		case <-configured:
		case <-time.After(time.Second):
			t.Error("Configure waited on a blocked Collect")
		}
		close(release)
		<-done
	})

	t.Run("concurrent Configure and Collect are race free", func(t *testing.T) {
		q := &fakeQueryer{answers: [][][]string{fixtureRows(t, "postgresql_primary.txt")}}
		e := newEngines(q, &fakeGetter{body: fixtureBytes(t, "stub_status.txt")})
		var wg sync.WaitGroup
		for i := range 4 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				for range 20 {
					e.Configure(model.EnginesSpec{Revision: fmt.Sprint(i), Targets: []model.EngineTargetSpec{pgSpec, ngSpec}})
				}
			}()
			go func() {
				defer wg.Done()
				for range 20 {
					e.Collect(ctx)
					e.Revision()
				}
			}()
		}
		wg.Wait()
	})
}

type blockingQueryer struct {
	release chan struct{}
	once    sync.Once
	started chan struct{}
}

func (b *blockingQueryer) waitStarted() {
	b.once.Do(func() { b.started = make(chan struct{}) })
	<-b.started
}

func (b *blockingQueryer) Query(ctx context.Context, _ string) ([][]string, error) {
	b.once.Do(func() { b.started = make(chan struct{}) })
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return nil, errors.New("released")
}
