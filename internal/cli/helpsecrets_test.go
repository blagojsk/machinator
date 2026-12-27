package cli

import (
	"io/fs"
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
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && d.Name() != ".." {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		source.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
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

	// hubCommands hands its name on to newFlagSet. Its own call and the two definitions are the only places without a
	// literal name; one more would be a helper whose commands this test does not see.
	var commands []string
	sites, unnamed := 0, 0
	// A name completed by a variable: where the source gives that variable its values. A family missing here fails
	// below, since "tag " alone is no command.
	families := map[string]*regexp.Regexp{
		"tag ":     regexp.MustCompile(`runTagWrite\(ctx, e, args, "([^"]+)"\)`),
		"runbook ": regexp.MustCompile(`verb, past :?= "([^"]+)"`),
	}
	calls := regexp.MustCompile(`\b(?:newFlagSet|hubCommands)\([^,)]+,\s*("?)([^",]+)`)
	for _, m := range calls.FindAllStringSubmatch(source.String(), -1) {
		if m[1] == "" {
			unnamed++
			continue
		}
		sites++
		if verbs, ok := families[m[2]]; ok {
			found := verbs.FindAllStringSubmatch(source.String(), -1)
			if len(found) < 2 {
				t.Errorf("%d commands found that start with %q, want at least 2", len(found), m[2])
			}
			for _, verb := range found {
				commands = append(commands, m[2]+verb[1])
			}
			continue
		}
		commands = append(commands, m[2])
	}
	if unnamed != 3 {
		t.Errorf("%d places build a command's flags without naming the command, want 3", unnamed)
	}
	everyCall := regexp.MustCompile(`\b(?:newFlagSet|hubCommands)\(`).FindAllString(source.String(), -1)
	if len(everyCall) != sites+unnamed {
		t.Errorf("%d places build a command's flags, and the test read %d", len(everyCall), sites+unnamed)
	}
	for _, name := range commands {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append(strings.Fields(name), "-h")...)
			if code != exitOK || !strings.Contains(stderr, "Usage: machinator "+name) {
				t.Errorf("exit %d and not the command's own help: %s", code, stderr)
			}
			if strings.Contains(stdout+stderr, marker) {
				t.Errorf("help shows a value from the environment:\n%s", stdout+stderr)
			}
		})
	}

	// The same text follows a mistake in how a command was typed.
	if _, _, stderr := runCLI(t, "host", "list", "--no-such-flag"); strings.Contains(stderr, marker) {
		t.Errorf("a wrong flag shows a value from the environment:\n%s", stderr)
	}
}

func TestHelpStillShowsBuiltInDefaults(t *testing.T) {
	for _, entry := range os.Environ() {
		if key, value, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "MACHINATOR_") {
			t.Setenv(key, value) // puts it back afterwards
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, _, stderr := runCLI(t, "hub", "-h")
	for _, want := range []string{`(default "127.0.0.1:8080")`, "(default 336h0m0s)"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("hub -h does not say %s", want)
		}
	}
}
