package cli

import (
	"context"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// hubFlags is every flag of the hub command with the variables its help names. A unit or an environment file written
// for an earlier release may set any of them, so none is ever dropped.
var hubFlags = map[string]string{
	"agentaos-key":            "MACHINATOR_HUB_AGENTAOS_KEY",
	"agentaos-url":            "MACHINATOR_HUB_AGENTAOS_URL",
	"agentaos-webhook-secret": "MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET",
	"api-allow":               "MACHINATOR_HUB_API_ALLOW",
	"app-labels":              "MACHINATOR_HUB_APP_LABELS",
	"app-units":               "MACHINATOR_HUB_APP_UNITS",
	"cert-warn":               "MACHINATOR_HUB_CERT_WARN",
	"dashboard-allow":         "MACHINATOR_HUB_DASHBOARD_ALLOW",
	"database-url":            "MACHINATOR_DATABASE_URL",
	"disk-threshold":          "MACHINATOR_HUB_DISK_THRESHOLD",
	"github-token":            "MACHINATOR_GITHUB_TOKEN",
	"hosted":                  "MACHINATOR_HUB_HOSTED",
	"installer-url":           "MACHINATOR_HUB_INSTALLER_URL",
	"listen":                  "MACHINATOR_HUB_LISTEN",
	"log-level":               "MACHINATOR_LOG_LEVEL",
	"offline-after":           "MACHINATOR_HUB_OFFLINE_AFTER",
	"oidc-client-id":          "MACHINATOR_HUB_OIDC_CLIENT_ID",
	"oidc-client-secret-file": "MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE MACHINATOR_HUB_OIDC_CLIENT_SECRET",
	"oidc-issuer":             "MACHINATOR_HUB_OIDC_ISSUER",
	"oidc-subjects":           "MACHINATOR_HUB_OIDC_SUBJECTS",
	"payments-provider":       "MACHINATOR_HUB_PAYMENTS_PROVIDER",
	"public-url":              "MACHINATOR_HUB_PUBLIC_URL",
	"reboot-max":              "MACHINATOR_HUB_REBOOT_MAX",
	"releases-repo":           "MACHINATOR_RELEASES_REPO",
	"require-two-factor":      "MACHINATOR_HUB_REQUIRE_TWO_FACTOR",
	"restart-quiet":           "MACHINATOR_HUB_RESTART_QUIET",
	"retention":               "MACHINATOR_HUB_RETENTION",
	"retention-1h":            "MACHINATOR_HUB_RETENTION_1H",
	"retention-5m":            "MACHINATOR_HUB_RETENTION_5M",
	"secrets-key":             "MACHINATOR_SECRETS_KEY",
	"secrets-key-file":        "MACHINATOR_SECRETS_KEY_FILE",
	"secrets-key-next-file":   "MACHINATOR_SECRETS_KEY_NEXT_FILE",
	"secrets-rotate-every":    "MACHINATOR_HUB_SECRETS_ROTATE_EVERY",
	"security-updates-max":    "MACHINATOR_HUB_SECURITY_UPDATES_MAX",
	"smtp-url":                "MACHINATOR_SMTP_URL",
	"ssh-interval":            "MACHINATOR_HUB_SSH_INTERVAL",
	"stream-max":              "MACHINATOR_HUB_STREAM_MAX",
	"trusted-proxies":         "MACHINATOR_HUB_TRUSTED_PROXIES",
	"webhook":                 "MACHINATOR_HUB_WEBHOOK",
}

// hubVariablesWithoutFlag are the variables the hub reads that have no flag.
var hubVariablesWithoutFlag = []string{"MACHINATOR_HUB_ALLOW_BYPASSRLS"}

func TestEveryFlagAndVariableOfTheHubStays(t *testing.T) {
	_, _, help := runCLI(t, "hub", "-h")
	flagLine := regexp.MustCompile(`^  -([a-z0-9-]+)`)
	variable := regexp.MustCompile(`MACHINATOR_[A-Z0-9_]+`)
	got := map[string]string{}
	var name string
	for _, line := range strings.Split(help, "\n") {
		if m := flagLine.FindStringSubmatch(line); m != nil {
			name = m[1]
			got[name] = ""
		} else if name != "" {
			got[name] = strings.TrimSpace(got[name] + " " + strings.Join(variable.FindAllString(line, -1), " "))
		}
	}
	if !maps.Equal(got, hubFlags) {
		for _, name := range slices.Sorted(maps.Keys(got)) {
			if got[name] != hubFlags[name] {
				t.Errorf("--%s names %q, want %q", name, got[name], hubFlags[name])
			}
		}
		for name := range hubFlags {
			if _, ok := got[name]; !ok {
				t.Errorf("--%s is gone", name)
			}
		}
	}

	// A help text can name a variable nothing reads, so each has to be read as well.
	var source strings.Builder
	for _, file := range []string{"hub.go", "secretskey.go", "singlesignon.go"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(b)
	}
	var read []string
	for _, m := range regexp.MustCompile(`"(MACHINATOR_[A-Z0-9_]+)"`).FindAllStringSubmatch(source.String(), -1) {
		read = append(read, m[1])
	}
	want := slices.Clone(hubVariablesWithoutFlag)
	for _, names := range hubFlags {
		want = append(want, strings.Fields(names)...)
	}
	slices.Sort(read)
	slices.Sort(want)
	if read = slices.Compact(read); !slices.Equal(read, want) {
		t.Errorf("the hub reads %v, want %v", read, want)
	}
}

// TestHubNamesWhatItIgnores starts a hub with each setting that only a removed feature read, values an earlier release
// could not have used included.
func TestHubNamesWhatItIgnores(t *testing.T) {
	ignored := []struct{ flag, variable string }{
		{"installer-url", "MACHINATOR_HUB_INSTALLER_URL"},
	}
	dsn := storetest.DSN(t)
	for _, setting := range ignored {
		line := "hub: --" + setting.flag + " (" + setting.variable + ") is ignored: the hub only monitors"
		tests := []struct {
			name string
			flag []string
			env  string
			want int
		}{
			{name: "not set"},
			{name: "the variable set to nothing", env: ""},
			{name: "the flag", flag: []string{"--" + setting.flag, "https://example.com/install.sh"}, want: 1},
			{name: "the variable", env: "https://example.com/install.sh", want: 1},
			{name: "a value that is none", env: "::no url\x01", want: 1},
			{name: "both", flag: []string{"--" + setting.flag + "=%%"}, env: "x", want: 1},
		}
		for _, tt := range tests {
			t.Run(setting.flag+"/"+tt.name, func(t *testing.T) {
				if tt.env != "" || tt.name == "the variable set to nothing" {
					t.Setenv(setting.variable, tt.env)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				args := append([]string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, tt.flag...)
				_, done, stderr := startHub(t, ctx, args...)
				cancel()
				waitExit(t, done)
				if got := strings.Count(stderr.String(), line); got != tt.want {
					t.Errorf("%q logged %d times, want %d:\n%s", line, got, tt.want, stderr.String())
				}
			})
		}
	}
}
