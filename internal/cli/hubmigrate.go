package cli

import (
	"context"
	"fmt"

	"github.com/blagojsk/machinator/internal/hub/store"
)

// runHubMigrate is `machinator hub migrate`: the migrations this binary carries, applied before it replaces the one
// that runs. It has no time limit, because a migration may be long and stopping one half way only undoes it.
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
	st, err := store.Open(ctx, *dsn)
	if err != nil {
		return fmt.Errorf("hub migrate: %w", err)
	}
	defer st.Close()
	if len(st.Migrated) == 0 {
		fmt.Fprintln(e.stdout, "no migration to apply")
	}
	for _, name := range st.Migrated {
		fmt.Fprintln(e.stdout, "applied", name)
	}
	return nil
}
