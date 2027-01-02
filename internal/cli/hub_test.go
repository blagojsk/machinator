package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// TestFailedStartupDoesNotRecordHostedMode is the guard for recording
// hub_settings.hosted only once startup has actually succeeded: a startup
// that fails before its listener is up must leave the row exactly as it was,
// so a failed self-hosted attempt against a database a hosted hub is already
// using can never flip it to false and let a management command bypass that
// hub's host limit.
func TestFailedStartupDoesNotRecordHostedMode(t *testing.T) {
	dsn := storetest.DSN(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0", "--hosted")

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if hosted, err := st.HubHosted(context.Background()); err != nil || !hosted {
		t.Fatalf("HubHosted = %v, %v; want true once the hosted hub has started", hosted, err)
	}

	// A second, self-hosted startup on the address the first hub is already
	// bound to fails at net.Listen -- before, with the mode written up
	// front, this would have recorded false over a database a hosted hub is
	// still using.
	code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", addr)
	if code == exitOK {
		t.Fatalf("a second hub bound to %s did not fail to start; stderr:\n%s", addr, stderr)
	}

	if hosted, err := st.HubHosted(context.Background()); err != nil || !hosted {
		t.Errorf("HubHosted = %v, %v; want it still true after a startup that failed before listening",
			hosted, err)
	}

	cancel()
	waitExit(t, done)
}

// TestHubSMTPURL covers the --smtp-url flag as the operator meets it: its help names invitation email and what
// its absence costs, and a URL the mailer cannot use stops the hub before it serves anything.
func TestHubSMTPURL(t *testing.T) {
	t.Setenv("MACHINATOR_SMTP_URL", "")
	t.Setenv("MACHINATOR_DATABASE_URL", "")

	t.Run("help names invitation email", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "hub", "--help")
		if code != exitOK {
			t.Fatalf("exit %d, want %d", code, exitOK)
		}
		for _, want := range []string{"invitation email", "an invitation is created but not sent"} {
			if out := stdout + stderr; !strings.Contains(out, want) {
				t.Errorf("hub --help does not contain %q:\n%s", want, out)
			}
		}
	})

	t.Run("a bad url refuses to start with the message alert.New gives", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
		dsn := storetest.DSN(t)
		code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
			"--smtp-url", "https://mail.example.com:587?from=a@example.com")
		if code != exitError {
			t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
		}
		want := "alert: MACHINATOR_SMTP_URL scheme must be smtp or smtps"
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q does not contain %q", stderr, want)
		}
	})

	t.Run("a good url starts", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, _ := startHub(t, ctx, "hub", "--database-url", storetest.DSN(t), "--listen", "127.0.0.1:0",
			"--smtp-url", "smtp://mail.example.com:587?from=a@example.com")
		cancel()
		waitExit(t, done)
	})
}

// TestHubRefusesWithoutSecretsKeyForEverySealedKind is the door check of useDirectKey for each organization column of
// the rotation inventory: a hub that holds only that kind of what an earlier release sealed, and has no key, refuses
// and names it. Second factors are checkTwoFactorKey's, which has its own test.
func TestHubRefusesWithoutSecretsKeyForEverySealedKind(t *testing.T) {
	sealed := []struct {
		table, kind, column string
		nullable            bool
		rows                int
	}{
		{"variables", "variables", "value_ciphertext", false, 7},
		{"cloud_credentials", "cloud credentials", "token_ciphertext", false, 1},
		{"git_sources", "git sources", "config_ciphertext", false, 2},
		{"registries", "registries", "secret_ciphertext", false, 1},
		{"tunnel_credentials", "tunnel credentials", "config_ciphertext", false, 2},
		{"databases", "managed databases", "credentials_ciphertext", false, 2},
		{"storage_targets", "storage targets", "secret_ciphertext", false, 1},
		{"engine_targets", "engine target URLs", "url_ciphertext", false, 2},
		{"applications", "deploy hook secrets", "hook_secret", true, 1},
	}
	// onlyKind leaves the sealed rows of one table, or of none, and takes no row along that points at a removed one.
	onlyKind := func(t *testing.T, table string) *store.Store {
		t.Helper()
		ctx := context.Background()
		dsn := earlierDSN(t)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		statements := []string{`SET session_replication_role = replica`}
		for _, other := range sealed {
			switch {
			case other.table == table:
			case other.nullable:
				statements = append(statements, "UPDATE "+other.table+" SET "+other.column+" = NULL")
			default:
				statements = append(statements, "DELETE FROM "+other.table)
			}
		}
		for _, statement := range statements {
			if _, err := conn.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		st, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	for _, tt := range sealed {
		t.Run(tt.kind, func(t *testing.T) {
			err := useDirectKey(context.Background(), onlyKind(t, tt.table), "")
			want := fmt.Sprintf("MACHINATOR_SECRETS_KEY (or MACHINATOR_SECRETS_KEY_FILE) is required: "+
				"the database holds %d %s", tt.rows, tt.kind)
			if err == nil || err.Error() != want {
				t.Errorf("useDirectKey = %v, want %q", err, want)
			}
		})
	}
	t.Run("nothing sealed", func(t *testing.T) {
		if err := useDirectKey(context.Background(), onlyKind(t, ""), ""); err != nil {
			t.Errorf("a hub holding nothing sealed refused: %v", err)
		}
	})
}
