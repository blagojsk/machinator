package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

const (
	// engineConcurrency is how many targets one Collect reads at once.
	engineConcurrency = 4
	// engineTimeout is how long one target gets before it is reported as not answering.
	engineTimeout = 5 * time.Second
	// stubStatusLimit bounds how much of an nginx status page is read.
	stubStatusLimit = 4096
	// fieldSeparator is the unit separator psql is told to put between columns.
	fieldSeparator = "\x1f"
)

// postgreSQLQuery is the one statement the PostgreSQL collector runs, whatever the target. It returns ten columns:
// client connections used (background processes hold no max_connections slot and are not counted), the connection
// limit, the size of every database, the commit and rollback counters, the block hits and reads, whether it is a
// replica, the replay lag and the longest active query. No caller-supplied text is part of it.
const postgreSQLQuery = `SELECT
  (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend'),
  current_setting('max_connections')::bigint,
  (SELECT COALESCE(sum(pg_database_size(oid)), 0) FROM pg_database),
  COALESCE(sum(d.xact_commit), 0), COALESCE(sum(d.xact_rollback), 0),
  COALESCE(sum(d.blks_hit), 0), COALESCE(sum(d.blks_read), 0),
  pg_is_in_recovery(),
  CASE WHEN pg_is_in_recovery()
    THEN COALESCE(EXTRACT(EPOCH FROM now() - pg_last_xact_replay_timestamp()), 0) ELSE 0 END,
  COALESCE((SELECT max(EXTRACT(EPOCH FROM now() - query_start)) FROM pg_stat_activity
    WHERE state = 'active' AND pid <> pg_backend_pid()), 0)
FROM pg_stat_database d`

// postgreSQLQueries lists every statement this file sends to a database, so a test can hold the collector to it.
var postgreSQLQueries = []string{postgreSQLQuery}

// Queryer runs one constant statement against one database and returns its rows as text.
type Queryer interface {
	Query(ctx context.Context, sql string) ([][]string, error)
}

// httpGetter fetches one small page.
type httpGetter interface {
	Get(ctx context.Context, url string) ([]byte, error)
}

// ContainerExec is the part of Docker a managed database's collector uses.
type ContainerExec interface {
	ExecCommand(ctx context.Context, container string, argv []string) (string, error)
}

// psqlQueryer reads a managed database by running psql inside its container as the database's own user.
type psqlQueryer struct {
	exec      ContainerExec
	container string
	user      string
}

func (p psqlQueryer) Query(ctx context.Context, sql string) ([][]string, error) {
	if !model.ValidName(p.user) || !model.ValidName(p.container) {
		return nil, errors.New("invalid database name")
	}
	out, err := p.exec.ExecCommand(ctx, p.container, []string{"psql", "-X", "-At", "-F", fieldSeparator,
		"-U", p.user, "-d", p.user, "-c", sql})
	if err != nil {
		return nil, err
	}
	var rows [][]string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line != "" {
			rows = append(rows, strings.Split(line, fieldSeparator))
		}
	}
	return rows, nil
}

// pgReading is what the previous cycle saw of a target's counters, kept to turn them into an interval's ratio.
type pgReading struct {
	hit, read int64
}

func parseBool(s string) (bool, error) {
	switch s {
	case "t", "true":
		return true, nil
	case "f", "false":
		return false, nil
	}
	return false, errors.New("not a boolean")
}

// collectPostgreSQL reads one PostgreSQL sample. The cache hit ratio is the interval's: the change in block hits
// over the change in hits plus reads since prev. It is absent (nil) on the first reading, when nothing was read in
// between and when the counters went back: none of those is a measurement, and a 0 or a stale ratio would be taken
// for one. The second return is what to hand back as prev next time.
func collectPostgreSQL(ctx context.Context, q Queryer, prev *pgReading) (*model.PostgreSQLSample, pgReading, error) {
	rows, err := q.Query(ctx, postgreSQLQuery)
	if err != nil {
		return nil, pgReading{}, err
	}
	if len(rows) != 1 || len(rows[0]) != 10 {
		return nil, pgReading{}, errors.New("unexpected answer")
	}
	f := rows[0]
	var n [7]int64
	for i, idx := range []int{0, 1, 2, 3, 4, 5, 6} {
		v, err := strconv.ParseFloat(strings.TrimSpace(f[idx]), 64)
		if err != nil {
			return nil, pgReading{}, errors.New("unexpected answer")
		}
		n[i] = int64(v)
	}
	replica, err := parseBool(f[7])
	if err != nil {
		return nil, pgReading{}, err
	}
	lag, err1 := strconv.ParseFloat(strings.TrimSpace(f[8]), 64)
	longest, err2 := strconv.ParseFloat(strings.TrimSpace(f[9]), 64)
	if err1 != nil || err2 != nil {
		return nil, pgReading{}, errors.New("unexpected answer")
	}
	reading := pgReading{hit: n[5], read: n[6]}
	var ratio *float64
	if prev != nil {
		if dHit, dRead := n[5]-prev.hit, n[6]-prev.read; dHit >= 0 && dRead >= 0 && dHit+dRead > 0 {
			r := float64(dHit) / float64(dHit+dRead)
			ratio = &r
		}
	}
	return &model.PostgreSQLSample{
		ConnectionsUsed: n[0], ConnectionsMax: n[1], DatabaseBytes: n[2], XactCommit: n[3], XactRollback: n[4],
		CacheHitRatio: ratio, IsReplica: replica, ReplicationLagSeconds: lag, LongestQuerySeconds: longest,
	}, reading, nil
}

// parseStubStatus reads nginx's stub_status page and reports false for anything else.
func parseStubStatus(body []byte) (model.NginxSample, bool) {
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 4 {
		return model.NginxSample{}, false
	}
	head := strings.Fields(lines[0])
	counters := strings.Fields(lines[2])
	tail := strings.Fields(lines[3])
	if len(head) != 3 || head[0] != "Active" || head[1] != "connections:" ||
		strings.Join(strings.Fields(lines[1]), " ") != "server accepts handled requests" ||
		len(counters) != 3 || len(tail) != 6 || tail[0] != "Reading:" || tail[2] != "Writing:" || tail[4] != "Waiting:" {
		return model.NginxSample{}, false
	}
	var v [7]int64
	for i, s := range []string{head[2], counters[0], counters[1], counters[2], tail[1], tail[3], tail[5]} {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return model.NginxSample{}, false
		}
		v[i] = n
	}
	return model.NginxSample{ActiveConnections: v[0], Accepted: v[1], Handled: v[2], Requests: v[3],
		Reading: v[4], Writing: v[5], Waiting: v[6]}, true
}

// collectNginx reads one nginx sample from url. A refusal, a status other than 200 or a page that is not
// stub_status are all the same answer: this target is not there.
func collectNginx(ctx context.Context, g httpGetter, url string) (*model.NginxSample, error) {
	body, err := g.Get(ctx, url)
	if err != nil {
		return nil, err
	}
	sample, ok := parseStubStatus(body)
	if !ok {
		return nil, errors.New("not a stub_status page")
	}
	return &sample, nil
}

// netGetter fetches pages through a dial function and never follows a redirect.
type netGetter struct {
	client *http.Client
}

// newHTTPGetter returns a getter that opens every connection through dial. Its transport is its own, not a copy of
// the default, so no proxy in the environment is consulted.
func newHTTPGetter(dial func(ctx context.Context, network, address string) (net.Conn, error)) *netGetter {
	return &netGetter{client: &http.Client{
		Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true, Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// Get returns the first 4096 bytes of a 200 answer. Its errors never carry the URL.
func (g *netGetter) Get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("invalid request")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, errors.New("request failed")
	}
	defer resp.Body.Close() //nolint:errcheck // a status page is read once and dropped
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, stubStatusLimit))
	if err != nil {
		return nil, errors.New("read failed")
	}
	return bytes.Clone(body), nil
}

// Engines holds the engine targets the hub configured and reads them, one sample per target each cycle. It is safe
// for concurrent use: Configure may run while a Collect is blocked on a slow engine.
type Engines struct {
	dockerDial Dial
	netDial    func(ctx context.Context, network, address string) (net.Conn, error)

	newQueryer func(model.EngineTargetSpec) (Queryer, error)
	getter     httpGetter
	now        func() time.Time
	timeout    time.Duration

	mu       sync.Mutex
	spec     model.EnginesSpec
	readings map[string]pgReading
	queryers map[string]pgTarget
}

// pgTarget is how one PostgreSQL target is read, built once when the target is configured: a URL is parsed then and
// not on every cycle. err is why it could not be built, which every cycle reports as the engine not answering.
type pgTarget struct {
	spec    model.EngineTargetSpec
	queryer Queryer
	err     error
}

// NewEngines returns an Engines with nothing configured. dockerDial reaches the Docker socket, for managed
// databases, and netDial opens every other connection; either may be nil where a build has no such route.
func NewEngines(dockerDial Dial, netDial func(ctx context.Context, network, address string) (net.Conn, error)) *Engines {
	e := &Engines{dockerDial: dockerDial, netDial: netDial, now: time.Now, timeout: engineTimeout,
		readings: make(map[string]pgReading), queryers: make(map[string]pgTarget)}
	e.newQueryer = e.queryerFor
	if netDial != nil {
		e.getter = newHTTPGetter(netDial)
	}
	return e
}

// queryerFor builds the way to read one PostgreSQL target.
func (e *Engines) queryerFor(t model.EngineTargetSpec) (Queryer, error) {
	if t.Container != "" {
		if e.dockerDial == nil {
			return nil, errors.New("no docker")
		}
		return psqlQueryer{exec: NewDocker(e.dockerDial), container: t.Container, user: t.User}, nil
	}
	return newPgxQueryer(t.URL, e.netDial)
}

// Configure replaces the targets. A target whose definition changed, or that is gone, loses its remembered
// counters; one that did not keeps them. Each PostgreSQL target's way of being read is built here, once, and an
// unchanged one keeps the one it had, so the process environment is touched only when the configuration changes.
func (e *Engines) Configure(spec model.EnginesSpec) {
	e.mu.Lock()
	defer e.mu.Unlock()
	previous := make(map[string]model.EngineTargetSpec, len(e.spec.Targets))
	for _, t := range e.spec.Targets {
		previous[t.ID] = t
	}
	kept := make(map[string]pgReading)
	queryers := make(map[string]pgTarget)
	for _, t := range spec.Targets {
		if old, ok := previous[t.ID]; ok && old == t {
			if r, ok := e.readings[t.ID]; ok {
				kept[t.ID] = r
			}
			if q, ok := e.queryers[t.ID]; ok {
				queryers[t.ID] = q
				continue
			}
		}
		if t.Kind == model.EngineKindPostgreSQL {
			q, err := e.newQueryer(t)
			queryers[t.ID] = pgTarget{spec: t, queryer: q, err: err}
		}
	}
	e.spec = model.EnginesSpec{Revision: spec.Revision, Targets: append([]model.EngineTargetSpec(nil), spec.Targets...)}
	e.readings = kept
	e.queryers = queryers
}

// Revision is the revision of the configuration last given to Configure, "" when there is none.
func (e *Engines) Revision() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.spec.Revision
}

// Collect reads every target once, at most four at a time and five seconds each, and returns one sample per target
// in the order they were configured. A target that does not answer in time, or is not there, is a sample with
// Present false; it is never an error.
func (e *Engines) Collect(ctx context.Context) []model.EngineSample {
	e.mu.Lock()
	targets := append([]model.EngineTargetSpec(nil), e.spec.Targets...)
	e.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}
	out := make([]model.EngineSample, len(targets))
	sem := make(chan struct{}, engineConcurrency)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = e.collectOne(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

// collectOne reads one target under the per-target timeout. The read itself runs on its own goroutine so that a
// driver that ignores its context cannot hold the cycle past the timeout.
func (e *Engines) collectOne(ctx context.Context, t model.EngineTargetSpec) model.EngineSample {
	sample := model.EngineSample{TargetID: t.ID, Kind: t.Kind, At: e.now().UTC()}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	type result struct {
		pg  *model.PostgreSQLSample
		ng  *model.NginxSample
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		switch t.Kind {
		case model.EngineKindPostgreSQL:
			r.pg, r.err = e.readPostgreSQL(ctx, t)
		case model.EngineKindNginx:
			r.ng, r.err = e.readNginx(ctx, t)
		default:
			r.err = errors.New("unknown kind")
		}
		done <- r
	}()
	select {
	case r := <-done:
		if r.err != nil {
			slog.Debug("engine not answering", "target", t.Name, "kind", string(t.Kind))
			return sample
		}
		sample.Present, sample.PostgreSQL, sample.Nginx = true, r.pg, r.ng
	case <-ctx.Done():
		slog.Debug("engine not answering", "target", t.Name, "kind", string(t.Kind), "reason", "timeout")
	}
	return sample
}

func (e *Engines) readPostgreSQL(ctx context.Context, t model.EngineTargetSpec) (*model.PostgreSQLSample, error) {
	e.mu.Lock()
	target, built := e.queryers[t.ID]
	prev, ok := e.readings[t.ID]
	e.mu.Unlock()
	if !built || target.spec != t {
		return nil, errors.New("target was reconfigured")
	}
	if target.err != nil {
		return nil, target.err
	}
	q := target.queryer
	var previous *pgReading
	if ok {
		previous = &prev
	}
	sample, reading, err := collectPostgreSQL(ctx, q, previous)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	for _, current := range e.spec.Targets {
		if current == t {
			e.readings[t.ID] = reading
			break
		}
	}
	e.mu.Unlock()
	return sample, nil
}

func (e *Engines) readNginx(ctx context.Context, t model.EngineTargetSpec) (*model.NginxSample, error) {
	if e.getter == nil {
		return nil, errors.New("no network")
	}
	return collectNginx(ctx, e.getter, t.URL)
}
