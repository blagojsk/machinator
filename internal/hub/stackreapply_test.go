package hub

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

var (
	operatorViewer = Viewer{User: model.User{Email: "root@example.com", IsAdmin: true}}
	ownerViewer    = Viewer{User: model.User{Email: "owner@example.com"}, Role: model.RoleOwner}
)

// redisAt1 creates a Redis database and sets it back to revision 1, as one created before this release is.
func (f *dbFixture) redisAt1(t *testing.T, name string) model.Database {
	t.Helper()
	db, _, err := f.CreateDatabase(context.Background(), f.actor, f.newDatabase(model.EngineRedis, name))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	if err := f.org.SetDatabaseStackRevision(context.Background(), db.ID, model.StackRevisionCommandLine); err != nil {
		t.Fatalf("SetDatabaseStackRevision: %v", err)
	}
	return db
}

func (f *dbFixture) revision(t *testing.T, id string) int {
	t.Helper()
	got, err := f.org.DatabaseStackRevision(context.Background(), id)
	if err != nil {
		t.Fatalf("DatabaseStackRevision: %v", err)
	}
	return got
}

func kinds(cmds []model.Command) []model.CommandKind {
	out := make([]model.CommandKind, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, c.Kind)
	}
	return out
}

func TestReapplyDatabaseStack(t *testing.T) {
	ctx := context.Background()

	t.Run("the save, then the deploy, then revision 2, and one event naming the operator", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		db := f.redisAt1(t, "cache")
		before := len(agent.commands())

		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); err != nil {
			t.Fatalf("ReapplyDatabaseStack: %v", err)
		}
		e := f.waitForEvent(t, "cache", "stack re-applied by root@example.com")
		if strings.Contains(e.Message, "failed") || e.Actor != "root@example.com" || e.Kind != model.EventAction {
			t.Errorf("event = %+v, want an action naming the operator and no failure", e)
		}
		if got := kinds(agent.commands()[before:]); len(got) != 2 || got[0] != model.SaveDatabase ||
			got[1] != model.DeployApplication {
			t.Errorf("commands = %v, want save_database then deploy_application", got)
		}
		save := agent.commands()[before]
		if save.Backup == nil || save.Backup.Container != model.DatabaseContainer(db.ID) || save.Backup.Password == "" {
			t.Errorf("save command = %+v, want the database's container and password", save.Backup)
		}
		deploy := agent.commands()[before+1]
		if deploy.Deploy == nil || !strings.Contains(deploy.Deploy.Compose, "MACHINATOR_REDIS_PASSWORD") ||
			strings.Contains(deploy.Deploy.Compose, "--requirepass") {
			t.Errorf("deploy compose = %q, want this release's Redis stack", deploy.Deploy.Compose)
		}
		if got := f.revision(t, db.ID); got != model.StackRevisionEnvFile {
			t.Errorf("revision = %d, want %d", got, model.StackRevisionEnvFile)
		}
		rows, err := f.StacksToReapply(ctx, operatorViewer)
		if err != nil || len(rows) != 0 {
			t.Errorf("StacksToReapply = %+v, %v, want the row gone", rows, err)
		}
	})

	t.Run("a failed deploy keeps revision 1 and the event says failed without the agent's words", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		db := f.redisAt1(t, "cache")
		agent.mu.Lock()
		agent.fail, agent.failKind = "compose said: password=hunter2 exploded", model.DeployApplication
		agent.mu.Unlock()

		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); err != nil {
			t.Fatalf("ReapplyDatabaseStack: %v", err)
		}
		e := f.waitForEvent(t, "cache", "re-applied by root@example.com; failed")
		if strings.Contains(e.Message, "hunter2") || strings.Contains(e.Message, "exploded") {
			t.Errorf("event %q holds the agent's output", e.Message)
		}
		if got := f.revision(t, db.ID); got != model.StackRevisionCommandLine {
			t.Errorf("revision = %d, want it left at 1", got)
		}
	})

	t.Run("a save that did not answer ok sends no deploy", func(t *testing.T) {
		for _, tc := range []struct {
			name, fail, want string
		}{
			{"an agent older than this release", model.UnknownKindText(model.SaveDatabase), "agent is older than this release"},
			{"redis refusing the save", "backup: redis did not answer OK to SAVE", "the snapshot could not be saved"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newDBFixture(t)
				agent := &dbAgent{}
				fakeAgent(t, f.fixture, f.host.ID, agent.reply)
				db := f.redisAt1(t, "cache")
				agent.mu.Lock()
				agent.fail, agent.failKind = tc.fail, model.SaveDatabase
				agent.mu.Unlock()
				before := len(agent.commands())

				if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); err != nil {
					t.Fatalf("ReapplyDatabaseStack: %v", err)
				}
				f.waitForEvent(t, "cache", tc.want)
				if got := kinds(agent.commands()[before:]); len(got) != 1 || got[0] != model.SaveDatabase {
					t.Errorf("commands = %v, want the save alone", got)
				}
				if got := f.revision(t, db.ID); got != model.StackRevisionCommandLine {
					t.Errorf("revision = %d, want 1", got)
				}
				got, _ := f.Database(ctx, f.actor, db.ID)
				if got.Status != model.DatabaseRunning {
					t.Errorf("status = %q, want the database left running", got.Status)
				}
			})
		}
	})

	t.Run("a second press while the first is in flight sends nothing", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		gate := make(chan struct{})
		var once sync.Once
		fakeAgent(t, f.fixture, f.host.ID, func(cmd model.Command) model.CommandResult {
			if cmd.Kind == model.SaveDatabase {
				<-gate
			}
			return agent.reply(cmd)
		})
		db := f.redisAt1(t, "cache")
		before := len(agent.commands())
		release := func() { once.Do(func() { close(gate) }) }
		defer release()

		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); err != nil {
			t.Fatalf("first press: %v", err)
		}
		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, db.ID); !errors.Is(err, ErrStackReapplying) {
			t.Fatalf("second press = %v, want ErrStackReapplying", err)
		}
		rows, _ := f.StacksToReapply(ctx, operatorViewer)
		if len(rows) != 1 || !rows[0].Reapplying {
			t.Errorf("rows = %+v, want the one row marked re-applying", rows)
		}
		release()
		f.waitForEvent(t, "cache", "stack re-applied by")
		if n := len(agent.commands()) - before; n != 2 {
			t.Errorf("%d commands were sent, want one save and one deploy", n)
		}
		// The flag is gone once the work ends, so a later press is accepted again (and refused as not listed).
		deadline := time.Now().Add(5 * time.Second)
		for f.isReapplying(StackKey(model.StackDatabase, db.ID)) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if f.isReapplying(StackKey(model.StackDatabase, db.ID)) {
			t.Error("the in-flight flag was never cleared")
		}
	})

	t.Run("refusals", func(t *testing.T) {
		f := newDBFixture(t)
		agent := &dbAgent{}
		fakeAgent(t, f.fixture, f.host.ID, agent.reply)
		redis := f.redisAt1(t, "cache")
		pg, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "orders"))
		if err != nil {
			t.Fatal(err)
		}
		f.settledDatabase(t, pg.ID)
		if err := f.org.SetDatabaseStackRevision(ctx, pg.ID, 1); err != nil {
			t.Fatal(err)
		}
		current, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EngineRedis, "fresh"))
		if err != nil {
			t.Fatal(err)
		}
		f.settledDatabase(t, current.ID)
		before := len(agent.commands())

		tests := []struct {
			name   string
			viewer Viewer
			id     string
			want   error
		}{
			{"the owner of the organization", ownerViewer, redis.ID, ErrForbidden},
			{"a PostgreSQL database", operatorViewer, pg.ID, store.ErrNotFound},
			{"a Redis database already at 2", operatorViewer, current.ID, store.ErrNotFound},
			{"a database that does not exist", operatorViewer, "00000000", store.ErrNotFound},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				if err := f.ReapplyDatabaseStack(ctx, tc.viewer, tc.id); !errors.Is(err, tc.want) {
					t.Errorf("error = %v, want %v", err, tc.want)
				}
			})
		}
		if err := f.org.SetHostOnline(ctx, f.host.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := f.ReapplyDatabaseStack(ctx, operatorViewer, redis.ID); !errors.Is(err, ErrHostUnreachable) {
			t.Errorf("an offline host: error = %v, want ErrHostUnreachable", err)
		}
		if n := len(agent.commands()) - before; n != 0 {
			t.Errorf("%d commands were sent by refused re-applies", n)
		}
	})
}

func TestStacksToReapplyIsForThePlatformOperator(t *testing.T) {
	ctx := context.Background()
	f := newDBFixture(t)
	fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
	db := f.redisAt1(t, "cache")

	if _, err := f.StacksToReapply(ctx, ownerViewer); !errors.Is(err, ErrForbidden) {
		t.Errorf("an owner: error = %v, want ErrForbidden", err)
	}
	rows, err := f.StacksToReapply(ctx, operatorViewer)
	if err != nil || len(rows) != 1 || rows[0].ID != db.ID || rows[0].HostName != "db-1" || rows[0].Reapplying {
		t.Errorf("rows = %+v, %v, want the one Redis database", rows, err)
	}
}

func TestStartingTheServiceReappliesNothing(t *testing.T) {
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	f.redisAt1(t, "cache")
	before := len(agent.commands())
	time.Sleep(300 * time.Millisecond)
	if n := len(agent.commands()) - before; n != 0 {
		t.Errorf("%d commands were queued with stacks at revision 1 and nobody asking", n)
	}
}

func attachedTunnel(t *testing.T, revision int) (*deployFixture, *deployAgent) {
	t.Helper()
	f := newTunnelFixture(t, &fakeTunnelProvider{})
	agent := &deployAgent{tunnelRevision: revision}
	startDeployAgent(t, f, agent, f.host.ID)
	f.setDomain(t, f.host, "shop.example.com", 8080)
	cred := f.addTunnelCredential(t, "cf")
	if _, err := f.AttachTunnel(context.Background(), f.actor, f.host, cred); err != nil {
		t.Fatalf("AttachTunnel: %v", err)
	}
	waitForEvents(t, f, model.EventTunnelConfigured, 1)
	return f, agent
}

func TestAttachTunnelRecordsTheAgentsRevision(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name           string
		reported, want int
	}{
		{"an agent of this release", 2, 2},
		{"an agent that reports nothing", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := attachedTunnel(t, tc.reported)
			deadline := time.Now().Add(5 * time.Second)
			var got int
			for time.Now().Before(deadline) {
				got, _ = f.org.HostTunnelStackRevision(ctx, f.host.ID)
				if got == tc.want {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if got != tc.want {
				t.Errorf("revision = %d, want %d", got, tc.want)
			}
			rows, err := f.StacksToReapply(ctx, operatorViewer)
			if err != nil || (len(rows) == 1) != (tc.want == 1) {
				t.Errorf("rows = %+v, %v, want the tunnel listed only at revision 1", rows, err)
			}
		})
	}
}

func TestReapplyTunnel(t *testing.T) {
	ctx := context.Background()

	t.Run("an updated agent takes the tunnel to revision 2", func(t *testing.T) {
		f, agent := attachedTunnel(t, 0)
		agent.mu.Lock()
		agent.tunnelRevision = 2
		agent.mu.Unlock()
		before := len(agent.commands())
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); err != nil {
			t.Fatalf("ReapplyTunnel: %v", err)
		}
		e := lastEventContaining(t, f, f.host.Name, "re-applied by root@example.com")
		if strings.Contains(e.Message, "; ") || e.Actor != "root@example.com" {
			t.Errorf("event = %+v, want a plain success naming the operator", e)
		}
		if got, _ := f.org.HostTunnelStackRevision(ctx, f.host.ID); got != 2 {
			t.Errorf("revision = %d, want 2", got)
		}
		if n := len(agent.commands()) - before; n != 1 {
			t.Errorf("%d commands were sent, want the one configure_tunnel", n)
		}
	})

	t.Run("an agent that reports nothing stays listed and the event says so", func(t *testing.T) {
		f, _ := attachedTunnel(t, 0)
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); err != nil {
			t.Fatalf("ReapplyTunnel: %v", err)
		}
		lastEventContaining(t, f, f.host.Name, "agent not updated, token still on its command line")
		if got, _ := f.org.HostTunnelStackRevision(ctx, f.host.ID); got != 1 {
			t.Errorf("revision = %d, want 1", got)
		}
	})

	t.Run("a failure keeps revision 1 and says failed without the agent's words", func(t *testing.T) {
		f, agent := attachedTunnel(t, 2)
		if err := f.org.SetHostTunnelStackRevision(ctx, f.host.ID, 1); err != nil {
			t.Fatal(err)
		}
		agent.mu.Lock()
		agent.fail = "docker: token=sentinel-secret was refused"
		agent.mu.Unlock()
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); err != nil {
			t.Fatalf("ReapplyTunnel: %v", err)
		}
		e := lastEventContaining(t, f, f.host.Name, "re-applied by root@example.com; failed")
		if strings.Contains(e.Message, "sentinel-secret") {
			t.Errorf("event %q holds the agent's output", e.Message)
		}
		if got, _ := f.org.HostTunnelStackRevision(ctx, f.host.ID); got != 1 {
			t.Errorf("revision = %d, want 1", got)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		f, agent := attachedTunnel(t, 0)
		before := len(agent.commands())
		if err := f.ReapplyTunnel(ctx, ownerViewer, f.host.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("an owner: error = %v, want ErrForbidden", err)
		}
		if err := f.ReapplyTunnel(ctx, operatorViewer, "00000000"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("an unknown host: error = %v, want ErrNotFound", err)
		}
		if err := f.org.SetHostOnline(ctx, f.host.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); !errors.Is(err, ErrHostUnreachable) {
			t.Errorf("an offline host: error = %v, want ErrHostUnreachable", err)
		}
		if n := len(agent.commands()) - before; n != 0 {
			t.Errorf("%d commands were sent by refused re-applies", n)
		}
	})

	t.Run("a second press while the first is in flight sends one command", func(t *testing.T) {
		f, agent := attachedTunnel(t, 0)
		before := len(agent.commands())
		key := StackKey(model.StackTunnel, f.host.ID)
		if !f.claimReapply(key) {
			t.Fatal("the key was taken")
		}
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); !errors.Is(err, ErrStackReapplying) {
			t.Errorf("error = %v, want ErrStackReapplying", err)
		}
		f.releaseReapply(key)
		if err := f.ReapplyTunnel(ctx, operatorViewer, f.host.ID); err != nil {
			t.Fatalf("ReapplyTunnel: %v", err)
		}
		lastEventContaining(t, f, f.host.Name, "re-applied by")
		if n := len(agent.commands()) - before; n != 1 {
			t.Errorf("%d commands were sent, want 1", n)
		}
	})
}

// lastEventContaining polls the action events naming subject for one whose message contains want.
func lastEventContaining(t *testing.T, f *deployFixture, subject, want string) model.Event {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		events, err := f.Events(context.Background(), f.actor, store.EventFilter{Kind: model.EventAction, Subject: subject})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		for _, e := range events {
			if strings.Contains(e.Message, want) {
				return e
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for an action event on %q containing %q", subject, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
