package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// notText are the variables a command reads as a number, a duration or a switch before it looks at its flags, so the
// marker would stop it before the help. None of them can hold a secret.
var notText = map[string]bool{
	"MACHINATOR_AGENT_DOCKER_READ_ONLY":   true,
	"MACHINATOR_AGENT_INTERVAL":           true,
	"MACHINATOR_AGENT_MONITOR_ONLY":       true,
	"MACHINATOR_HUB_CERT_WARN":            true,
	"MACHINATOR_HUB_DISK_THRESHOLD":       true,
	"MACHINATOR_HUB_OFFLINE_AFTER":        true,
	"MACHINATOR_HUB_REBOOT_MAX":           true,
	"MACHINATOR_HUB_REQUIRE_TWO_FACTOR":   true,
	"MACHINATOR_HUB_RESTART_QUIET":        true,
	"MACHINATOR_HUB_RETENTION":            true,
	"MACHINATOR_HUB_RETENTION_1H":         true,
	"MACHINATOR_HUB_RETENTION_5M":         true,
	"MACHINATOR_HUB_SECRETS_ROTATE_EVERY": true,
	"MACHINATOR_HUB_SECURITY_UPDATES_MAX": true,
	"MACHINATOR_HUB_SSH_INTERVAL":         true,
	"MACHINATOR_HUB_STREAM_MAX":           true,
}

// TestHelpShowsNoValueFromTheEnvironment finds the commands and the variables in the source, so that a new command or
// a new secret is covered the day it is written.
func TestHelpShowsNoValueFromTheEnvironment(t *testing.T) {
	const marker = "s3cret-from-the-environment"
	var source strings.Builder
	for _, pattern := range []string{"*.go", "../hubbackup/*.go"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			source.Write(b)
		}
	}

	for _, m := range regexp.MustCompile(`"(MACHINATOR_[A-Z0-9_]+)"`).FindAllStringSubmatch(source.String(), -1) {
		if !notText[m[1]] {
			t.Setenv(m[1], marker)
		}
	}
	for _, key := range []string{"MACHINATOR_DATABASE_URL", "MACHINATOR_API_TOKEN", "MACHINATOR_SMTP_URL"} {
		if os.Getenv(key) != marker {
			t.Errorf("%s was not found in the source", key)
		}
	}

	commands := regexp.MustCompile(`newFlagSet\([^,]+, "([^"]+)"`).FindAllStringSubmatch(source.String(), -1)
	commands = append(commands, []string{"", "hub backup"}, []string{"", "hub restore"}, []string{"", "hub restore-drill"})
	shown := 0
	for _, m := range commands {
		code, stdout, stderr := runCLI(t, append(strings.Fields(m[1]), "-h")...)
		if code != exitOK {
			t.Errorf("%s -h: exit %d: %s", m[1], code, stderr)
		}
		if strings.Contains(stdout+stderr, marker) {
			t.Errorf("%s -h shows a value from the environment:\n%s", m[1], stdout+stderr)
		}
		shown += strings.Count(stderr, "MACHINATOR_DATABASE_URL")
	}
	if shown < 20 {
		t.Errorf("only %d help texts named MACHINATOR_DATABASE_URL, so the commands were not reached", shown)
	}

	// The same text follows a mistake in how a command was typed.
	if _, _, stderr := runCLI(t, "host", "list", "--no-such-flag"); strings.Contains(stderr, marker) {
		t.Errorf("a wrong flag shows a value from the environment:\n%s", stderr)
	}
}

func TestHelpStillShowsBuiltInDefaults(t *testing.T) {
	_, _, stderr := runCLI(t, "hub", "-h")
	for _, want := range []string{`(default "127.0.0.1:8080")`, "(default 336h0m0s)"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("hub -h does not say %s", want)
		}
	}
}
