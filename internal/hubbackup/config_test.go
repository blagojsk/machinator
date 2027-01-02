package hubbackup

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/backup"
)

const (
	testAccessKey = "AKIATESTACCESSKEYID1"
	testSecretKey = "test-secret-access-key-do-not-print"
)

// validConfig is a configuration that passes Validate, with its key file and spool under t.TempDir.
func validConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte("test-passphrase-not-a-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Source: "compose", ComposeFile: filepath.Join(dir, "compose.yml"), Database: DefaultDatabase,
		DatabaseUser: DefaultDatabaseUser, S3Endpoint: "http://127.0.0.1:9000", S3Region: DefaultRegion,
		S3Bucket: "dumps", S3AccessKeyID: testAccessKey, S3SecretKey: testSecretKey, Prefix: DefaultPrefix,
		KeyFile: keyFile, Keep: DefaultKeep, Dir: filepath.Join(dir, "spool"), MaxAge: DefaultMaxAge,
	}
}

func TestValidateRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(*Config)
		want string // the variable the error names; "" means accepted
	}{
		{"valid", func(*Config) {}, ""},
		{"source unset", func(c *Config) { c.Source = "" }, VarSource},
		{"source unknown", func(c *Config) { c.Source = "docker" }, VarSource},
		{"local needs no compose file", func(c *Config) { c.Source, c.ComposeFile, c.DatabaseUser = "local", "x", "!" }, ""},
		{"relative compose file", func(c *Config) { c.ComposeFile = "compose.yml" }, VarComposeFile},
		{"database injection", func(c *Config) { c.Database = "machinator; DROP DATABASE x" }, VarDatabase},
		{"database with a dash", func(c *Config) { c.Database = "a-b" }, VarDatabase},
		{"database of 64 bytes", func(c *Config) { c.Database = strings.Repeat("a", 64) }, VarDatabase},
		{"database of 63 bytes", func(c *Config) { c.Database = strings.Repeat("a", 63) }, ""},
		{"database is the scratch one", func(c *Config) { c.Database = "machinator_drill" }, VarDatabase},
		{"user injection", func(c *Config) { c.DatabaseUser = "x; y" }, VarDatabaseUser},
		{"user the scratch name is fine", func(c *Config) { c.DatabaseUser = "machinator_drill" }, ""},
		{"endpoint unset", func(c *Config) { c.S3Endpoint = "" }, VarS3Endpoint},
		{"endpoint not http", func(c *Config) { c.S3Endpoint = "ftp://x" }, VarS3Endpoint},
		{"region empty", func(c *Config) { c.S3Region = "" }, VarS3Region},
		{"bucket unset", func(c *Config) { c.S3Bucket = "" }, VarS3Bucket},
		{"path style yes", func(c *Config) { c.S3PathStyle = "yes" }, VarS3PathStyle},
		{"path style 1", func(c *Config) { c.S3PathStyle = "1" }, ""},
		{"path style 0", func(c *Config) { c.S3PathStyle = "0" }, ""},
		{"access key unset", func(c *Config) { c.S3AccessKeyID = "" }, VarS3AccessKeyID},
		{"secret unset", func(c *Config) { c.S3SecretKey = "" }, VarS3SecretKey},
		{"prefix empty", func(c *Config) { c.Prefix = "" }, VarPrefix},
		{"prefix without its slash", func(c *Config) { c.Prefix = "machinator-hub" }, VarPrefix},
		{"prefix absolute", func(c *Config) { c.Prefix = "/abs/" }, VarPrefix},
		{"prefix climbing", func(c *Config) { c.Prefix = "a/../b/" }, VarPrefix},
		{"key file unset", func(c *Config) { c.KeyFile = "" }, VarKeyFile},
		{"keep 23h", func(c *Config) { c.Keep = "23h" }, VarKeep},
		{"keep 24h", func(c *Config) { c.Keep = "24h" }, ""},
		{"keep not a duration", func(c *Config) { c.Keep = "a month" }, VarKeep},
		{"relative spool", func(c *Config) { c.Dir = "spool" }, VarDir},
		{"max age zero", func(c *Config) { c.MaxAge = "0s" }, VarMaxAge},
		{"relative file", func(c *Config) { c.Files = "env" }, VarFiles},
		{"two files with one base name", func(c *Config) { c.Files = "/a/hub.env,/b/hub.env" }, VarFiles},
		{"base name with ..", func(c *Config) { c.Files = "/a/x..y" }, VarFiles},
		{"base name ending in a dot", func(c *Config) { c.Files = "/a/x." }, VarFiles},
		{"base name with a space", func(c *Config) { c.Files = "/a/x y" }, VarFiles},
		{"an empty element", func(c *Config) { c.Files = "/a/x," }, VarFiles},
		{"two files", func(c *Config) { c.Files = "/a/.env,/b/secrets.key" }, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := validConfig(t)
			tc.edit(&c)
			err := c.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want an error naming %s", err, tc.want)
			}
			for _, secret := range []string{testAccessKey, testSecretKey, "test-passphrase-not-a-secret"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error holds a credential: %v", err)
				}
			}
		})
	}
}

func TestPassphrase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		mode    os.FileMode
		want    string
		errHas  string
	}{
		{"trailing line break", "first\n", 0o600, "first", ""},
		{"two lines use the first", "first\nsecond\n", 0o600, "first", ""},
		{"no line break", "first", 0o400, "first", ""},
		{"empty", "", 0o600, "", "is empty"},
		{"only a line break", "\n", 0o600, "", "is empty"},
		{"group readable", "x\n", 0o640, "", "must not be readable by group or others"},
		{"other readable", "x\n", 0o604, "", "must not be readable by group or others"},
		{"group writable", "x\n", 0o620, "", "must not be readable by group or others"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "key")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			got, err := Config{KeyFile: path}.Passphrase()
			if tc.errHas != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errHas) || !strings.Contains(err.Error(), path) {
					t.Fatalf("error = %v, want it to name the path and say %q", err, tc.errHas)
				}
				if tc.content != "" && strings.Contains(err.Error(), strings.TrimSpace(tc.content)+"\n") {
					t.Errorf("the error holds the content")
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("Passphrase = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "absent")
		if _, err := (Config{KeyFile: path}).Passphrase(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("error = %v, want it to name %s", err, path)
		}
	})
}

func TestArgvPerSource(t *testing.T) {
	t.Parallel()
	compose := Config{
		Source: "compose", ComposeFile: "/opt/machinator/compose.yml", Database: "machinator", DatabaseUser: "machinator",
	}
	local := Config{Source: "local", Database: "machinator"}
	cp := []string{"docker", "compose", "-f", "/opt/machinator/compose.yml", "exec", "-T", "db"}
	lp := []string{"runuser", "-u", "postgres", "--"}
	join := func(prefix []string, rest ...string) []string { return append(append([]string{}, prefix...), rest...) }
	tests := []struct {
		name string
		got  []string
		want []string
	}{
		{"compose dump", compose.DumpArgv(), join(cp, "pg_dump", "-Fc", "-U", "machinator", "machinator")},
		{"compose check", compose.CheckArgv(), join(cp, "pg_restore", "--list")},
		{"compose dropdb", compose.DropdbArgv(), join(cp, "dropdb", "-U", "machinator", "--if-exists", "machinator_drill")},
		{"compose createdb", compose.CreatedbArgv(), join(cp, "createdb", "-U", "machinator", "machinator_drill")},
		{"compose restore", compose.RestoreArgv(),
			join(cp, "pg_restore", "-U", "machinator", "--no-owner", "--no-privileges", "-d", "machinator_drill")},
		{"compose count", compose.CountArgv(), join(cp, "psql", "-U", "machinator", "-X", "-q", "-At", "-v",
			"ON_ERROR_STOP=1", "-d", "machinator_drill", "-c", countQuery)},
		{"local dump", local.DumpArgv(), join(lp, "pg_dump", "-Fc", "machinator")},
		{"local check", local.CheckArgv(), []string{"pg_restore", "--list"}},
		{"local dropdb", local.DropdbArgv(), join(lp, "dropdb", "--if-exists", "machinator_drill")},
		{"local createdb", local.CreatedbArgv(), join(lp, "createdb", "machinator_drill")},
		{"local restore", local.RestoreArgv(),
			join(lp, "pg_restore", "--no-owner", "--no-privileges", "-d", "machinator_drill")},
		{"local count", local.CountArgv(), join(lp, "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1",
			"-d", "machinator_drill", "-c", countQuery)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Errorf("argv\n got %q\nwant %q", tc.got, tc.want)
			}
		})
	}
}

// TestAcceptedKeysReachTheObjectStore proves Validate leaves no refusal for after pg_dump has run: every key built
// from an accepted prefix and base name is accepted by the object store client.
func TestAcceptedKeysReachTheObjectStore(t *testing.T) {
	t.Parallel()
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		paths = append(paths, r.URL.Path)
	}))
	t.Cleanup(server.Close)
	for _, prefix := range []string{DefaultPrefix, "a/", "a/b c/", "x$/y+z/", "._-/"} {
		for _, base := range []string{".env", "hub.env", "a_b-c", "secrets.key", "x.y.z"} {
			c := validConfig(t)
			c.S3Endpoint, c.S3PathStyle, c.Prefix, c.Files = server.URL, "1", prefix, "/etc/"+base
			if err := c.Validate(); err != nil {
				t.Fatalf("Validate refused prefix %q base %q: %v", prefix, base, err)
			}
			key := prefix + "hub-20261214T033007Z-v1.9.0.file-" + base + ".enc"
			err := backup.NewClient(server.Client(), nil).Put(context.Background(), c.Storage(), key,
				strings.NewReader(""), 0, backup.NewHasher().Sums())
			if err != nil {
				t.Errorf("the object store client refused %q: %v", key, err)
			}
		}
	}
	if len(paths) != 25 {
		t.Errorf("%d requests reached the store, want 25", len(paths))
	}
}
