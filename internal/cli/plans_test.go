package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// The hosted mode's management commands, driven through Run the way every
// other command in this package is. The switch reaches them two ways: the
// environment variable a deployment sets, and the mode the running hub
// recorded in the database -- the second is what makes a command typed
// without the variable refuse where the hub would.

func TestPlanCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	t.Run("list shows what the migration seeded", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "plan", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("plan list: exit %d, stderr: %s", code, stderr)
		}
		for _, want := range []string{"free", "starter", "fleet", "9.00 EUR", "29.00 EUR", "PLACEHOLDER"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("plan list does not show %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("set changes only the flags it was given", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "plan", "set", "starter",
			"--provider-ref", "pl_live_1", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("plan set: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "pl_live_1") {
			t.Errorf("plan set printed:\n%s", stdout)
		}
		// The price and the host limit it did not mention are still the ones
		// the migration seeded.
		if !strings.Contains(stdout, "9.00 EUR") || !strings.Contains(stdout, "10 hosts") {
			t.Errorf("plan set reset a flag it was not given:\n%s", stdout)
		}
	})

	t.Run("set creates a plan that does not exist", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "plan", "set", "enterprise", "--name", "Enterprise",
			"--host-limit", "0", "--price", "9900", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("plan set: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "unlimited hosts") || !strings.Contains(stdout, "99.00 EUR") {
			t.Errorf("plan set printed:\n%s", stdout)
		}
	})

	t.Run("a bad plan id is a usage error", func(t *testing.T) {
		if code, _, _ := runCLI(t, "plan", "set", "--database-url", dsn); code != exitUsage {
			t.Errorf("plan set with no id: exit %d, want %d", code, exitUsage)
		}
	})
}

func TestOrgPlanAndEnable(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}

	t.Run("org plan moves the organization", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "org", "plan", "acme", "fleet", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("org plan: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "acme is now on plan fleet") {
			t.Errorf("org plan printed:\n%s", stdout)
		}
		// It changes what an organization may do, so it leaves an action
		// event naming who did it.
		_, events, stderr := runCLI(t, "events", "export", "--org", "acme", "--format", "csv",
			"--database-url", dsn)
		if !strings.Contains(events, "action") || !strings.Contains(events, "plan set to fleet") {
			t.Errorf("events export has no action event:\n%s\n%s", events, stderr)
		}
	})

	t.Run("a plan that does not exist is refused", func(t *testing.T) {
		code, _, stderr := runCLI(t, "org", "plan", "acme", "gold", "--database-url", dsn)
		if code != exitError {
			t.Fatalf("org plan: exit %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, `no plan "gold"`) {
			t.Errorf("org plan printed: %s", stderr)
		}
	})

	t.Run("org enable clears a lapsed disabling", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "org", "enable", "acme", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("org enable: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "acme is enabled") {
			t.Errorf("org enable printed:\n%s", stdout)
		}
	})

	t.Run("an organization that does not exist is refused", func(t *testing.T) {
		if code, _, _ := runCLI(t, "org", "enable", "nobody", "--database-url", dsn); code != exitError {
			t.Errorf("org enable: exit %d, want %d", code, exitError)
		}
	})
}

func TestHostAddRefusesPastThePlanLimit(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}

	t.Run("self-hosted adds a third host", func(t *testing.T) {
		for _, name := range []string{"web-1", "web-2", "web-3"} {
			if code, _, stderr := runCLI(t, "host", "add", name, "--org", "acme",
				"--database-url", dsn); code != exitOK {
				t.Fatalf("host add %s: exit %d, stderr: %s", name, code, stderr)
			}
		}
	})

	t.Run("hosted refuses one", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_HOSTED", "1")
		if code, _, stderr := runCLI(t, "org", "add", "beta", "--database-url", dsn); code != exitOK {
			t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
		}
		for _, name := range []string{"db-1", "db-2"} {
			if code, _, stderr := runCLI(t, "host", "add", name, "--org", "beta",
				"--database-url", dsn); code != exitOK {
				t.Fatalf("host add %s: exit %d, stderr: %s", name, code, stderr)
			}
		}
		code, _, stderr := runCLI(t, "host", "add", "db-3", "--org", "beta", "--database-url", dsn)
		if code != exitError {
			t.Fatalf("host add db-3: exit %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "plan limit reached: free allows 2 hosts") {
			t.Errorf("host add db-3 printed: %s", stderr)
		}

		// The plan is what the limit is, so moving the organization onto one
		// with room lets the same host in.
		if code, _, stderr := runCLI(t, "org", "plan", "beta", "fleet", "--database-url", dsn); code != exitOK {
			t.Fatalf("org plan: exit %d, stderr: %s", code, stderr)
		}
		if code, _, stderr := runCLI(t, "host", "add", "db-3", "--org", "beta",
			"--database-url", dsn); code != exitOK {
			t.Fatalf("host add db-3 after the upgrade: exit %d, stderr: %s", code, stderr)
		}
	})

	t.Run("an SSH host counts against the same limit", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_HOSTED", "1")
		if code, _, stderr := runCLI(t, "org", "add", "gamma", "--database-url", dsn); code != exitOK {
			t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
		}
		keyPath := filepath.Join(t.TempDir(), "id_ed25519")
		if err := os.WriteFile(keyPath, []byte("test key material"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if code, _, stderr := runCLI(t, "host", "add", "web-1", "--org", "gamma", "--database-url", dsn); code != exitOK {
			t.Fatalf("host add web-1: exit %d, stderr: %s", code, stderr)
		}
		if code, _, stderr := runCLI(t, "host", "add", "gw-1", "--org", "gamma", "--ssh", "deploy@10.0.0.5",
			"--key", keyPath, "--database-url", dsn); code != exitOK {
			t.Fatalf("host add gw-1: exit %d, stderr: %s", code, stderr)
		}
		code, _, stderr := runCLI(t, "host", "add", "gw-2", "--org", "gamma", "--ssh", "deploy@10.0.0.6",
			"--key", keyPath, "--database-url", dsn)
		if code != exitError {
			t.Fatalf("host add gw-2: exit %d, want %d", code, exitError)
		}
		if !strings.Contains(stderr, "plan limit reached: free allows 2 hosts") {
			t.Errorf("host add gw-2 printed: %s", stderr)
		}
	})
}

// TestHostAddFollowsTheHubItWasStartedBeside is the seam a management command
// falls through without the recorded mode: the operator's shell has no
// MACHINATOR_HUB_HOSTED in it, the hub does, and `host add` would otherwise
// hand out a third host on a plan that allows two.
func TestHostAddFollowsTheHubItWasStartedBeside(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0", "--hosted")

	// Deliberately not set: the point is a command that knows nothing about
	// the mode except what the hub wrote down.
	t.Setenv("MACHINATOR_HUB_HOSTED", "")
	for _, name := range []string{"web-1", "web-2"} {
		if code, _, stderr := runCLI(t, "host", "add", name, "--org", "acme",
			"--database-url", dsn); code != exitOK {
			t.Fatalf("host add %s: exit %d, stderr: %s", name, code, stderr)
		}
	}
	code, _, stderr := runCLI(t, "host", "add", "web-3", "--org", "acme", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("host add web-3: exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "plan limit reached: free allows 2 hosts") {
		t.Errorf("host add web-3 printed: %s", stderr)
	}
	cancel()
	waitExit(t, done)

	// A hub started without the mode writes that down too, and the limit goes
	// away with it -- a deployment that turns the paid product off does not
	// leave a refusal behind.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	_, done, _ = startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
	if code, _, stderr := runCLI(t, "host", "add", "web-3", "--org", "acme",
		"--database-url", dsn); code != exitOK {
		t.Fatalf("host add web-3 on a self-hosted hub: exit %d, stderr: %s", code, stderr)
	}
	cancel()
	waitExit(t, done)
}
