package hub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

var (
	operatorViewer = Viewer{User: model.User{Email: "root@example.com", IsAdmin: true}}
	ownerViewer    = Viewer{User: model.User{Email: "owner@example.com"}, Role: model.RoleOwner}
)

// redisAt1 creates a Redis database and sets it back to revision 1, as one created before this release is.
func (f *dbFixture) redisAt1(t *testing.T, name string) model.Database {
	t.Helper()
	db, _, err := f.create(t, f.newDatabase(model.EngineRedis, name))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	if err := f.org.SetDatabaseStackRevision(context.Background(), db.ID, model.StackRevisionCommandLine); err != nil {
		t.Fatalf("SetDatabaseStackRevision: %v", err)
	}
	return db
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
