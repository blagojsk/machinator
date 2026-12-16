package hub

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// destroyFixture is a dbFixture with one running Redis database, its container reported running, and a fake agent.
type destroyFixture struct {
	*dbFixture
	agent *dbAgent
	db    model.Database
}

// alertingHandler hands every event to the recorder and to the real notifier, which is what opens and resolves
// alerts.
type alertingHandler struct {
	recorder *recorder
	notifier *alert.Notifier
}

func (h alertingHandler) Handle(ctx context.Context, orgID string, e model.Event) error {
	if err := h.recorder.Handle(ctx, orgID, e); err != nil {
		return err
	}
	return h.notifier.Handle(ctx, orgID, e)
}

func (h alertingHandler) SendTest(ctx context.Context, orgID string, channelID int64) error {
	return h.recorder.SendTest(ctx, orgID, channelID)
}

// withAlerts makes the service's events open and resolve alerts, as the running hub's do.
func (f *dbFixture) withAlerts(t *testing.T) {
	t.Helper()
	notifier, err := alert.New(f.st, alert.Config{})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	f.Service.handler = alertingHandler{recorder: f.events, notifier: notifier}
}

func newDestroyFixture(t *testing.T) *destroyFixture {
	t.Helper()
	f := newDBFixture(t)
	f.withAlerts(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(context.Background(), f.actor, f.newDatabase(model.EngineRedis, "cache"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	f.waitForEvent(t, "cache", "is running")
	return &destroyFixture{dbFixture: f, agent: agent, db: db}
}

// stackOf is the compose project the database's container is labelled with.
func (f *destroyFixture) stackOf() string { return "shop-production-db-" + f.db.ID }

// dbContainer is the database's container as a report carries it.
func (f *destroyFixture) dbContainer(state string) model.Container {
	c := container(model.DatabaseContainer(f.db.ID), state)
	c.Labels = map[string]string{composeProjectLabel: f.stackOf()}
	return c
}

func (f *destroyFixture) reportWith(containers ...model.Container) model.Report {
	r := report()
	r.Containers = containers
	return r
}

// removeCommands is what the agent was asked to remove.
func (f *destroyFixture) removeCommands() []model.Command {
	var out []model.Command
	for _, c := range f.agent.commands() {
		if c.Kind == model.RemoveDatabase {
			out = append(out, c)
		}
	}
	return out
}

func (f *destroyFixture) gone(t *testing.T) bool {
	t.Helper()
	_, err := f.Database(context.Background(), f.actor, f.db.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Database: %v", err)
	}
	return err != nil
}

func (f *destroyFixture) waitGone(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !f.gone(t) {
		if time.Now().After(deadline) {
			t.Fatal("the database row never went")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *destroyFixture) openAlerts(t *testing.T) []store.Alert {
	t.Helper()
	alerts, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	var out []store.Alert
	for _, a := range alerts {
		if a.Kind == model.EventContainerExited || a.Kind == model.EventStackDegraded {
			out = append(out, a)
		}
	}
	return out
}

func eventsOfKind(t *testing.T, f *fixture, kind string) []model.Event {
	t.Helper()
	events, err := f.org.Events(context.Background(), store.EventFilter{Kind: kind})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

func TestDestroyDatabase(t *testing.T) {
	ctx := context.Background()

	t.Run("the happy path: one command, two events naming the actor, the row and what hangs off it gone", func(t *testing.T) {
		f := newDestroyFixture(t)
		target := f.addStorageTarget(t, "offsite")
		if _, err := f.SetBackupSchedule(ctx, f.actor, f.db, model.BackupSchedule{
			EveryHours: 24, Keep: 3, TargetID: target.ID}); err != nil {
			t.Fatalf("SetBackupSchedule: %v", err)
		}
		if _, err := f.BackupDatabase(ctx, f.actor, f.db, target.ID, "operator"); err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		f.settledBackups(t, f.db.ID, 1)
		notices, cancel := f.Subscribe(f.orgID)
		defer cancel()

		if err := f.DestroyDatabase(ctx, f.actor, f.db); err != nil {
			t.Fatalf("DestroyDatabase: %v", err)
		}
		f.waitForEvent(t, "cache", "its container and its volume removed from db-1")
		cmds := f.removeCommands()
		if len(cmds) != 1 || cmds[0].Target != model.DatabaseContainer(f.db.ID) || cmds[0].Deploy != nil ||
			cmds[0].Backup != nil || cmds[0].Task != nil || cmds[0].Proxy != nil {
			t.Fatalf("commands = %+v, want one remove_database naming the container and nothing else", cmds)
		}
		if !f.gone(t) {
			t.Error("the row is still there")
		}
		if _, err := f.org.BackupScheduleFor(ctx, f.db.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the schedule: %v, want not found", err)
		}
		if rows, err := f.org.ListBackups(ctx, f.db.ID, 0); err != nil || len(rows) != 0 {
			t.Errorf("backups = %+v, %v, want none", rows, err)
		}

		var first, second *model.Event
		events, err := f.Events(ctx, f.actor, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatal(err)
		}
		for i := range events {
			e := events[i]
			switch {
			case strings.HasPrefix(e.Message, "database cache: removal of its container and volume from db-1 requested by"):
				first = &events[i]
			case strings.HasPrefix(e.Message, "database cache, its container and its volume removed from db-1"):
				second = &events[i]
			}
		}
		if first == nil || second == nil {
			t.Fatalf("events = %+v, want both action events", events)
		}
		if first.Actor != "operator" || second.Actor != "operator" || second.Severity != model.Info ||
			!strings.HasSuffix(second.Message, "its backups stay under machinator/"+f.orgID+"/"+f.db.ID+"/") {
			t.Errorf("first = %+v, second = %+v", first, second)
		}
		if got := len(eventsOfKind(t, f.fixture, model.EventContainerRecovered)); got != 0 {
			t.Errorf("%d recovery events with no alert open", got)
		}
		sawNotice := false
		for !sawNotice {
			select {
			case u := <-notices:
				sawNotice = u.Work != nil && u.Work.Kind == WorkDatabase && u.Work.State == "removed" && u.Work.Done
			case <-time.After(5 * time.Second):
				t.Fatal("no removed notice")
			}
		}
	})

	failures := []struct {
		name     string
		reply    string
		sentence string
	}{
		{"a host that answers not ok", "volume busy: secret-tool-output", "the host could not remove it"},
		{"an agent that does not know the kind", model.UnknownKindText(model.RemoveDatabase),
			"the host's agent is older than this release, nothing was removed"},
	}
	for _, tc := range failures {
		t.Run(tc.name+" leaves everything as it was, and a second destroy is accepted", func(t *testing.T) {
			f := newDestroyFixture(t)
			f.agent.mu.Lock()
			f.agent.fail, f.agent.failKind = tc.reply, model.RemoveDatabase
			f.agent.mu.Unlock()
			if err := f.DestroyDatabase(ctx, f.actor, f.db); err != nil {
				t.Fatalf("DestroyDatabase: %v", err)
			}
			e := f.waitForEvent(t, "cache", "removal from db-1 failed: ")
			if e.Severity != model.Warning || !strings.HasSuffix(e.Message, ": "+tc.sentence) ||
				strings.Contains(e.Message, "secret-tool-output") || e.Actor != "operator" {
				t.Errorf("event = %+v", e)
			}
			if f.gone(t) {
				t.Fatal("the row went")
			}
			f.agent.mu.Lock()
			f.agent.fail = ""
			f.agent.mu.Unlock()
			deadline := time.Now().Add(5 * time.Second)
			for {
				err := f.DestroyDatabase(ctx, f.actor, f.db)
				if err == nil {
					break
				}
				if !errors.Is(err, ErrDatabaseRemoving) || time.Now().After(deadline) {
					t.Fatalf("second DestroyDatabase: %v", err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			f.waitGone(t)
		})
	}

	t.Run("a transport error: the host did not answer", func(t *testing.T) {
		f := newDBFixture(t)
		db := f.silentDatabase(t, model.EngineRedis, "cache", model.DatabaseRunning)
		if err := f.DestroyDatabase(ctx, f.actor, db); err != nil {
			t.Fatalf("DestroyDatabase: %v", err)
		}
		e := f.waitForEvent(t, "cache", "removal from db-1 failed: ")
		if !strings.HasSuffix(e.Message, ": the host did not answer") || e.Severity != model.Warning {
			t.Errorf("event = %+v", e)
		}
		if _, err := f.Database(ctx, f.actor, db.ID); err != nil {
			t.Errorf("the row: %v", err)
		}
	})

	t.Run("five refusals queue nothing and write no event", func(t *testing.T) {
		tests := []struct {
			name  string
			setup func(f *destroyFixture) model.Database
			want  error
		}{
			{"still being created", func(f *destroyFixture) model.Database {
				return f.silentDatabase(t, model.EngineRedis, "young", model.DatabaseCreating)
			}, ErrDatabaseCreating},
			{"a restore in flight", func(f *destroyFixture) model.Database {
				if err := f.beginRestore(f.db.ID); err != nil {
					t.Fatal(err)
				}
				return f.db
			}, ErrRestoreInFlight},
			{"a re-apply in flight", func(f *destroyFixture) model.Database {
				if !f.claimReapply(StackKey(model.StackDatabase, f.db.ID)) {
					t.Fatal("claim")
				}
				return f.db
			}, ErrStackReapplying},
			{"a destroy in flight", func(f *destroyFixture) model.Database {
				if err := f.beginRemoval(f.db.ID); err != nil {
					t.Fatal(err)
				}
				return f.db
			}, ErrDatabaseRemoving},
			{"an offline host", func(f *destroyFixture) model.Database {
				return f.offlineDatabase(t)
			}, ErrHostUnreachable},
			{"an offline host with a restore in flight", func(f *destroyFixture) model.Database {
				db := f.offlineDatabase(t)
				if err := f.beginRestore(db.ID); err != nil {
					t.Fatal(err)
				}
				return db
			}, ErrHostUnreachable},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				f := newDestroyFixture(t)
				db := tc.setup(f)
				f.events.take()
				before := len(f.agent.commands())
				err := f.DestroyDatabase(ctx, f.actor, db)
				if !errors.Is(err, tc.want) {
					t.Fatalf("DestroyDatabase = %v, want %v", err, tc.want)
				}
				time.Sleep(100 * time.Millisecond)
				if got := len(f.agent.commands()); got != before {
					t.Errorf("%d commands queued", got-before)
				}
				if events := f.events.take(); len(events) != 0 {
					t.Errorf("events = %+v, want none", events)
				}
			})
		}
	})

	t.Run("a row that was created before the deploy budget is destroyable", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		db := f.silentDatabase(t, model.EngineRedis, "lost", model.DatabaseCreating)
		f.clock.advance(f.deployTimeout + deployGrace + time.Second)
		if err := f.DestroyDatabase(ctx, f.actor, db); err != nil {
			t.Fatalf("DestroyDatabase: %v", err)
		}
		f.waitForEvent(t, "lost", "removed from db-1")
	})

	t.Run("a restore and a re-apply are refused while a destroy is in flight", func(t *testing.T) {
		f := newDestroyFixture(t)
		if err := f.beginRemoval(f.db.ID); err != nil {
			t.Fatal(err)
		}
		_, _, err := f.RestoreBackup(ctx, f.actor, model.Backup{ID: "b1", DatabaseID: f.db.ID, Status: model.BackupSucceeded})
		if !errors.Is(err, ErrDatabaseRemoving) {
			t.Errorf("RestoreBackup = %v, want ErrDatabaseRemoving", err)
		}
		if err := f.claimDatabaseReapply(f.db.ID); !errors.Is(err, ErrDatabaseRemoving) {
			t.Errorf("claimDatabaseReapply = %v, want ErrDatabaseRemoving", err)
		}
		f.endRemoval(f.db.ID)
		if err := f.claimDatabaseReapply(f.db.ID); err != nil {
			t.Errorf("claimDatabaseReapply after the destroy: %v", err)
		}
	})

	t.Run("a principal that may not operate, and another organization's database", func(t *testing.T) {
		f := newDestroyFixture(t)
		viewer := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "v"},
			Reach: model.ReachProjects(map[string]model.Role{f.project.ID: model.RoleViewer})}
		if err := f.DestroyDatabase(ctx, viewer, f.db); !errors.Is(err, ErrForbidden) {
			t.Errorf("a viewer: %v, want ErrForbidden", err)
		}
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		stranger := model.Principal{OrgID: other.ID, Token: &model.Token{Name: "x"}, Reach: model.ReachAll()}
		if err := f.DestroyDatabase(ctx, stranger, f.db); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("another organization: %v, want not found", err)
		}
		if len(f.removeCommands()) != 0 {
			t.Error("a command was queued")
		}
	})

	t.Run("DeleteDatabase still sends no command", func(t *testing.T) {
		f := newDestroyFixture(t)
		before := len(f.agent.commands())
		if err := f.DeleteDatabase(ctx, f.actor, f.db); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if got := len(f.agent.commands()); got != before {
			t.Errorf("DeleteDatabase queued %d commands", got-before)
		}
	})
}

// silentDatabase records a database straight in the store, with no deploy and no agent behind it.
func (f *dbFixture) silentDatabase(t *testing.T, engine model.DatabaseEngine, name string,
	status model.DatabaseStatus) model.Database {
	t.Helper()
	db, err := f.org.AddDatabase(context.Background(), model.Database{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, HostID: f.host.ID, Name: name, Engine: engine,
		Version: engine.DefaultVersion(),
	}, "pw")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	if err := f.org.SetDatabaseStatus(context.Background(), db.ID, status); err != nil {
		t.Fatalf("SetDatabaseStatus: %v", err)
	}
	db.Status = status
	return db
}

// offlineDatabase is a database on a host that has never reported.
func (f *destroyFixture) offlineDatabase(t *testing.T) model.Database {
	t.Helper()
	host := f.addHost(t, "silent")
	db, err := f.org.AddDatabase(context.Background(), model.Database{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, HostID: host.ID, Name: "far", Engine: model.EngineRedis,
		Version: model.EngineRedis.DefaultVersion(),
	}, "pw")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	if err := f.org.SetDatabaseStatus(context.Background(), db.ID, model.DatabaseRunning); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDestroyClaimsAreExclusive(t *testing.T) {
	f := newDestroyFixture(t)
	other := func(name string) func() error {
		switch name {
		case "re-apply":
			return func() error { return f.claimDatabaseReapply(f.db.ID) }
		default:
			return func() error { return f.beginRestore(f.db.ID) }
		}
	}
	release := map[string]func(){
		"re-apply": func() { f.releaseReapply(StackKey(model.StackDatabase, f.db.ID)) },
		"restore":  func() { f.endRestore(f.db.ID) },
	}
	for _, name := range []string{"re-apply", "restore"} {
		t.Run("destroy against "+name, func(t *testing.T) {
			for i := range 300 {
				var wg sync.WaitGroup
				start := make(chan struct{})
				results := make([]error, 2)
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					results[0] = f.beginRemoval(f.db.ID)
				}()
				go func() {
					defer wg.Done()
					<-start
					results[1] = other(name)()
				}()
				close(start)
				wg.Wait()
				accepted := 0
				for _, err := range results {
					if err == nil {
						accepted++
					}
				}
				if accepted != 1 {
					t.Fatalf("round %d: %d accepted (%v), want exactly one", i, accepted, results)
				}
				f.endRemoval(f.db.ID)
				release[name]()
			}
		})
	}
}

// TestDestroyAlerts covers the alerts a destroy's end resolves, and the two orders of ingest and a destroy's end.
func TestDestroyAlerts(t *testing.T) {
	ctx := context.Background()

	t.Run("a destroy that ends ok resolves both alerts and leaves another database's alert open", func(t *testing.T) {
		f := newDestroyFixture(t)
		neighbour := f.silentDatabase(t, model.EngineRedis, "neighbour", model.DatabaseRunning)
		nc := container(model.DatabaseContainer(neighbour.ID), "running")
		nc.Labels = map[string]string{composeProjectLabel: "shop-production-db-" + neighbour.ID}
		f.ingest(t, f.host, f.reportWith(nc))
		f.ingest(t, f.host, f.reportWith())
		openBoth2 := len(f.openAlerts(t))
		if openBoth2 != 2 {
			t.Fatalf("%d alerts open, want the neighbour's two", openBoth2)
		}
		f.ingest(t, f.host, f.reportWith(f.dbContainer("running")))
		f.ingest(t, f.host, f.reportWith())
		if got := len(f.openAlerts(t)); got != 4 {
			t.Fatalf("%d alerts open, want four", got)
		}
		if err := f.DestroyDatabase(ctx, f.actor, f.db); err != nil {
			t.Fatal(err)
		}
		f.waitGone(t)
		deadline := time.Now().Add(5 * time.Second)
		for len(f.openAlerts(t)) != 2 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		for _, a := range f.openAlerts(t) {
			if !strings.HasSuffix(a.Subject, neighbour.ID) {
				t.Errorf("alert %+v for the destroyed database is still open", a)
			}
		}
		if got := len(f.openAlerts(t)); got != 2 {
			t.Errorf("%d alerts open, want the neighbour's two", got)
		}
	})

	t.Run("a destroy that times out after a report dropped the container keeps the alerts, and a second resolves them", func(t *testing.T) {
		f := newDBFixture(t)
		f.withAlerts(t)
		db := f.silentDatabase(t, model.EngineRedis, "cache", model.DatabaseRunning)
		d := &destroyFixture{dbFixture: f, db: db}
		d.ingest(t, f.host, d.reportWith(d.dbContainer("running")))
		if err := f.DestroyDatabase(ctx, f.actor, db); err != nil {
			t.Fatal(err)
		}
		d.ingest(t, f.host, d.reportWith())
		f.waitForEvent(t, "cache", "the host did not answer")
		if got := len(d.openAlerts(t)); got != 2 {
			t.Fatalf("%d alerts open, want both", got)
		}
		if len(eventsOfKind(t, f.fixture, model.EventContainerRecovered)) != 0 {
			t.Error("a recovery was emitted by a failed destroy")
		}
		fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := f.DestroyDatabase(ctx, f.actor, db)
			if err == nil {
				break
			}
			if !errors.Is(err, ErrDatabaseRemoving) || time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		d.waitGone(t)
		for len(d.openAlerts(t)) != 0 && time.Now().Before(deadline.Add(5*time.Second)) {
			time.Sleep(20 * time.Millisecond)
		}
		if got := d.openAlerts(t); len(got) != 0 {
			t.Errorf("alerts still open: %+v", got)
		}
	})

	// the two interleavings, each side held before it takes removalEndMu
	orders := []struct {
		name         string
		ingestFirst  bool
		wantExitedEv int
	}{
		{"ingest then end", true, 1},
		{"end then ingest", false, 0},
	}
	for _, tc := range orders {
		t.Run(tc.name, func(t *testing.T) {
			f := newDBFixture(t)
			f.withAlerts(t)
			db := f.silentDatabase(t, model.EngineRedis, "cache", model.DatabaseRunning)
			d := &destroyFixture{dbFixture: f, db: db}
			d.ingest(t, f.host, d.reportWith(d.dbContainer("running")))

			reached := map[string]chan struct{}{"ingest": make(chan struct{}), "destroy": make(chan struct{})}
			release := map[string]chan struct{}{"ingest": make(chan struct{}), "destroy": make(chan struct{})}
			var once sync.Map
			f.beforeRemovalEnd = func(side string) {
				if _, dup := once.LoadOrStore(side, true); dup {
					return
				}
				close(reached[side])
				<-release[side]
			}
			agent := &dbAgent{}
			fakeAgent(t, f.fixture, f.host.ID, agent.reply)
			if err := f.DestroyDatabase(ctx, f.actor, db); err != nil {
				t.Fatal(err)
			}
			<-reached["destroy"]
			ingested := make(chan struct{})
			go func() {
				defer close(ingested)
				_, _ = f.Ingest(ctx, f.host, d.reportWith())
			}()
			<-reached["ingest"]
			first, second := "destroy", "ingest"
			if tc.ingestFirst {
				first, second = "ingest", "destroy"
			}
			close(release[first])
			time.Sleep(150 * time.Millisecond)
			close(release[second])
			<-ingested
			d.waitGone(t)
			deadline := time.Now().Add(5 * time.Second)
			for len(d.openAlerts(t)) != 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if got := d.openAlerts(t); len(got) != 0 {
				t.Errorf("alerts open: %+v", got)
			}
			if got := len(eventsOfKind(t, f.fixture, model.EventContainerExited)); got != tc.wantExitedEv {
				t.Errorf("%d container_exited events, want %d", got, tc.wantExitedEv)
			}
		})
	}

	t.Run("unordered, many times, no alert is ever left open", func(t *testing.T) {
		for i := range 20 {
			f := newDBFixture(t)
			f.withAlerts(t)
			db := f.silentDatabase(t, model.EngineRedis, "cache", model.DatabaseRunning)
			d := &destroyFixture{dbFixture: f, db: db}
			d.ingest(t, f.host, d.reportWith(d.dbContainer("running")))
			fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(2)
			go func() { defer wg.Done(); <-start; _ = f.DestroyDatabase(ctx, f.actor, db) }()
			go func() { defer wg.Done(); <-start; _, _ = f.Ingest(ctx, f.host, d.reportWith()) }()
			close(start)
			wg.Wait()
			d.waitGone(t)
			deadline := time.Now().Add(5 * time.Second)
			for len(d.openAlerts(t)) != 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if got := d.openAlerts(t); len(got) != 0 {
				t.Fatalf("round %d: alerts open: %+v", i, got)
			}
		}
	})
}
