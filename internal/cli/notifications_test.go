package cli

import (
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

func TestChannelCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "channel", "add",
		"--name", "ops", "--kind", "webhook", "--config", `{"url":"https://ops.example.com/hook"}`,
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("channel add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "channel ops added to default (id ") {
		t.Errorf("channel add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "channel", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("channel list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "ops") || !strings.Contains(stdout, "webhook") {
		t.Errorf("channel list printed:\n%s", stdout)
	}
	if !strings.Contains(stdout, "ops.example.com") {
		t.Errorf("channel list should show the config a local admin already has direct database access to:\n%s", stdout)
	}

	// An unknown kind is refused by the same validation AddChannel enforces
	// for the API and MCP, so the CLI never stores something notify would
	// later fail to send.
	code, _, stderr = runCLI(t, "channel", "add", "--name", "bad", "--kind", "carrier-pigeon", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("channel add with an unknown kind: exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "unknown channel kind") {
		t.Errorf("stderr: %s", stderr)
	}

	id := idOf(t, stdout, "ops")
	code, stdout, stderr = runCLI(t, "channel", "remove", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("channel remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed channel "+id {
		t.Errorf("channel remove printed %q", got)
	}

	code, stdout, _ = runCLI(t, "channel", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "ops") {
		t.Errorf("channel list still shows the removed channel:\n%s", stdout)
	}
}

func TestRouteCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	_, stdout, stderr := runCLI(t, "channel", "add",
		"--name", "ops", "--kind", "webhook", "--config", `{"url":"https://ops.example.com/hook"}`,
		"--database-url", dsn)
	if !strings.HasPrefix(stdout, "channel ops added") {
		t.Fatalf("channel add: stdout %q, stderr %s", stdout, stderr)
	}

	code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "route", "add",
		"--channel", "ops", "--host", "web-1", "--kind", "unit_failed", "--min-severity", "warning",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("route add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "route ") || !strings.Contains(stdout, "channel ops") {
		t.Errorf("route add printed:\n%s", stdout)
	}

	// --min-severity is required and validated the same way AddRoute
	// validates it in the store, so a typo is caught before a row is
	// written rather than surfacing later as a silent non-match.
	code, _, stderr = runCLI(t, "route", "add", "--channel", "ops", "--min-severity", "urgent", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("route add with a bad min-severity: exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "--min-severity must be") {
		t.Errorf("stderr: %s", stderr)
	}

	code, stdout, stderr = runCLI(t, "route", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("route list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "ops") || !strings.Contains(stdout, "unit_failed") || !strings.Contains(stdout, "web-1") {
		t.Errorf("route list should resolve the channel and host to their names:\n%s", stdout)
	}
	if !strings.Contains(stdout, "warning") {
		t.Errorf("route list printed:\n%s", stdout)
	}

	id := idOf(t, stdout, "ops")
	code, stdout, stderr = runCLI(t, "route", "remove", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("route remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed route "+id {
		t.Errorf("route remove printed %q", got)
	}

	code, stdout, _ = runCLI(t, "route", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "unit_failed") {
		t.Errorf("route list still shows the removed route:\n%s", stdout)
	}

	// The channel itself survives its route's removal.
	code, stdout, _ = runCLI(t, "channel", "list", "--database-url", dsn)
	if code != exitOK || !strings.Contains(stdout, "ops") {
		t.Errorf("channel list should still show ops after its route was removed:\n%s", stdout)
	}
}
