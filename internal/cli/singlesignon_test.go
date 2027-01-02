package cli

import (
	"context"
	"encoding/base64"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

const testOIDCSecret = "cli-client-secret-7d41"

// ssoEnv sets every variable single sign-on reads, those in env to its values and the rest to empty.
func ssoEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range []string{oidcIssuerEnv, oidcClientIDEnv, oidcSecretEnv, oidcSecretFileEnv, oidcSubjectsEnv,
		"MACHINATOR_HUB_PUBLIC_URL", "MACHINATOR_HUB_REQUIRE_TWO_FACTOR", "MACHINATOR_SECRETS_KEY", hostedEnv} {
		t.Setenv(name, env[name])
	}
}

func completeSSOEnv() map[string]string {
	return map[string]string{
		oidcIssuerEnv: "https://127.0.0.1:1/hub", oidcClientIDEnv: "hub", oidcSecretEnv: testOIDCSecret,
		oidcSubjectsEnv: "ada@example.com=3f2a", "MACHINATOR_HUB_PUBLIC_URL": "https://hub.example.com",
	}
}

func TestHubRefusesBadSingleSignOnSettings(t *testing.T) {
	dir := t.TempDir()
	empty, full := filepath.Join(dir, "empty"), filepath.Join(dir, "secret")
	for path, content := range map[string]string{empty: " \n", full: testOIDCSecret + "\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name  string
		set   map[string]string // over a complete configuration; "" unsets
		flags []string
		names string
	}{
		{name: "no issuer", set: map[string]string{oidcIssuerEnv: ""}, names: oidcIssuerEnv},
		{name: "subjects alone", set: map[string]string{oidcIssuerEnv: "", oidcClientIDEnv: "", oidcSecretEnv: ""},
			names: oidcIssuerEnv},
		{name: "no client id", set: map[string]string{oidcClientIDEnv: ""}, names: oidcClientIDEnv},
		{name: "no secret", set: map[string]string{oidcSecretEnv: ""}, names: oidcSecretEnv},
		{name: "a secret and a file", set: map[string]string{oidcSecretFileEnv: full}, names: oidcSecretFileEnv},
		{name: "a file that is not there", set: map[string]string{oidcSecretEnv: "",
			oidcSecretFileEnv: filepath.Join(dir, "absent")}, names: oidcSecretFileEnv},
		{name: "an empty file", set: map[string]string{oidcSecretEnv: "", oidcSecretFileEnv: empty},
			names: oidcSecretFileEnv},
		{name: "an issuer in clear", set: map[string]string{oidcIssuerEnv: "http://id.example.com"}, names: oidcIssuerEnv},
		{name: "a relative issuer", set: map[string]string{oidcIssuerEnv: "id.example.com/hub"}, names: oidcIssuerEnv},
		{name: "a query", set: map[string]string{oidcIssuerEnv: "https://id.example.com?a=b"}, names: oidcIssuerEnv},
		{name: "a fragment", set: map[string]string{oidcIssuerEnv: "https://id.example.com#"}, names: oidcIssuerEnv},
		{name: "a user in the issuer", set: map[string]string{
			oidcIssuerEnv: "https://u:" + testOIDCSecret + "@id.example.com"}, names: oidcIssuerEnv},
		{name: "the flag over the variable", flags: []string{"--oidc-issuer=ftp://id.example.com"}, names: oidcIssuerEnv},
		{name: "no public URL", set: map[string]string{"MACHINATOR_HUB_PUBLIC_URL": ""},
			names: "MACHINATOR_HUB_PUBLIC_URL"},
		{name: "a placeholder public URL", set: map[string]string{"MACHINATOR_HUB_PUBLIC_URL": "PLACEHOLDER"},
			names: "MACHINATOR_HUB_PUBLIC_URL"},
		{name: "a public URL with a query", set: map[string]string{"MACHINATOR_HUB_PUBLIC_URL": "https://h.example.com?a"},
			names: "MACHINATOR_HUB_PUBLIC_URL"},
		{name: "a bad pair", set: map[string]string{oidcSubjectsEnv: "ada@example.com"}, names: oidcSubjectsEnv},
		{name: "the hosted variable", set: map[string]string{hostedEnv: "1"}, names: "--hosted"},
		{name: "the hosted flag", flags: []string{"--hosted"}, names: "--hosted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := completeSSOEnv()
			maps.Copy(env, tt.set)
			ssoEnv(t, env)
			// Nothing listens there: a refusal that waited for the store would name the database instead.
			args := append([]string{"hub", "--database-url", "postgres://127.0.0.1:1/none", "--listen", "127.0.0.1:0"},
				tt.flags...)
			code, stdout, stderr := runCLI(t, args...)
			if code == exitOK || !strings.Contains(stderr, "hub: refusing to start") || !strings.Contains(stderr, tt.names) {
				t.Errorf("exit %d, stderr %q; want a refusal naming %s", code, stderr, tt.names)
			}
			if strings.Contains(stdout+stderr, testOIDCSecret) {
				t.Error("the output holds the client secret")
			}
		})
	}
}

func TestParseSubjects(t *testing.T) {
	tests := []struct {
		name, list string
		want       map[string]string
	}{
		{name: "none", list: "", want: map[string]string{}},
		{name: "trimmed and lower-cased", list: " Ada@Example.com = Sub-A , b@example.com=sub-b",
			want: map[string]string{"Sub-A": "ada@example.com", "sub-b": "b@example.com"}},
		{name: "a subject holding =", list: "a@example.com=x=y", want: map[string]string{"x=y": "a@example.com"}},
		{name: "no =", list: "a@example.com"},
		{name: "no email", list: "=sub"},
		{name: "no subject", list: "a@example.com= "},
		{name: "a trailing comma", list: "a@example.com=s,"},
		{name: "an email twice", list: "a@example.com=s,A@example.com=t"},
		{name: "a subject twice", list: "a@example.com=s,b@example.com=s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSubjects(tt.list)
			if tt.want == nil {
				if err == nil || !strings.Contains(err.Error(), oidcSubjectsEnv) {
					t.Fatalf("parseSubjects = %v, %v; want a refusal naming the variable", got, err)
				}
				return
			}
			if err != nil || !maps.Equal(got, tt.want) {
				t.Fatalf("parseSubjects = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestHubStartsWithSingleSignOnSettings(t *testing.T) {
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte(testOIDCSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile := completeSSOEnv()
	fromFile[oidcSecretEnv], fromFile[oidcSecretFileEnv], fromFile[oidcSubjectsEnv] = "", secretFile, ""
	required := completeSSOEnv()
	required["MACHINATOR_HUB_REQUIRE_TWO_FACTOR"] = "1"
	required["MACHINATOR_SECRETS_KEY"] = base64.StdEncoding.EncodeToString(make([]byte, 32))
	tests := []struct {
		name string
		env  map[string]string
		logs []string
	}{
		{name: "a second factor required", env: required,
			logs: []string{`second_factor="the issuer's sign-in stands in for this hub's for them"`}},
		{name: "an unreachable issuer", env: completeSSOEnv(), logs: []string{`msg="hub: single sign-on"`,
			"redirect_uri=https://hub.example.com/login/oidc/callback", "pinned=1"}},
		{name: "a secret file and no subjects", env: fromFile,
			logs: []string{"pinned=0", "no subject is pinned"}},
		{name: "every variable empty, hosted", env: map[string]string{hostedEnv: "1"}},
		{name: "every variable empty, no public URL", env: map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssoEnv(t, tt.env)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			addr, done, stderr := startHub(t, ctx, "hub", "--database-url", storetest.DSN(t), "--listen", "127.0.0.1:0")
			resp := get(t, "http://"+addr+"/version", "")
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("GET /version: status %d", resp.StatusCode)
			}
			cancel()
			waitExit(t, done)
			log := stderr.String()
			for _, want := range tt.logs {
				if !strings.Contains(log, want) {
					t.Errorf("the log lacks %q:\n%s", want, log)
				}
			}
			if len(tt.logs) == 0 && strings.Contains(log, "single sign-on") {
				t.Errorf("the log speaks of single sign-on:\n%s", log)
			}
			if strings.Contains(log, testOIDCSecret) {
				t.Error("the log holds the client secret")
			}
		})
	}
}

func TestDeployFilesNameTheSingleSignOnVariables(t *testing.T) {
	all := []string{oidcIssuerEnv, oidcClientIDEnv, oidcSecretEnv, oidcSubjectsEnv}
	tests := []struct {
		file, line string // the line each variable has, with NAME in its place
		names      []string
	}{
		{"hub.env.example", "# NAME=", append([]string{oidcSecretFileEnv}, all...)},
		{"compose.env.example", "NAME=\n", all},
		{"compose.yml", "      NAME: ${NAME:-}\n", all},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			data, err := os.ReadFile("../../deploy/" + tt.file)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			for _, name := range tt.names {
				if want := "\n" + strings.ReplaceAll(tt.line, "NAME", name); !strings.Contains("\n"+string(data), want) {
					t.Errorf("deploy/%s lacks %q", tt.file, want)
				}
			}
		})
	}
}
