package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

// hubMigrateLockTimeout is how long a migration may wait for a table: the hub that still runs waits behind it.
const hubMigrateLockTimeout = 10 * time.Second

// runHubMigrate is `machinator hub migrate`: the migrations this binary carries, applied before it replaces the one
// that runs. Only the wait for a table is limited: a migration may be long, and stopping one half way only undoes it.
func runHubMigrate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "hub migrate", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "hub migrate takes flags only")
	}
	if *dsn == "" {
		return usagef(fs.Usage, "--database-url is required (or MACHINATOR_DATABASE_URL)")
	}
	applied := 0
	err = store.Migrate(ctx, *dsn, store.MigrateOptions{
		Applied: func(name string) {
			applied++
			fmt.Fprintln(e.stdout, "applied", name)
		},
		LockTimeout:       hubMigrateLockTimeout,
		AllowInsecureRole: envOr("MACHINATOR_HUB_ALLOW_BYPASSRLS", "") == "1",
	})
	if errors.Is(err, store.ErrInsecureRole) {
		return fmt.Errorf("hub migrate: use the hub's own role: %w (set MACHINATOR_HUB_ALLOW_BYPASSRLS=1 for development)",
			err)
	}
	if err != nil {
		return fmt.Errorf("hub migrate: %w", err)
	}
	if applied == 0 {
		fmt.Fprintln(e.stdout, "no migration to apply")
	}
	return nil
}
