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

func (f *engineFixture) set(t *testing.T, in EngineInput) model.EngineTarget {
	t.Helper()
	target, _, err := f.org.SetEngineTarget(context.Background(), store.EngineTargetInput{
		HostID: f.host.ID, Kind: in.Kind, Name: in.Name, DatabaseID: in.Database, URL: in.URL,
	})
	if err != nil {
		t.Fatalf("SetEngineTarget(%+v): %v", in, err)
	}
	return target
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
