package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

type rotationFixture struct {
	svc     *Service
	st      *store.Store
	dsn     string
	orgs    []string
	fileB64 string
	logs    *syncBuffer
	now     time.Time
}

// newRotationFixture is a hub in wrapped mode whose active data key is keyAge old, with two organizations and a person
// with a second factor.
func newRotationFixture(t *testing.T, every, keyAge time.Duration) *rotationFixture {
	t.Helper()
	ctx := context.Background()
	f := &rotationFixture{dsn: storetest.DSN(t), logs: &syncBuffer{}, now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	var err error
	if f.st, err = store.Open(ctx, f.dsn); err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = f.st.Close() })
	file := make([]byte, 32)
	if _, err := rand.Read(file); err != nil {
		t.Fatal(err)
	}
	f.fileB64 = base64.StdEncoding.EncodeToString(file)
	f.st.Clock = func() time.Time { return f.now.Add(-keyAge) }
	if adopted, err := f.st.AdoptKeyFile(ctx, file, ""); err != nil || !adopted {
		t.Fatalf("AdoptKeyFile = %v, %v", adopted, err)
	}
	if err := f.st.UseKeyFiles(ctx, file); err != nil {
		t.Fatalf("UseKeyFiles: %v", err)
	}
	f.st.Clock = func() time.Time { return f.now }
	for _, name := range []string{"a", "b"} {
		rec, err := f.st.AddOrganization(ctx, name)
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		f.orgs = append(f.orgs, rec.ID)
	}
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: "person@example.test"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := f.st.StartTOTPEnrolment(ctx, user.ID, "JBSWY3DPEHPK3PXP", f.now); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.svc = New(f.st, Config{Logger: logger, Clock: func() time.Time { return f.now }, SecretsRotateEvery: every}, nil)
	return f
}

// actions are an organization's secrets key events.
func (f *rotationFixture) actions(t *testing.T, orgID string) []model.Event {
	t.Helper()
	all, err := f.st.Org(orgID).Events(context.Background(), store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var out []model.Event
	for _, e := range all {
		if e.Subject == "secrets key" {
			out = append(out, e)
		}
	}
	return out
}

func (f *rotationFixture) generation(t *testing.T) int {
	t.Helper()
	state, err := f.st.RotationState(context.Background())
	if err != nil {
		t.Fatalf("RotationState: %v", err)
	}
	return state.Generation
}

func TestAdvanceSecretsRotation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("a due rotation writes one schedule event in every organization", func(t *testing.T) {
		f := newRotationFixture(t, 2160*time.Hour, 2161*time.Hour)
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil {
			t.Fatalf("AdvanceSecretsRotation: %v", err)
		}
		if got := f.generation(t); got != 2 {
			t.Fatalf("generation = %d, want 2", got)
		}
		for _, org := range f.orgs {
			events := f.actions(t, org)
			if len(events) != 1 || events[0].Actor != "schedule" ||
				!strings.Contains(events[0].Message, "generation 2") {
				t.Errorf("events of %s = %+v, want one from the schedule naming generation 2", org, events)
			}
		}
		if strings.Contains(f.logs.String(), f.fileB64) {
			t.Error("a log line holds the key file's key")
		}
	})

	t.Run("a key not yet due is left alone", func(t *testing.T) {
		f := newRotationFixture(t, 2160*time.Hour, 24*time.Hour)
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil || f.generation(t) != 1 {
			t.Errorf("a young key rotated: generation %d, %v", f.generation(t), err)
		}
	})

	t.Run("with no schedule nothing starts, a begun rotation is finished and recorded as its starter", func(t *testing.T) {
		f := newRotationFixture(t, 0, 10000*time.Hour)
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil || f.generation(t) != 1 {
			t.Fatalf("an unscheduled hub rotated: generation %d, %v", f.generation(t), err)
		}
		if _, err := f.st.AdvanceRotation(ctx, store.StartedByCLI, nil); err != nil {
			t.Fatalf("the command's rotation: %v", err)
		}
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil {
			t.Fatalf("AdvanceSecretsRotation: %v", err)
		}
		for _, org := range f.orgs {
			if events := f.actions(t, org); len(events) != 1 || events[0].Actor != "cli" {
				t.Errorf("events of %s = %+v, want one from cli", org, events)
			}
		}
	})

	t.Run("a pass that fails logs at error and writes no event", func(t *testing.T) {
		f := newRotationFixture(t, time.Hour, 2*time.Hour)
		conn, err := pgx.Connect(ctx, f.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = '\x00112233'::bytea`); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err == nil {
			t.Fatal("a corrupt row did not fail the pass")
		}
		if !strings.Contains(f.logs.String(), "level=ERROR") {
			t.Errorf("no error was logged:\n%s", f.logs.String())
		}
		for _, org := range f.orgs {
			if events := f.actions(t, org); len(events) != 0 {
				t.Errorf("events of %s = %+v after a failed pass", org, events)
			}
		}
	})

	t.Run("an event that fails once is written at the next tick", func(t *testing.T) {
		f := newRotationFixture(t, time.Hour, 2*time.Hour)
		conn, err := pgx.Connect(ctx, f.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `ALTER TABLE events ADD CONSTRAINT refuse_keys CHECK (subject <> 'secrets key')`); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err == nil {
			t.Fatal("a refused event did not fail the call")
		}
		if _, err := conn.Exec(ctx, `ALTER TABLE events DROP CONSTRAINT refuse_keys`); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil {
			t.Fatalf("the next tick: %v", err)
		}
		for _, org := range f.orgs {
			if events := f.actions(t, org); len(events) != 1 || events[0].Actor != "schedule" {
				t.Errorf("events of %s = %+v, want one from the schedule", org, events)
			}
		}
	})

	t.Run("a hub in direct mode has nothing to do", func(t *testing.T) {
		st := storetest.Open(t)
		svc := New(st, Config{SecretsRotateEvery: time.Hour}, nil)
		if err := svc.AdvanceSecretsRotation(ctx, store.StartedBySchedule); err != nil {
			t.Errorf("AdvanceSecretsRotation = %v", err)
		}
	})
}

// TestSecretsRotationNeverHoldsTheTicker: a pass blocked on a row lock must not hold Run's select.
func TestSecretsRotationNeverHoldsTheTicker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRotationFixture(t, time.Hour, 2*time.Hour)
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users FOR UPDATE`); err != nil {
		t.Fatal(err)
	}

	returned := make(chan struct{})
	go func() {
		f.svc.startSecretsRotation(ctx)
		f.svc.startSecretsRotation(ctx)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("startSecretsRotation held its caller while the pass waited on a row lock")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.svc.secretsRotating:
		f.svc.secretsRotating <- struct{}{}
	case <-time.After(20 * time.Second):
		t.Fatal("the pass never finished")
	}
	if got := f.generation(t); got != 2 {
		t.Errorf("generation = %d, want 2 once the lock was released", got)
	}
}
