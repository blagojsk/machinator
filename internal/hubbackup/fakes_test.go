package hubbackup

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/backup"
)

var testClock = time.Date(2026, 12, 14, 3, 30, 7, 0, time.UTC)

// call is one request the object store saw.
type call struct {
	method, key, sha string
}

// fakeStore is an in-memory object store behind httptest. fail answers a status for a request before it is handled.
type fakeStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	calls   []call
	fail    func(method, key string) int
	server  *httptest.Server
}

func newFakeStore(t *testing.T) *fakeStore {
	t.Helper()
	s := &fakeStore{objects: map[string][]byte{}}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *fakeStore) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/dumps/")
	if r.URL.Path == "/dumps" {
		key = ""
	}
	s.calls = append(s.calls, call{r.Method, key, r.Header.Get("X-Amz-Content-Sha256")})
	if s.fail != nil {
		if code := s.fail(r.Method, key); code != 0 {
			w.WriteHeader(code)
			_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
			return
		}
	}
	switch {
	case r.Method == http.MethodGet && key == "":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range s.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		type content struct {
			Key  string
			Size int
		}
		res := struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []content
		}{}
		for _, k := range keys {
			res.Contents = append(res.Contents, content{k, len(s.objects[k])})
		}
		_ = xml.NewEncoder(w).Encode(res)
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if sum := md5.Sum(body); r.Header.Get("Content-Md5") != base64.StdEncoding.EncodeToString(sum[:]) {
			// What a bucket with object lock does.
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.objects[key] = body
	case r.Method == http.MethodGet:
		body, ok := s.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<Error><Code>NoSuchKey</Code></Error>"))
			return
		}
		_, _ = w.Write(body)
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *fakeStore) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

func (s *fakeStore) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// put stores an encrypted object under pass, as a run of the backup would have.
func (s *fakeStore) put(t *testing.T, key, pass string, plain []byte) {
	t.Helper()
	var buf bytes.Buffer
	e, err := NewEncrypter(&buf, []byte(pass), bytes.NewReader([]byte("saltsalt")))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.Write(plain)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.objects[key] = buf.Bytes()
	s.mu.Unlock()
}

// runCall is one program the recording runner was asked to run, with the standard input it consumed.
type runCall struct {
	argv  []string
	stdin []byte
}

// recordingRunner records every program and answers through respond, which may write to out and consume nothing:
// the runner drains standard input itself, as a real program would.
type recordingRunner struct {
	mu      sync.Mutex
	calls   []runCall
	respond func(argv []string, out io.Writer) (stderr string, err error)
}

func (r *recordingRunner) RunStream(
	_ context.Context, in io.Reader, out io.Writer, name string, args ...string,
) ([]byte, error) {
	var consumed []byte
	if in != nil {
		consumed, _ = io.ReadAll(in)
	}
	argv := append([]string{name}, args...)
	r.mu.Lock()
	r.calls = append(r.calls, runCall{argv, consumed})
	r.mu.Unlock()
	if r.respond == nil {
		return nil, nil
	}
	stderr, err := r.respond(argv, out)
	return []byte(stderr), err
}

func (r *recordingRunner) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		out = append(out, strings.Join(c.argv, " "))
	}
	return out
}

// harness is one Commands wired to the fakes, with its spool and key file under t.TempDir.
type harness struct {
	*Commands
	store  *fakeStore
	runner *recordingRunner
	out    *bytes.Buffer
	errw   *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store := newFakeStore(t)
	cfg := validConfig(t)
	cfg.S3Endpoint, cfg.S3PathStyle = store.server.URL, "1"
	h := &harness{store: store, runner: &recordingRunner{}, out: &bytes.Buffer{}, errw: &bytes.Buffer{}}
	h.Commands = &Commands{
		Config: cfg, Runner: h.runner, Client: backup.NewClient(store.server.Client(), nil),
		Now: func() time.Time { return testClock }, Version: "v1.9.0",
		Random: bytes.NewReader(bytes.Repeat([]byte("saltsalt"), 64)), Stdout: h.out, Stderr: h.errw,
	}
	return h
}

func (h *harness) spoolEntries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(h.Config.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (h *harness) decrypt(t *testing.T, key string) []byte {
	t.Helper()
	got, err := io.ReadAll(NewDecrypter(bytes.NewReader(h.store.objects[key]), []byte("test-passphrase-not-a-secret")))
	if err != nil {
		t.Fatalf("decrypt %s: %v", key, err)
	}
	return got
}

func (h *harness) allOutput() string {
	return h.out.String() + h.errw.String() + fmt.Sprint(h.runner.names())
}

// withPass returns cfg with a key file holding another passphrase.
func withPass(t *testing.T, cfg Config, passphrase string) Config {
	t.Helper()
	path := cfg.KeyFile + ".other"
	if err := os.WriteFile(path, []byte(passphrase+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.KeyFile = path
	return cfg
}
