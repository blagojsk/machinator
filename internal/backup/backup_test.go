package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeRunner stands in for docker. It records every invocation in order,
// drains whatever was written to standard input so a pipe on the other end
// never blocks, and answers with whatever the test's respond function says.
type fakeRunner struct {
	mu      sync.Mutex
	calls   [][]string
	stdin   map[string][]byte // the first program's standard input, keyed by the argument that names the step
	respond func(name string, args []string) (stdout string, stderr string, err error)
}

func (r *fakeRunner) RunStream(_ context.Context, in io.Reader, out io.Writer, name string, args ...string) ([]byte, error) {
	var consumed []byte
	if in != nil {
		consumed, _ = io.ReadAll(in)
	}
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	if len(consumed) > 0 {
		if r.stdin == nil {
			r.stdin = map[string][]byte{}
		}
		r.stdin[strings.Join(args, " ")] = consumed
	}
	respond := r.respond
	r.mu.Unlock()

	if respond == nil {
		return nil, nil
	}
	stdout, stderr, err := respond(name, args)
	if out != nil && stdout != "" {
		if _, werr := io.WriteString(out, stdout); werr != nil {
			return []byte(stderr), werr
		}
	}
	return []byte(stderr), err
}

// invocations renders the recorded calls as one string per call, which is
// what an assertion about "did this step run" reads best against.
func (r *fakeRunner) invocations() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.calls))
	for i, c := range r.calls {
		out[i] = strings.Join(c, " ")
	}
	return out
}

// contentMD5 is the Content-MD5 of body, computed here and not by the code under test.
func contentMD5(body []byte) string {
	sum := md5.Sum(body)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// objectStore is an S3-compatible server just complete enough for these
// tests: it keeps what was put and serves it back.
type objectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	deleted []string
}

func newObjectStore(t *testing.T) (*objectStore, model.BackupStorage, *http.Client) {
	t.Helper()
	store := &objectStore{objects: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		store.mu.Lock()
		defer store.mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("Content-Md5") != contentMD5(body) {
				// What a bucket with object lock does.
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			store.objects[r.URL.Path] = body
		case http.MethodGet:
			body, ok := store.objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		case http.MethodDelete:
			store.deleted = append(store.deleted, r.URL.Path)
			delete(store.objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(server.Close)
	return store, model.BackupStorage{
		Endpoint:        server.URL,
		Region:          "eu-central-1",
		Bucket:          "dumps",
		AccessKeyID:     exampleKeyID,
		SecretAccessKey: exampleSecret,
		PathStyle:       true,
	}, server.Client()
}

// object returns what was stored under one key.
func (o *objectStore) object(key string) ([]byte, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	body, ok := o.objects["/dumps/"+key]
	return body, ok
}

// put is how a restore test seeds the dump it is going to fetch.
func (o *objectStore) put(key string, body []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.objects["/dumps/"+key] = body
}

// testSpec is a valid spec every test starts from and adjusts.
func testSpec(engine model.DatabaseEngine, storage model.BackupStorage) model.BackupSpec {
	return model.BackupSpec{
		DatabaseID: "0a1b2c3d",
		Engine:     engine,
		Version:    "18-alpine",
		Container:  model.DatabaseContainer("0a1b2c3d"),
		Name:       "orders",
		Password:   "s3cr3tpassword",
		Key:        "machinator/00000000/0a1b2c3d/20250101T000000Z.dump.gz",
		Storage:    storage,
	}
}

// newTestBackuper is New with the readiness poll cut to nothing: a fake
// docker answers at once, and two seconds sixty times over is not what these
// tests are about.
func newTestBackuper(t *testing.T, r Runner, h *http.Client) *Backuper {
	t.Helper()
	b := New(r, h, t.TempDir())
	b.pause = 0
	b.tries = 3
	return b
}

func TestBackupWritesTheCompressedDumpToTheObjectStore(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	const dump = "PGDMP the whole database"
	runner := &fakeRunner{respond: func(_ string, _ []string) (string, string, error) {
		return dump, "", nil
	}}
	spec := testSpec(model.EnginePostgreSQL, storage)

	res, err := newTestBackuper(t, runner, httpClient).Backup(context.Background(), spec)
	if err != nil {
		t.Fatalf("Backup: %v\n%s", err, res.Log)
	}
	body, ok := store.object(spec.Key)
	if !ok {
		t.Fatalf("nothing was written to %s", spec.Key)
	}
	if int64(len(body)) != res.SizeBytes {
		t.Errorf("reported %d bytes, stored %d", res.SizeBytes, len(body))
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("the object is not gzip: %v", err)
	}
	got, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read the object: %v", err)
	}
	if string(got) != dump {
		t.Errorf("the object holds %q, want %q", got, dump)
	}
}

func TestBackupWaitsForTheContainerToAnswerBeforeDumpingIt(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EnginePostgreSQL, storage)

	// databases.status moves to running the moment the container starts,
	// which for a database created moments ago is before PostgreSQL inside
	// it has finished its own startup. This fakes exactly that: not ready
	// twice, then up for good.
	var readyCalls, dumpCalls int
	const dump = "PGDMP the whole database"
	runner := &fakeRunner{respond: func(_ string, args []string) (string, string, error) {
		for _, a := range args {
			if a == "pg_isready" {
				readyCalls++
				if readyCalls <= 2 {
					return "", "", errors.New("exit status 2")
				}
				return "", "", nil
			}
			if a == "pg_dump" {
				dumpCalls++
			}
		}
		return dump, "", nil
	}}
	// Two more tries than newTestBackuper gives: recovering from two not-yet
	// answers takes four probes where a container already up would need two.
	b := newTestBackuper(t, runner, httpClient)
	b.tries = 5
	res, err := b.Backup(context.Background(), spec)
	if err != nil {
		t.Fatalf("Backup: %v\n%s", err, res.Log)
	}
	if dumpCalls == 0 {
		t.Fatalf("the dump never ran:\n%s", res.Log)
	}
	if _, ok := store.object(spec.Key); !ok {
		t.Fatalf("nothing was written to %s", spec.Key)
	}
	if readyCalls < 4 {
		t.Errorf("readiness was probed %d times before the dump ran, want at least 4: "+
			"the container reporting started must not be enough to call the engine ready", readyCalls)
	}
}

func TestBackupLogHoldsNoPassword(t *testing.T) {
	t.Parallel()
	_, storage, httpClient := newObjectStore(t)
	for _, engine := range model.DatabaseEngines {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			runner := &fakeRunner{respond: func(_ string, _ []string) (string, string, error) {
				return "dump", "", nil
			}}
			spec := testSpec(engine, storage)
			res, err := newTestBackuper(t, runner, httpClient).Backup(context.Background(), spec)
			if err != nil {
				t.Fatalf("Backup: %v", err)
			}
			if strings.Contains(res.Log, spec.Password) {
				t.Errorf("the password is in the log:\n%s", res.Log)
			}
		})
	}
}

func TestRedactHidesWhatItIsGiven(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   []string
		want string
	}{
		{"an environment argument", []string{"exec", "-e", "PGPASSWORD=hunter2", "c"}, "exec -e PGPASSWORD=<redacted> c"},
		{"redis-cli -a", []string{"redis-cli", "-a", "hunter2", "PING"}, "redis-cli -a <redacted> PING"},
		{"requirepass", []string{"redis-server", "--requirepass", "hunter2"}, "redis-server --requirepass <redacted>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Join(redact(tc.in), " "); got != tc.want {
				t.Errorf("redact = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDumpCommandPerEngine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		engine model.DatabaseEngine
		want   string
	}{
		{
			engine: model.EnginePostgreSQL,
			want: "docker exec --env-file /env/f machinator-db-0a1b2c3d " +
				"pg_dump --format=custom --no-owner --username orders --dbname orders",
		},
		{
			engine: model.EngineMySQL,
			want: "docker exec --env-file /env/f machinator-db-0a1b2c3d " +
				"mysqldump --single-transaction --user root --databases orders",
		},
		{
			engine: model.EngineMariaDB,
			want: "docker exec --env-file /env/f machinator-db-0a1b2c3d " +
				"mariadb-dump --single-transaction --user root --databases orders",
		},
		{
			engine: model.EngineRedis,
			want: "docker exec --env-file /env/f machinator-db-0a1b2c3d " +
				"redis-cli --no-auth-warning --rdb -",
		},
	}
	for _, tc := range tests {
		t.Run(string(tc.engine), func(t *testing.T) {
			t.Parallel()
			spec := testSpec(tc.engine, model.BackupStorage{})
			name, args := dumpCommand(spec, spec.Container, "/env/f")
			if got := name + " " + strings.Join(args, " "); got != tc.want {
				t.Errorf("dump command\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestVerifyRestoresIntoAScratchContainerAndLeavesTheRealOneAlone(t *testing.T) {
	t.Parallel()
	for _, engine := range model.DatabaseEngines {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			store, storage, httpClient := newObjectStore(t)
			spec := testSpec(engine, storage)
			spec.Verify = true
			store.put(spec.Key, gzipped(t, "a dump"))

			runner := &fakeRunner{}
			res, err := newTestBackuper(t, runner, httpClient).Restore(context.Background(), spec)
			if err != nil {
				t.Fatalf("Restore: %v\n%s", err, res.Log)
			}
			calls := runner.invocations()
			scratch := model.VerifyContainer(spec.DatabaseID)
			mustContain(t, calls, "--name "+scratch)
			mustContain(t, calls, "docker rm --force "+scratch)
			// The real container is only ever mentioned by a verification
			// that has strayed into doing the restore it was told not to.
			for _, c := range calls {
				if strings.Contains(c, spec.Container) {
					t.Errorf("a verification touched the real container: %s", c)
				}
			}
		})
	}
}

func TestWaitReadySurvivesATemporaryServerAnsweringOnce(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EngineMySQL, storage)
	spec.Verify = true
	store.put(spec.Key, gzipped(t, "a dump"))

	// mysql:8's own entrypoint starts a temporary, socket-only server to run
	// its init scripts and tears it down before the real one comes up. The
	// temporary server answers a readiness probe once and is then gone by the
	// next one -- exactly what this fakes: the second probe fails, every one
	// after it succeeds. A restore that started after the first answer would
	// run against a server already on its way out.
	var readyCalls, restoreCalls int
	runner := &fakeRunner{respond: func(_ string, args []string) (string, string, error) {
		for _, a := range args {
			if a == "SELECT 1" {
				readyCalls++
				if readyCalls == 2 {
					return "", "Access denied for user 'root'@'localhost' (using password: YES)", errors.New("exit status 1")
				}
				return "", "", nil
			}
			if a == "mysql" && slices.Contains(args, "-i") {
				restoreCalls++
			}
		}
		return "", "", nil
	}}
	// One more try than newTestBackuper gives: recovering from a single
	// flicker takes four probes (answer, fail, answer, answer) where a
	// steady container would only need two.
	b := newTestBackuper(t, runner, httpClient)
	b.tries = 5
	res, err := b.Restore(context.Background(), spec)
	if err != nil {
		t.Fatalf("Restore: %v\n%s", err, res.Log)
	}
	if restoreCalls == 0 {
		t.Fatalf("the restore never ran:\n%s", res.Log)
	}
	if readyCalls < 4 {
		t.Errorf("readiness was probed %d times before the restore ran, want at least 4: "+
			"one answer must not be enough to call a temporary server ready", readyCalls)
	}
}

func TestRestoreRestoresIntoTheRealDatabaseAfterTheScratchCopyAnswered(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EnginePostgreSQL, storage)
	store.put(spec.Key, gzipped(t, "a dump"))

	runner := &fakeRunner{}
	res, err := newTestBackuper(t, runner, httpClient).Restore(context.Background(), spec)
	if err != nil {
		t.Fatalf("Restore: %v\n%s", err, res.Log)
	}
	calls := runner.invocations()
	scratch := model.VerifyContainer(spec.DatabaseID)
	scratchAt := indexOfContaining(calls, "pg_restore --clean --if-exists --no-owner --username orders --dbname orders")
	realAt := lastIndexOfContaining(calls, spec.Container+" pg_restore")
	if scratchAt < 0 || realAt < 0 {
		t.Fatalf("both restores should have run:\n%s", strings.Join(calls, "\n"))
	}
	if !strings.Contains(calls[scratchAt], scratch) {
		t.Errorf("the first restore was not into the scratch container: %s", calls[scratchAt])
	}
	if realAt <= scratchAt {
		t.Errorf("the real restore ran before the scratch one:\n%s", strings.Join(calls, "\n"))
	}
}

func TestRestoreRemovesTheScratchContainerWhenTheCopyDoesNotAnswer(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EnginePostgreSQL, storage)
	spec.Verify = true
	store.put(spec.Key, gzipped(t, "a dump"))

	// Everything works except the check itself, which is the case a
	// verification exists to catch.
	runner := &fakeRunner{respond: func(_ string, args []string) (string, string, error) {
		for _, a := range args {
			if a == "psql" {
				return "", "FATAL: database \"orders\" does not exist", errors.New("exit status 2")
			}
		}
		return "", "", nil
	}}
	res, err := newTestBackuper(t, runner, httpClient).Restore(context.Background(), spec)
	if !errors.Is(err, ErrNotVerified) {
		t.Fatalf("Restore error = %v, want ErrNotVerified", err)
	}
	mustContain(t, runner.invocations(), "docker rm --force "+model.VerifyContainer(spec.DatabaseID))
	if !strings.Contains(res.Log, "does not exist") {
		t.Errorf("the log does not carry what the check printed:\n%s", res.Log)
	}
}

func TestRestoreCopiesTheSnapshotIntoRedis(t *testing.T) {
	t.Parallel()
	store, storage, httpClient := newObjectStore(t)
	spec := testSpec(model.EngineRedis, storage)
	spec.Version = "7-alpine"
	const snapshot = "REDIS0011 a snapshot"
	store.put(spec.Key, gzipped(t, snapshot))

	runner := &fakeRunner{}
	res, err := newTestBackuper(t, runner, httpClient).Restore(context.Background(), spec)
	if err != nil {
		t.Fatalf("Restore: %v\n%s", err, res.Log)
	}
	calls := runner.invocations()
	mustContain(t, calls, "docker cp - "+spec.Container+":"+model.EngineRedis.DataDir())
	mustContain(t, calls, "docker restart "+spec.Container)
	mustContain(t, calls, "CONFIG SET save")

	runner.mu.Lock()
	defer runner.mu.Unlock()
	archive, ok := runner.stdin["cp - "+spec.Container+":"+model.EngineRedis.DataDir()]
	if !ok {
		t.Fatalf("docker cp was given no archive; saw %v", runner.stdin)
	}
	tr := tar.NewReader(bytes.NewReader(archive))
	header, err := tr.Next()
	if err != nil {
		t.Fatalf("read the archive: %v", err)
	}
	if header.Name != model.RedisDumpFile {
		t.Errorf("the archive holds %q, want %q", header.Name, model.RedisDumpFile)
	}
	body, _ := io.ReadAll(tr)
	if string(body) != snapshot {
		t.Errorf("the archive holds %q, want %q", body, snapshot)
	}
}

func TestBackupRefusesASpecItCannotTrust(t *testing.T) {
	t.Parallel()
	_, storage, httpClient := newObjectStore(t)
	tests := []struct {
		name string
		bend func(*model.BackupSpec)
	}{
		{name: "unknown engine", bend: func(s *model.BackupSpec) { s.Engine = "cassandra" }},
		{name: "container with a space", bend: func(s *model.BackupSpec) { s.Container = "a container" }},
		{name: "container as a flag", bend: func(s *model.BackupSpec) { s.Container = "--rm" }},
		{name: "database name with a hyphen", bend: func(s *model.BackupSpec) { s.Name = "or-ders" }},
		{name: "version as a flag", bend: func(s *model.BackupSpec) { s.Version = "-latest" }},
		{name: "id with a slash", bend: func(s *model.BackupSpec) { s.DatabaseID = "../etc" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := testSpec(model.EnginePostgreSQL, storage)
			tc.bend(&spec)
			runner := &fakeRunner{}
			if _, err := newTestBackuper(t, runner, httpClient).Backup(context.Background(), spec); err == nil {
				t.Fatal("Backup accepted a spec it should have refused")
			}
			if calls := runner.invocations(); len(calls) > 0 {
				t.Errorf("something ran before the spec was refused: %v", calls)
			}
		})
	}
}

func TestBackupReportsWhatTheObjectStoreSaid(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
	}))
	t.Cleanup(server.Close)

	storage := model.BackupStorage{Endpoint: server.URL, Bucket: "dumps", PathStyle: true}
	runner := &fakeRunner{respond: func(_ string, _ []string) (string, string, error) { return "dump", "", nil }}
	res, err := newTestBackuper(t, runner, server.Client()).Backup(context.Background(), testSpec(model.EnginePostgreSQL, storage))
	if err == nil {
		t.Fatal("Backup answered no error for a 403")
	}
	if !strings.Contains(res.Log, "AccessDenied") {
		t.Errorf("the log does not say what the object store said:\n%s", res.Log)
	}
}

// gzipped is a dump as the object store holds one.
func gzipped(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := io.WriteString(gz, body); err != nil {
		t.Fatalf("compress: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("compress: %v", err)
	}
	return buf.Bytes()
}

func mustContain(t *testing.T, calls []string, want string) {
	t.Helper()
	if indexOfContaining(calls, want) < 0 {
		t.Errorf("no call contains %q; ran:\n%s", want, strings.Join(calls, "\n"))
	}
}

func indexOfContaining(calls []string, want string) int {
	for i, c := range calls {
		if strings.Contains(c, want) {
			return i
		}
	}
	return -1
}

func lastIndexOfContaining(calls []string, want string) int {
	for i := len(calls) - 1; i >= 0; i-- {
		if strings.Contains(calls[i], want) {
			return i
		}
	}
	return -1
}
