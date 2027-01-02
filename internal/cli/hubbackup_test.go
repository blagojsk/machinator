package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hubbackup"
)

// hubBackupStore is an object store that answers every listing with the objects it holds and records each request.
type hubBackupStore struct {
	mu       sync.Mutex
	objects  map[string][]byte
	requests []string
	server   *httptest.Server
}

func newHubBackupStore(t *testing.T) *hubBackupStore {
	t.Helper()
	s := &hubBackupStore{objects: map[string][]byte{}}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		key := strings.TrimPrefix(r.URL.Path, "/dumps/")
		switch {
		case r.Method == http.MethodPut:
			s.objects[key], _ = io.ReadAll(r.Body)
		case r.URL.Path == "/dumps":
			res := struct {
				XMLName  xml.Name `xml:"ListBucketResult"`
				Contents []struct{ Key string }
			}{}
			for k := range s.objects {
				res.Contents = append(res.Contents, struct{ Key string }{k})
			}
			_ = xml.NewEncoder(w).Encode(res)
		case r.Method == http.MethodGet:
			_, _ = w.Write(s.objects[key])
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *hubBackupStore) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// hubBackupRecorder is the runner a test installs: it records every program and writes a dump for pg_dump.
type hubBackupRecorder struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *hubBackupRecorder) RunStream(
	_ context.Context, in io.Reader, out io.Writer, name string, args ...string,
) ([]byte, error) {
	if in != nil {
		_, _ = io.Copy(io.Discard, in)
	}
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	r.mu.Unlock()
	if out != nil && strings.Contains(strings.Join(args, " "), "pg_dump") {
		_, _ = io.WriteString(out, "PGDMP a dump")
	}
	return nil, nil
}

func (r *hubBackupRecorder) joined() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, c := range r.calls {
		b.WriteString(strings.Join(c, " ") + "\n")
	}
	return b.String()
}

// hubBackupEnv sets every hub backup variable for a test: paths under t.TempDir, the store's URL, and a key file.
func hubBackupEnv(t *testing.T, store *hubBackupStore) (keyFile string) {
	t.Helper()
	dir := t.TempDir()
	keyFile = filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte("test-passphrase-not-a-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		hubbackup.VarSource: "compose", hubbackup.VarComposeFile: filepath.Join(dir, "compose.yml"),
		hubbackup.VarDatabase: "machinator", hubbackup.VarDatabaseUser: "machinator",
		hubbackup.VarS3Endpoint: store.server.URL, hubbackup.VarS3Region: "us-east-1", hubbackup.VarS3Bucket: "dumps",
		hubbackup.VarS3PathStyle: "1", hubbackup.VarS3AccessKeyID: "AKIATESTACCESSKEYID1",
		hubbackup.VarS3SecretKey: "test-secret-access-key-do-not-print", hubbackup.VarPrefix: "machinator-hub/",
		hubbackup.VarKeyFile: keyFile, hubbackup.VarFiles: "", hubbackup.VarKeep: "744h",
		hubbackup.VarDir: filepath.Join(dir, "spool"), hubbackup.VarMaxAge: "48h",
		"MACHINATOR_DATABASE_URL": "",
	} {
		t.Setenv(k, v)
	}
	return keyFile
}

func installRecorder(t *testing.T) *hubBackupRecorder {
	t.Helper()
	r := &hubBackupRecorder{}
	old := hubBackupRunner
	hubBackupRunner = r
	t.Cleanup(func() { hubBackupRunner = old })
	return r
}

func TestHubBackupRunsWithoutADatabaseURL(t *testing.T) {
	store := newHubBackupStore(t)
	hubBackupEnv(t, store)
	rec := installRecorder(t)
	code, stdout, stderr := runCLI(t, "hub", "backup")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "hub backup: machinator-hub/hub-") || !strings.Contains(stdout, "uploaded") {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(rec.joined(), "pg_dump -Fc -U machinator machinator") {
		t.Errorf("programs:\n%s", rec.joined())
	}
	if strings.Contains(stdout+stderr+rec.joined(), "test-secret-access-key-do-not-print") {
		t.Error("the secret access key is in an output or an argument")
	}
}

func TestHubBackupFlagWinsOverVariable(t *testing.T) {
	tests := []struct {
		name, variable, value string
		flag                  []string
		want                  string // what the recorder must see; "" means only that the run succeeds
	}{
		{"a string", hubbackup.VarDatabase, "fromenv", []string{"--database", "fromflag"}, "fromflag"},
		{"a duration", hubbackup.VarKeep, "1h", []string{"--keep", "48h"}, ""},
		{"a switch", hubbackup.VarS3PathStyle, "yes", []string{"--s3-path-style", "1"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newHubBackupStore(t)
			hubBackupEnv(t, store)
			t.Setenv(tc.variable, tc.value)
			rec := installRecorder(t)
			code, _, stderr := runCLI(t, append([]string{"hub", "backup"}, tc.flag...)...)
			if code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if tc.want != "" && !strings.Contains(rec.joined(), tc.want) {
				t.Errorf("programs:\n%s", rec.joined())
			}
			if tc.want != "" && strings.Contains(rec.joined(), "fromenv") {
				t.Errorf("the variable won:\n%s", rec.joined())
			}
		})
	}
	t.Run("the variable alone is refused", func(t *testing.T) {
		store := newHubBackupStore(t)
		hubBackupEnv(t, store)
		t.Setenv(hubbackup.VarKeep, "1h")
		rec := installRecorder(t)
		code, _, stderr := runCLI(t, "hub", "backup")
		if code == exitOK || !strings.Contains(stderr, hubbackup.VarKeep) || rec.joined() != "" {
			t.Errorf("exit %d, stderr %q, programs %q", code, stderr, rec.joined())
		}
	})
}

func TestHubBackupNamesAMissingCredentialAndRunsNothing(t *testing.T) {
	store := newHubBackupStore(t)
	hubBackupEnv(t, store)
	t.Setenv(hubbackup.VarS3SecretKey, "")
	rec := installRecorder(t)
	code, _, stderr := runCLI(t, "hub", "backup")
	const want = "hub backup: MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY is not set"
	if code == exitOK || !strings.Contains(stderr, want) {
		t.Fatalf("exit %d, stderr %q, want %q", code, stderr, want)
	}
	if len(store.seen()) != 0 || rec.joined() != "" {
		t.Errorf("a request or a program ran: %v %q", store.seen(), rec.joined())
	}
}

func TestHubBackupCredentialsHaveNoFlag(t *testing.T) {
	store := newHubBackupStore(t)
	hubBackupEnv(t, store)
	rec := installRecorder(t)
	for _, flagName := range []string{"--s3-secret-access-key", "--s3-access-key-id"} {
		code, _, stderr := runCLI(t, "hub", "backup", flagName, "x")
		if code != exitUsage || !strings.Contains(stderr, "flag provided but not defined") {
			t.Errorf("%s: exit %d, stderr %q", flagName, code, stderr)
		}
	}
	if rec.joined() != "" || len(store.seen()) != 0 {
		t.Error("something ran")
	}
}

func TestHubRestoreKeepsItsStreamsApart(t *testing.T) {
	store := newHubBackupStore(t)
	hubBackupEnv(t, store)
	installRecorder(t)
	key := "machinator-hub/hub-20261214T033007Z-v1.9.0.dump.enc"
	var enc bytes.Buffer
	e, err := hubbackup.NewEncrypter(&enc, []byte("test-passphrase-not-a-secret"), strings.NewReader("saltsalt"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.Write([]byte("PGDMP the bytes"))
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	store.objects[key] = enc.Bytes()

	code, stdout, stderr := runCLI(t, "hub", "restore")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "PGDMP the bytes" {
		t.Errorf("stdout = %q, want the dump and nothing else", stdout)
	}
	if !strings.Contains(stderr, key) {
		t.Errorf("stderr = %q, want the key taken", stderr)
	}
}

func TestHubBackupCommandsAreListed(t *testing.T) {
	_, stdout, _ := runCLI(t, "help")
	for _, want := range []string{"hub backup", "hub restore ", "hub restore-drill"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help does not name %q", want)
		}
	}
}

func TestHubIgnoresTheBackupVariables(t *testing.T) {
	t.Setenv("MACHINATOR_DATABASE_URL", "")
	_, _, without := runCLI(t, "hub")
	store := newHubBackupStore(t)
	hubBackupEnv(t, store)
	code, _, with := runCLI(t, "hub")
	if code == exitOK || with != without {
		t.Errorf("hub with the backup variables set:\n%q\nwithout:\n%q", with, without)
	}
}
