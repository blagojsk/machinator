package hub

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// engineSecret is the password inside every URL these tests set. No event, log line or read may carry it.
const engineSecret = "s3cr3t-engine-pw"

const engineURL = "postgres://monitor:" + engineSecret + "@db.internal/app"

// lockedBuffer is a log sink a goroutine and a test can share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type engineFixture struct {
	*fixture
	actor model.Principal
	host  model.Host
	log   *lockedBuffer
}

func newEngineFixture(t *testing.T) *engineFixture {
	t.Helper()
	logs := &lockedBuffer{}
	f := newFixture(t, func(c *Config) {
		c.CommandTimeout = 400 * time.Millisecond
		c.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	host := f.online(t, "db-1")
	// The agent version a refusal is remembered against is the one the host last reported.
	r := report()
	r.Host.AgentVersion = "v1"
	f.ingest(t, host, r)
	return &engineFixture{fixture: f, actor: f.principal("operator"), host: host, log: logs}
}

// addPostgreSQL records a managed PostgreSQL database on the fixture's host and returns it.
func (f *engineFixture) addPostgreSQL(t *testing.T, name string, engine model.DatabaseEngine) model.Database {
	t.Helper()
	ctx := context.Background()
	project, err := f.org.AddProject(ctx, "shop-"+name, "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName: %v", err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{ProjectID: project.ID, EnvironmentID: env.ID,
		HostID: f.host.ID, Name: name, Engine: engine, Version: "18-alpine"}, "db-password")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	return db
}

// engineAgent is a fake agent that records every configure_engines it is sent and answers from reply, or with a
// success when reply is nil. While block is open it holds every answer back.
type engineAgent struct {
	mu    sync.Mutex
	sent  []model.Command
	reply func(model.Command) model.CommandResult
	block chan struct{}
	once  sync.Once
}

// release lets every answer held back through.
func (a *engineAgent) release() { a.once.Do(func() { close(a.block) }) }

func (a *engineAgent) handle(cmd model.Command) model.CommandResult {
	a.mu.Lock()
	a.sent = append(a.sent, cmd)
	reply, block := a.reply, a.block
	a.mu.Unlock()
	if block != nil {
		<-block
	}
	if reply != nil {
		res := reply(cmd)
		res.ID = cmd.ID
		return res
	}
	return model.CommandResult{ID: cmd.ID, OK: true, Output: "engine targets configured"}
}

func (a *engineAgent) commands() []model.Command {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]model.Command(nil), a.sent...)
}

func (f *engineFixture) startAgent(t *testing.T, a *engineAgent) {
	t.Helper()
	fakeAgent(t, f.fixture, f.host.ID, a.handle)
	if a.block != nil {
		t.Cleanup(a.release)
	}
}

// waitCommands waits until the agent has been sent at least n commands and returns them.
func waitCommands(t *testing.T, a *engineAgent, n int) []model.Command {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if sent := a.commands(); len(sent) >= n {
			return sent
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d command(s); have %d", n, len(a.commands()))
	return nil
}

// assertCommandCount fails when the agent is, or becomes within a short wait, sent a number of commands other than
// n. Nothing happening has nothing to wait for, so this is the closest a deadline gets to proving it.
func assertCommandCount(t *testing.T, a *engineAgent, n int) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	if got := len(a.commands()); got != n {
		t.Fatalf("agent was sent %d command(s), want %d", got, n)
	}
}

// waitIdle waits until the hub holds no configure_engines for the host that is queued or running.
func (f *engineFixture) waitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		f.engineMu.Lock()
		busy := f.engineGuardFor(f.host.ID).inflight > 0
		f.engineMu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a configure_engines never finished")
}

func (f *engineFixture) revision(t *testing.T) string {
	t.Helper()
	revision, err := f.org.EnginesRevision(context.Background(), f.host.ID)
	if err != nil {
		t.Fatalf("EnginesRevision: %v", err)
	}
	return revision
}

// report is a report from the fixture's host as an agent holding revision would send it.
func (f *engineFixture) report(revision, agentVersion string) model.Report {
	r := report()
	r.EnginesRevision = revision
	r.Host.AgentVersion = agentVersion
	return r
}

func (f *engineFixture) set(t *testing.T, in EngineInput) model.EngineTarget {
	t.Helper()
	target, _, err := f.SetEngine(context.Background(), f.actor, f.host, in)
	if err != nil {
		t.Fatalf("SetEngine(%+v): %v", in, err)
	}
	return target
}

func TestSetEngine(t *testing.T) {
	ctx := context.Background()
	refusals := []struct {
		name string
		in   EngineInput
		want string
		is   error
	}{
		{"an unknown kind", EngineInput{Kind: "mysql", Name: "m", URL: "mysql://x"}, "mysql is not an engine kind",
			model.ErrInvalidEngine},
		{"a name that is not a name", EngineInput{Kind: model.EngineKindNginx, Name: "a b"}, "", model.ErrInvalidName},
		{"postgresql with neither", EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p"},
			"a postgresql engine takes exactly one of database and url", model.ErrInvalidEngine},
		{"postgresql with both", EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", Database: "orders", URL: engineURL},
			"a postgresql engine takes exactly one of database and url", model.ErrInvalidEngine},
		{"nginx with a database", EngineInput{Kind: model.EngineKindNginx, Name: "n", Database: "orders"},
			"an nginx engine takes no database", model.ErrInvalidEngine},
		{"a database that is not there", EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", Database: "nothing"},
			"database nothing is not a postgresql database on this host", model.ErrInvalidEngine},
		{"a database of another engine", EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", Database: "cache"},
			"database cache is not a postgresql database on this host", model.ErrInvalidEngine},
		{"a url without a password", EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", URL: "postgres://monitor@db/app"},
			"url must carry a user, a password and a host", model.ErrInvalidEngine},
		{"an nginx url that is not http", EngineInput{Kind: model.EngineKindNginx, Name: "n", URL: "ftp://x/"},
			"url must be an http or https URL", model.ErrInvalidEngine},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			f.addPostgreSQL(t, "orders", model.EnginePostgreSQL)
			f.addPostgreSQL(t, "cache", model.EngineRedis)
			f.events.take()
			_, _, err := f.SetEngine(ctx, f.actor, f.host, tt.in)
			if !errors.Is(err, tt.is) {
				t.Fatalf("err = %v, want %v", err, tt.is)
			}
			if tt.want != "" && err.Error() != tt.want {
				t.Errorf("err = %q, want %q", err, tt.want)
			}
			if events := f.events.take(); len(events) != 0 {
				t.Errorf("a refusal wrote events: %+v", events)
			}
			if targets, _ := f.Engines(ctx, f.actor, f.host.ID); len(targets) != 0 {
				t.Errorf("a refusal stored %+v", targets)
			}
		})
	}

	t.Run("a url with no secrets key", func(t *testing.T) {
		f := newFixture(t)
		actor, host := f.principal("operator"), f.online(t, "db-1")
		_, _, err := f.SetEngine(ctx, actor, host, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", URL: engineURL})
		if !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("err = %v, want ErrNoSecretsKey", err)
		}
	})

	t.Run("a managed database by id and by name, then a url, each with one event naming the actor", func(t *testing.T) {
		f := newEngineFixture(t)
		db := f.addPostgreSQL(t, "orders", model.EnginePostgreSQL)
		f.events.take()
		cases := []struct {
			in      EngineInput
			created bool
		}{
			{EngineInput{Kind: model.EngineKindPostgreSQL, Name: "primary", Database: db.ID}, true},
			{EngineInput{Kind: model.EngineKindPostgreSQL, Name: "primary", Database: "orders"}, false},
			{EngineInput{Kind: model.EngineKindPostgreSQL, Name: "primary", URL: engineURL}, false},
			{EngineInput{Kind: model.EngineKindNginx, Name: "web"}, true},
		}
		var first model.EngineTarget
		for i, c := range cases {
			target, created, err := f.SetEngine(ctx, f.actor, f.host, c.in)
			if err != nil {
				t.Fatalf("case %d: SetEngine: %v", i, err)
			}
			if created != c.created {
				t.Errorf("case %d: created = %v, want %v", i, created, c.created)
			}
			if i == 0 {
				first = target
			}
			if i == 1 && target.ID != first.ID {
				t.Errorf("a replace changed the id from %q to %q", first.ID, target.ID)
			}
			events := f.events.take()
			if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Subject != c.in.Name ||
				events[0].Actor != "operator" {
				t.Fatalf("case %d: events = %+v, want one action naming the actor", i, events)
			}
			want := "engine " + c.in.Name + " (" + string(c.in.Kind) + ") set on db-1 by operator"
			if !strings.Contains(events[0].Message, want) || strings.Contains(events[0].Message, engineSecret) {
				t.Errorf("case %d: message = %q, want %q and no secret", i, events[0].Message, want)
			}
		}
		if !strings.Contains(f.log.String(), "") || strings.Contains(f.log.String(), engineSecret) {
			t.Errorf("the log carries the secret")
		}
	})

	t.Run("a MariaDB database is refused as a MySQL one is", func(t *testing.T) {
		f := newEngineFixture(t)
		for _, engine := range []model.DatabaseEngine{model.EngineMySQL, model.EngineMariaDB} {
			db := f.addPostgreSQL(t, "db_"+string(engine), engine)
			_, _, err := f.SetEngine(ctx, f.actor, f.host, EngineInput{
				Kind: model.EngineKindPostgreSQL, Name: "m-" + string(engine), Database: db.ID})
			if !errors.Is(err, model.ErrInvalidEngine) ||
				!strings.Contains(err.Error(), "is not a postgresql database on this host") {
				t.Errorf("%s: err = %v, want the postgresql refusal", engine, err)
			}
		}
	})

	t.Run("a kind change is refused with the sentence and no event", func(t *testing.T) {
		f := newEngineFixture(t)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		f.events.take()
		_, _, err := f.SetEngine(ctx, f.actor, f.host, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "web", URL: engineURL})
		if !errors.Is(err, model.ErrInvalidEngine) || err.Error() != "engine web is a nginx target; remove it to change its kind" {
			t.Errorf("err = %v", err)
		}
		if events := f.events.take(); len(events) != 0 {
			t.Errorf("events = %+v", events)
		}
	})

	t.Run("another organization's principal finds neither the host nor the target", func(t *testing.T) {
		f := newEngineFixture(t)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		stranger := model.Principal{OrgID: other.ID, Token: &model.Token{Name: "intruder"}, Reach: model.ReachAll()}
		if _, _, err := f.SetEngine(ctx, stranger, f.host, EngineInput{Kind: model.EngineKindNginx, Name: "x"}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetEngine err = %v, want ErrNotFound", err)
		}
		if err := f.RemoveEngine(ctx, stranger, f.host, "web"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemoveEngine err = %v, want ErrNotFound", err)
		}
		if _, _, err := f.EngineMetrics(ctx, stranger, f.host, "web", time.Time{}, 0); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("EngineMetrics err = %v, want ErrNotFound", err)
		}
		if got, err := f.Engines(ctx, stranger, ""); err != nil || len(got) != 0 {
			t.Errorf("Engines = %+v, %v; want none", got, err)
		}
	})
}

func TestRemoveEngine(t *testing.T) {
	ctx := context.Background()
	f := newEngineFixture(t)
	f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
	f.events.take()
	if err := f.RemoveEngine(ctx, f.actor, f.host, "web"); err != nil {
		t.Fatalf("RemoveEngine: %v", err)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Subject != "web" || events[0].Actor != "operator" ||
		!strings.Contains(events[0].Message, "engine web (nginx) removed from db-1 by operator") {
		t.Errorf("events = %+v", events)
	}
	if err := f.RemoveEngine(ctx, f.actor, f.host, "web"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a second RemoveEngine = %v, want ErrNotFound", err)
	}
	if events := f.events.take(); len(events) != 0 {
		t.Errorf("a refused remove wrote %+v", events)
	}
}

func TestEnginesOfAnEmptyHost(t *testing.T) {
	f := newEngineFixture(t)
	for _, hostID := range []string{f.host.ID, ""} {
		got, err := f.Engines(context.Background(), f.actor, hostID)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("Engines(%q) = %#v, %v; want an empty non-nil slice", hostID, got, err)
		}
	}
}

func TestNoticedEngines(t *testing.T) {
	tests := []struct {
		name       string
		containers []model.Container
		units      []model.Unit
		target     bool
		want       bool
	}{
		{"postgres with a tag", []model.Container{{Name: "a", Image: "postgres:16", State: "running"}}, nil, false, true},
		{"a library path", []model.Container{{Name: "a", Image: "docker.io/library/postgres:16", State: "running"}}, nil, false, true},
		{"a longer name that begins postgres", []model.Container{{Name: "a", Image: "ghcr.io/x/postgres-ha:1", State: "running"}}, nil, false, true},
		{"a name that merely contains postgres", []model.Container{{Name: "a", Image: "mypostgres", State: "running"}}, nil, false, false},
		{"a stopped container", []model.Container{{Name: "a", Image: "postgres:16", State: "exited"}}, nil, false, false},
		{"an active unit", nil, []model.Unit{{Name: "postgresql.service", ActiveState: "active"}}, false, true},
		{"an inactive unit", nil, []model.Unit{{Name: "postgresql.service", ActiveState: "inactive"}}, false, false},
		{"a host that already has a target", []model.Container{{Name: "a", Image: "postgres:16", State: "running"}}, nil, true, false},
		{"nothing", nil, nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			r := report()
			r.Docker, r.Containers = true, tt.containers
			r.Systemd, r.Units = true, tt.units
			f.ingest(t, f.host, r)
			if tt.target {
				f.set(t, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", URL: engineURL})
			}
			got, err := f.NoticedEngines(context.Background(), f.actor, f.host)
			if err != nil || got == nil {
				t.Fatalf("NoticedEngines = %#v, %v", got, err)
			}
			if (len(got) == 1 && got[0] == model.EngineKindPostgreSQL) != tt.want || len(got) > 1 {
				t.Errorf("NoticedEngines = %v, want noticed %v", got, tt.want)
			}
		})
	}
}

func TestEngineConfigurationPayload(t *testing.T) {
	f := newEngineFixture(t)
	db := f.addPostgreSQL(t, "orders", model.EnginePostgreSQL)
	agent := &engineAgent{}
	f.startAgent(t, agent)

	f.set(t, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "managed", Database: db.ID})
	f.set(t, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "external", URL: engineURL})
	f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
	sent := waitCommands(t, agent, 3)
	f.waitIdle(t)

	last := sent[len(sent)-1]
	if last.Kind != model.ConfigureEngines || last.Target != model.EnginesTarget || last.Engines == nil {
		t.Fatalf("command = %+v", last)
	}
	spec := *last.Engines
	if spec.Revision != f.revision(t) || len(spec.Targets) != 3 {
		t.Fatalf("spec = %+v, want the revision of all three targets", spec)
	}
	byName := map[string]model.EngineTargetSpec{}
	for _, tgt := range spec.Targets {
		byName[tgt.Name] = tgt
	}
	if m := byName["managed"]; m.Container != model.DatabaseContainer(db.ID) || m.User != "orders" || m.URL != "" {
		t.Errorf("managed = %+v", m)
	}
	if e := byName["external"]; !strings.Contains(e.URL, engineSecret) || !strings.HasPrefix(e.URL, "postgres://monitor:") {
		t.Errorf("external = %+v, want the opened URL", e)
	}
	if w := byName["web"]; w.URL != model.DefaultNginxStatusURL {
		t.Errorf("web = %+v", w)
	}
	if strings.Contains(f.log.String(), engineSecret) {
		t.Errorf("the log carries the URL's password:\n%s", f.log.String())
	}
	for _, e := range f.events.take() {
		if strings.Contains(e.Message+e.Subject, engineSecret) {
			t.Errorf("event %+v carries the URL's password", e)
		}
	}
}

func TestEngineReportsDriveTheConfiguration(t *testing.T) {
	t.Run("a report echoing the revision queues nothing", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		waitCommands(t, agent, 1)
		f.waitIdle(t)
		f.ingest(t, f.host, f.report(f.revision(t), "v1"))
		f.clock.advance(time.Hour)
		f.ingest(t, f.host, f.report(f.revision(t), "v1"))
		assertCommandCount(t, agent, 1)
	})

	t.Run("a report with no revision for a host with targets queues one, though the host never went offline", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		waitCommands(t, agent, 1)
		f.waitIdle(t)
		f.clock.advance(11 * time.Minute)
		// The host reports on time, so it is online before and after: only the missing revision says the agent
		// restarted.
		f.ingest(t, f.host, f.report("", "v1"))
		sent := waitCommands(t, agent, 2)
		if sent[1].Engines == nil || len(sent[1].Engines.Targets) != 1 {
			t.Errorf("second command = %+v, want the whole configuration", sent[1])
		}
	})

	t.Run("a successful send owes no wait: an agent that lost it is sent it again at once", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		waitCommands(t, agent, 1)
		f.waitIdle(t)
		// The agent took the configuration, then restarted: its next report names no revision, and the clock has
		// not moved.
		f.ingest(t, f.host, f.report("", "v1"))
		sent := waitCommands(t, agent, 2)
		if sent[1].Engines == nil || len(sent[1].Engines.Targets) != 1 {
			t.Errorf("second command = %+v, want the whole configuration", sent[1])
		}
	})

	t.Run("a host with no targets whose report still carries a revision is sent the empty configuration", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.ingest(t, f.host, f.report("deadbeefdeadbeef", "v1"))
		sent := waitCommands(t, agent, 1)
		if sent[0].Engines == nil || sent[0].Engines.Revision != "" || len(sent[0].Engines.Targets) != 0 {
			t.Errorf("command = %+v, want the empty configuration", sent[0])
		}
		f.waitIdle(t)
		f.ingest(t, f.host, f.report("", "v1"))
		assertCommandCount(t, agent, 1)
	})

	t.Run("while one is outstanding a second report queues nothing", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{block: make(chan struct{})}
		f.startAgent(t, agent)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		waitCommands(t, agent, 1)
		f.ingest(t, f.host, f.report("", "v1"))
		f.ingest(t, f.host, f.report("", "v1"))
		assertCommandCount(t, agent, 1)
	})

	t.Run("a failed answer and no answer both wait ten minutes, and a changed revision goes at once", func(t *testing.T) {
		for _, tt := range []struct {
			name  string
			agent *engineAgent
		}{
			{"a failure", &engineAgent{reply: func(model.Command) model.CommandResult {
				return model.CommandResult{Error: "engines: boom"}
			}}},
			{"no answer", &engineAgent{block: make(chan struct{})}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				f := newEngineFixture(t)
				f.startAgent(t, tt.agent)
				f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
				waitCommands(t, tt.agent, 1)
				f.waitIdle(t)
				if tt.agent.block != nil {
					tt.agent.release() // the answer never came in time; the agent is free for the next command
				}

				f.ingest(t, f.host, f.report("", "v1"))
				f.clock.advance(9 * time.Minute)
				f.ingest(t, f.host, f.report("", "v1"))
				assertCommandCount(t, tt.agent, 1)

				f.clock.advance(2 * time.Minute)
				f.ingest(t, f.host, f.report("", "v1"))
				waitCommands(t, tt.agent, 2)
				f.waitIdle(t)

				f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "api"})
				waitCommands(t, tt.agent, 3)
			})
		}
	})

	t.Run("a command withdrawn before any agent took it owes no wait", func(t *testing.T) {
		f := newEngineFixture(t)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		f.waitIdle(t) // nobody polled: the command timed out and was taken back out of the queue
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.ingest(t, f.host, f.report("", "v1"))
		waitCommands(t, agent, 1)
	})

	t.Run("a host that is not reporting owes no wait", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{}
		f.startAgent(t, agent)
		f.clock.advance(time.Hour) // the fixture's host is now offline
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		f.waitIdle(t)
		f.ingest(t, f.host, f.report("", "v1"))
		waitCommands(t, agent, 1)
	})
}

func TestEngineRefusalsThatCannotChange(t *testing.T) {
	for _, sentence := range []string{model.ErrTextMonitorOnly, model.UnknownKindText(model.ConfigureEngines)} {
		t.Run(sentence, func(t *testing.T) {
			f := newEngineFixture(t)
			agent := &engineAgent{reply: func(model.Command) model.CommandResult {
				return model.CommandResult{Error: sentence}
			}}
			f.startAgent(t, agent)
			f.set(t, EngineInput{Kind: model.EngineKindPostgreSQL, Name: "p", URL: engineURL})
			waitCommands(t, agent, 1)
			f.waitIdle(t)

			// Many reports across a day: the opened URL is never put on the wire again.
			for range 30 {
				f.clock.advance(50 * time.Minute)
				f.ingest(t, f.host, f.report("", "v1"))
			}
			assertCommandCount(t, agent, 1)

			// An agent that answers differently now: each of the three signals sends at once.
			agent.mu.Lock()
			agent.reply = nil
			agent.mu.Unlock()

			t.Run("the targets change", func(t *testing.T) {
				f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
				waitCommands(t, agent, 2)
			})
			f.waitIdle(t)
		})
	}

	signals := []struct {
		name   string
		report func(f *engineFixture) model.Report
	}{
		{"a report echoes a non-empty revision", func(f *engineFixture) model.Report { return f.report("0123456789abcdef", "v1") }},
		{"the agent version differs", func(f *engineFixture) model.Report { return f.report("", "v2") }},
	}
	for _, sig := range signals {
		t.Run(sig.name, func(t *testing.T) {
			f := newEngineFixture(t)
			agent := &engineAgent{reply: func(model.Command) model.CommandResult {
				return model.CommandResult{Error: model.ErrTextMonitorOnly}
			}}
			f.startAgent(t, agent)
			f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
			waitCommands(t, agent, 1)
			f.waitIdle(t)
			f.ingest(t, f.host, f.report("", "v1"))
			f.clock.advance(24 * time.Hour)
			f.ingest(t, f.host, f.report("", "v1"))
			assertCommandCount(t, agent, 1)

			f.ingest(t, f.host, sig.report(f))
			waitCommands(t, agent, 2)
		})
	}

	t.Run("any other error keeps the ten-minute wait and is not remembered as a refusal", func(t *testing.T) {
		f := newEngineFixture(t)
		agent := &engineAgent{reply: func(model.Command) model.CommandResult {
			return model.CommandResult{Error: "invalid target"}
		}}
		f.startAgent(t, agent)
		f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
		waitCommands(t, agent, 1)
		f.waitIdle(t)
		f.clock.advance(11 * time.Minute)
		f.ingest(t, f.host, f.report("", "v1"))
		waitCommands(t, agent, 2)
	})
}

func TestIngestStoresEngineSamples(t *testing.T) {
	ctx := context.Background()
	f := newEngineFixture(t)
	f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
	web, err := f.org.EngineTargetByName(ctx, f.host.ID, "web")
	if err != nil {
		t.Fatalf("EngineTargetByName: %v", err)
	}
	otherHost := f.online(t, "db-2")
	foreign, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{HostID: otherHost.ID, Kind: model.EngineKindNginx, Name: "web"})
	if err != nil {
		t.Fatalf("SetEngineTarget: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherOrg := f.st.Org(other.ID)
	strangerHost, _, err := otherOrg.AddHost(ctx, "elsewhere")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	stranger, _, err := otherOrg.SetEngineTarget(ctx, store.EngineTargetInput{HostID: strangerHost.ID, Kind: model.EngineKindNginx, Name: "web"})
	if err != nil {
		t.Fatalf("SetEngineTarget (other org): %v", err)
	}

	r := report()
	r.Engines = []model.EngineSample{
		{TargetID: web.ID, Kind: model.EngineKindNginx, At: base.Add(-2 * time.Minute), Present: true,
			Nginx: &model.NginxSample{ActiveConnections: 4}},
		{TargetID: web.ID, Kind: model.EngineKindNginx, At: base.Add(-time.Minute), Present: false},
		{TargetID: web.ID, Kind: model.EngineKindNginx, Present: true, Nginx: &model.NginxSample{ActiveConnections: 9}},
		{TargetID: foreign.ID, Kind: model.EngineKindNginx, At: base, Present: true, Nginx: &model.NginxSample{}},
		{TargetID: stranger.ID, Kind: model.EngineKindNginx, At: base, Present: true, Nginx: &model.NginxSample{}},
		{TargetID: "ffffffff", Kind: model.EngineKindNginx, At: base, Present: true, Nginx: &model.NginxSample{}},
	}
	if _, err := f.Ingest(ctx, f.host, r); err != nil {
		t.Fatalf("Ingest with foreign targets must still succeed: %v", err)
	}
	got, _, err := f.EngineMetrics(ctx, f.actor, f.host, "web", time.Time{}, 0)
	if err != nil {
		t.Fatalf("EngineMetrics: %v", err)
	}
	if len(got) != 3 || !got[0].Present || got[1].Present || !got[2].Present ||
		got[2].At.IsZero() || got[2].Nginx.ActiveConnections != 9 {
		t.Errorf("stored = %+v, want present, absent and a stamped present sample", got)
	}
	for _, host := range []model.Host{otherHost} {
		other, _ := f.org.EngineSamples(ctx, foreign.ID, time.Time{}, 0, model.TierRaw)
		if len(other) != 0 {
			t.Errorf("%s's target was written to: %+v", host.Name, other)
		}
	}
	if theirs, _ := otherOrg.EngineSamples(ctx, stranger.ID, time.Time{}, 0, model.TierRaw); len(theirs) != 0 {
		t.Errorf("another organization's target was written to: %+v", theirs)
	}
	if !strings.Contains(f.log.String(), "engine samples dropped") {
		t.Errorf("a drop was not logged:\n%s", f.log.String())
	}

	before := len(got)
	f.ingest(t, f.host, report())
	if after, _, _ := f.EngineMetrics(ctx, f.actor, f.host, "web", time.Time{}, 0); len(after) != before {
		t.Errorf("a report with no engines key stored %d more", len(after)-before)
	}
}

func TestEngineSamplesRollUpAndPrune(t *testing.T) {
	ctx := context.Background()
	f := newEngineFixture(t)
	f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
	web, err := f.org.EngineTargetByName(ctx, f.host.ID, "web")
	if err != nil {
		t.Fatalf("EngineTargetByName: %v", err)
	}
	bucket := base.Truncate(5 * time.Minute).Add(-10 * time.Minute)
	for i, n := range []int64{2, 4} {
		sample := model.EngineSample{TargetID: web.ID, Kind: model.EngineKindNginx, At: bucket.Add(time.Duration(i) * time.Minute),
			Present: true, Nginx: &model.NginxSample{ActiveConnections: n}}
		if _, err := f.org.AddEngineSamples(ctx, f.host.ID, []model.EngineSample{sample}); err != nil {
			t.Fatalf("AddEngineSamples: %v", err)
		}
	}
	f.clock.advance(rollup5mDelay + time.Minute)
	f.rollup(ctx)
	rolled, err := f.org.EngineSamples(ctx, web.ID, time.Time{}, 0, model.Tier5m)
	if err != nil || len(rolled) != 1 || rolled[0].Nginx == nil || rolled[0].Nginx.ActiveConnections != 3 {
		t.Fatalf("5-minute engine samples = %+v, %v; want one bucket averaging 3", rolled, err)
	}

	f.clock.advance(f.retention + time.Hour)
	f.prune(ctx)
	if raw, _ := f.org.EngineSamples(ctx, web.ID, time.Time{}, 0, model.TierRaw); len(raw) != 0 {
		t.Errorf("raw engine samples after the prune = %+v, want none", raw)
	}
}
