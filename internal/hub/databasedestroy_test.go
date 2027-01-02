package hub

import (
	"context"
	"testing"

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
	db, _, err := f.create(t, f.newDatabase(model.EngineRedis, "cache"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	return &destroyFixture{dbFixture: f, agent: agent, db: db}
}

// stackOf is the compose project the database's container is labelled with.
func (f *destroyFixture) stackOf() string { return "shop-production-db-" + f.db.ID }

func eventsOfKind(t *testing.T, f *fixture, kind string) []model.Event {
	t.Helper()
	events, err := f.org.Events(context.Background(), store.EventFilter{Kind: kind})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}
