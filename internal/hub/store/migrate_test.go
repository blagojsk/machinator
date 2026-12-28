package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

// holdOpen runs statement on a connection of its own and keeps the transaction open until the returned function ends
// it.
func holdOpen(t *testing.T, dsn, statement string, args ...any) func() {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(ctx, statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return func() { _ = conn.Close(ctx) }
}

func TestMigrateGivesUpOnALockedTable(t *testing.T) {
	const next = "037_cloud_server_placement.sql"
	ctx := context.Background()
	dsn := storetest.DSN(t)
	older, err := store.OpenThrough(ctx, dsn, "036_more_databases.sql")
	if err != nil {
		t.Fatalf("OpenThrough: %v", err)
	}
	if err := older.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	var applied []string
	opts := store.MigrateOptions{
		Applied:           func(name string) { applied = append(applied, name) },
		LockTimeout:       100 * time.Millisecond,
		AllowInsecureRole: true,
	}

	release := holdOpen(t, dsn, `LOCK TABLE cloud_servers IN ACCESS SHARE MODE`)
	defer release()
	limited, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = store.Migrate(limited, dsn, opts)
	if err == nil || !strings.Contains(err.Error(), next) || !strings.Contains(err.Error(), "lock timeout") {
		t.Fatalf("Migrate = %v, want %s to fail on the lock timeout", err, next)
	}
	if len(applied) != 0 {
		t.Errorf("applied %v, want none", applied)
	}

	release()
	if err := store.Migrate(ctx, dsn, opts); err != nil {
		t.Fatalf("Migrate once the table is free: %v", err)
	}
	if len(applied) == 0 || applied[0] != next {
		t.Errorf("applied %v, want it to go on from %s", applied, next)
	}
}

func TestMigrateWaitsForAnotherRun(t *testing.T) {
	dsn := storetest.DSN(t)
	release := holdOpen(t, dsn, `SELECT pg_advisory_lock($1)`, store.MigrationLock)
	defer release()
	done := make(chan error, 1)
	go func() {
		done <- store.Migrate(context.Background(), dsn,
			store.MigrateOptions{LockTimeout: 50 * time.Millisecond, AllowInsecureRole: true})
	}()
	select {
	case err := <-done:
		t.Fatalf("Migrate = %v while another run held the lock, want it to wait", err)
	case <-time.After(500 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("Migrate after the other run: %v", err)
	}
}
