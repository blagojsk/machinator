package cloud_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
)

const installer = "https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh"

// entry is the one write_files entry CloudInit writes, read back by hand: go.mod holds no YAML parser.
type entry struct {
	path, owner, permissions, content string
	runcmd                            []string
}

func parse(t *testing.T, config string) entry {
	t.Helper()
	var e entry
	section := ""
	for _, line := range strings.Split(config, "\n") {
		switch {
		case line == "write_files:" || line == "runcmd:":
			section = strings.TrimSuffix(line, ":")
		case section == "write_files" && strings.HasPrefix(line, "  - path: "):
			e.path = strings.TrimPrefix(line, "  - path: ")
		case section == "write_files" && strings.HasPrefix(line, "    owner: "):
			e.owner = strings.TrimPrefix(line, "    owner: ")
		case section == "write_files" && strings.HasPrefix(line, "    permissions: "):
			e.permissions = strings.Trim(strings.TrimPrefix(line, "    permissions: "), "'")
		case section == "write_files" && strings.HasPrefix(line, "    content: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "    content: ")), &e.content); err != nil {
				t.Fatalf("content is not a double-quoted scalar: %v: %q", err, line)
			}
		case section == "runcmd" && strings.HasPrefix(line, "    "):
			e.runcmd = append(e.runcmd, strings.TrimPrefix(line, "    "))
		}
	}
	return e
}

func TestCloudInit(t *testing.T) {
	t.Parallel()

	const hostToken = "sentinel-host-token-1"
	const githubToken = "sentinel-github-token-2"
	tests := []struct {
		name        string
		installer   string
		githubToken string
		hostToken   string
		wantContent string
		wantRuncmd  []string
	}{
		{
			name: "no github token", installer: installer, hostToken: hostToken,
			wantContent: "MACHINATOR_AGENT_TOKEN=" + hostToken + "\n",
			wantRuncmd: []string{
				`curl -fsSL '` + installer + `' -o "$f" && sh "$f" agent --hub 'https://hub.example.com' ` +
					`--env-file /run/machinator/install.env`,
			},
		},
		{
			name: "with a github token for a private repository", installer: installer, hostToken: hostToken,
			githubToken: githubToken,
			wantContent: "MACHINATOR_AGENT_TOKEN=" + hostToken + "\nMACHINATOR_GITHUB_TOKEN=" + githubToken + "\n",
		},
		{
			name: "an installer url carrying a single quote is escaped", installer: "https://hub.example.com/it's.sh",
			hostToken: hostToken, wantContent: "MACHINATOR_AGENT_TOKEN=" + hostToken + "\n",
			wantRuncmd: []string{`curl -fsSL 'https://hub.example.com/it'\''s.sh' -o "$f"`},
		},
		{
			name: "a token with a line break cannot start another line of the config", installer: installer,
			hostToken: "abc\nruncmd:", wantContent: "MACHINATOR_AGENT_TOKEN=abc\nruncmd:\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := cloud.CloudInit(tc.installer, "https://hub.example.com", tc.hostToken, tc.githubToken)
			if !strings.HasPrefix(got, "#cloud-config\n") {
				t.Errorf("does not start with #cloud-config: %q", got)
			}
			e := parse(t, got)
			if e.path != cloud.InstallEnvFile || e.owner != "root:root" || e.permissions != "0600" {
				t.Errorf("entry = %q %q %q, want %s root:root 0600", e.path, e.owner, e.permissions, cloud.InstallEnvFile)
			}
			if e.content != tc.wantContent {
				t.Errorf("content = %q, want %q", e.content, tc.wantContent)
			}
			if strings.Count(got, "write_files:") != 1 || strings.Count(got, "\nruncmd:\n") != 1 {
				t.Errorf("config has the wrong top-level keys: %q", got)
			}
			joined := strings.Join(e.runcmd, "\n")
			for _, secret := range []string{tc.hostToken, tc.githubToken} {
				if secret != "" && strings.Contains(joined, secret) {
					t.Errorf("runcmd holds a token: %q", joined)
				}
			}
			for _, want := range tc.wantRuncmd {
				if !strings.Contains(joined, want) {
					t.Errorf("runcmd = %q, want it to contain %q", joined, want)
				}
			}
			for _, want := range []string{`rm -f "$f" /run/machinator/install.env`, `exit "$rc"`} {
				if !strings.Contains(joined, want) {
					t.Errorf("runcmd = %q, want it to remove the files: missing %q", joined, want)
				}
			}
		})
	}
}
