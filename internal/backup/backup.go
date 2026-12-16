// Package backup is the agent's side of a managed database's backups: it
// dumps one running container to S3-compatible storage, and restores a dump
// back -- into a scratch container first, always, so that "the backup is
// good" is something that has been observed rather than assumed.
//
// It is not a collector. internal/collect reads what a host already is; this
// changes it, which is why it lives beside that package as internal/deploy
// does. Like both of them it reaches the outside world through seams it is
// given -- a [Runner], an *http.Client and a spool directory -- so a test
// drives the whole thing with a fake and no Docker, no dump and no network.
//
// Every argument reaches the Runner as a value of its own. Nothing here is
// ever assembled into a shell string, and an engine, a container name, a
// database name or an image tag that does not match its pattern is refused
// before anything runs.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// Runner runs a program on this host with its streams wired up: standard
// input from in, standard output to out, and standard error returned. Either
// stream may be nil, which discards it.
//
// It is a wider seam than collect.Runner's combined output on purpose: a dump
// is gigabytes on standard output that must never be held in memory, and the
// two streams have to stay apart so a warning on standard error is not
// spliced into the middle of a dump. collect.ExecRunner satisfies both.
type Runner interface {
	RunStream(ctx context.Context, in io.Reader, out io.Writer, name string, args ...string) ([]byte, error)
}

// DefaultRoot is where a dump is spooled on its way to and from the object
// store. Beside the deploy root rather than in /tmp, which on many hosts is a
// tmpfs sized for something much smaller than a database.
const DefaultRoot = "/var/lib/machinator/backups"

// The scratch container's own bounds. A restore is verified by starting the
// engine fresh and waiting for it to answer; an engine that never does is a
// failed verification and not a command that hangs until its timeout.
const (
	readyAttempts = 60
	readyPause    = 2 * time.Second
)

// ErrNotVerified is the one failure a caller acts on differently: the copy
// restored into the scratch container did not come back. Everything else --
// a refused spec, a program that failed, an object store that said no -- is
// in the log and named by the error it came with.
var ErrNotVerified = errors.New("the restored copy did not answer")

// Backuper dumps and restores managed databases on this host.
type Backuper struct {
	run    Runner
	client *Client
	root   string
	pause  time.Duration
	tries  int
}

// New returns a Backuper that runs docker through r, reaches the object store
// over h, and spools dumps under root. An empty root means [DefaultRoot]; a
// nil h means a client with a timeout long enough for an upload. It removes
// the env-file directories a killed run left under root.
func New(r Runner, h *http.Client, root string) *Backuper {
	if root == "" {
		root = DefaultRoot
	}
	clearEnvFiles(root)
	return &Backuper{run: r, client: NewClient(h, nil), root: root, pause: readyPause, tries: readyAttempts}
}

// Result is what a backup or a restore leaves behind: the log of every step,
// and, for a backup, how many bytes were written to the object store.
type Result struct {
	Log       string
	SizeBytes int64
}

// Backup dumps the database the spec names and writes it, gzip-compressed, to
// the object store under the key the spec carries. The error names the step
// that failed; Result.Log carries every step's output either way.
//
// It waits for the container to answer first rather than dumping it on
// faith: `databases.status` moves to running the moment the container
// starts, which for a database created moments ago can be before the engine
// inside has finished its own startup -- the container is up long before
// PostgreSQL, MySQL or Redis is.
func (b *Backuper) Backup(ctx context.Context, spec model.BackupSpec) (Result, error) {
	log := &runLog{}
	if err := validate(spec); err != nil {
		return Result{Log: log.String()}, err
	}
	if err := b.waitReady(ctx, log, spec, spec.Container); err != nil {
		return Result{Log: log.String()}, err
	}
	dir, cleanup, err := b.spool()
	if err != nil {
		return Result{Log: log.String()}, err
	}
	defer cleanup()

	path := filepath.Join(dir, "dump.gz")
	file, err := os.Create(path)
	if err != nil {
		return Result{Log: log.String()}, fmt.Errorf("backup: create %s: %w", path, err)
	}
	defer file.Close()

	// The hash is of the compressed bytes, taken as they are written: the
	// signature needs it before the upload starts, and reading the spooled
	// file a second time to get it would double the work for nothing.
	hasher := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(file, hasher))
	if err := b.stepEnv(ctx, log, spec.Engine, nil, gz, clientEnv(spec), func(envFile string) (string, []string) {
		return dumpCommand(spec, spec.Container, envFile)
	}); err != nil {
		return Result{Log: log.String()}, err
	}
	if err := gz.Close(); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("backup: compress dump: %w", err)
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return Result{Log: log.String()}, fmt.Errorf("backup: size of %s: %w", path, err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("backup: rewind %s: %w", path, err)
	}
	log.note(fmt.Sprintf("compressed dump is %d bytes", size))

	if err := b.client.Put(ctx, spec.Storage, spec.Key, file, size, hex.EncodeToString(hasher.Sum(nil))); err != nil {
		log.note(err.Error())
		return Result{Log: log.String()}, err
	}
	log.note("wrote " + spec.Key)
	return Result{Log: log.String(), SizeBytes: size}, nil
}

// Restore fetches the dump the spec names, restores it into a scratch
// container of the same engine and version, and asks that copy whether it
// answers. Only if the spec's Verify is false does it then restore into the
// database itself -- so the real restore is one that has already been shown
// to work, and a verification is the same run stopped one step earlier.
//
// The scratch container is removed either way, including after a failure:
// what it was for is the answer, not the container.
func (b *Backuper) Restore(ctx context.Context, spec model.BackupSpec) (Result, error) {
	log := &runLog{}
	if err := validate(spec); err != nil {
		return Result{Log: log.String()}, err
	}
	dir, cleanup, err := b.spool()
	if err != nil {
		return Result{Log: log.String()}, err
	}
	defer cleanup()

	path, err := b.fetch(ctx, log, spec, dir)
	if err != nil {
		return Result{Log: log.String()}, err
	}

	// One scratch container per database rather than one per run, so a
	// container a killed run left behind is found and removed by the next
	// one instead of accumulating.
	scratch := model.VerifyContainer(spec.DatabaseID)
	// A scratch container left behind by a run that was killed would hold the
	// name; removing it first is what makes a verification repeatable.
	_ = b.step(ctx, log, nil, nil, "docker", "rm", "--force", scratch)
	defer func() {
		// WithoutCancel: the container is removed even when the command that
		// created it has just run out of time, which is precisely when one
		// would otherwise be left behind.
		if err := b.step(context.WithoutCancel(ctx), log, nil, nil, "docker", "rm", "--force", scratch); err != nil {
			log.note("the scratch container could not be removed: " + err.Error())
		}
	}()
	if err := b.start(ctx, log, spec, scratch, path); err != nil {
		return Result{Log: log.String()}, err
	}
	if err := b.restoreInto(ctx, log, spec, scratch, path); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("%w: %v", ErrNotVerified, err)
	}
	if err := b.check(ctx, log, spec, scratch); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("%w: %v", ErrNotVerified, err)
	}
	log.note("the restored copy answered")
	if spec.Verify {
		return Result{Log: log.String()}, nil
	}

	log.note("restoring into " + spec.Container)
	if err := b.restoreInto(ctx, log, spec, spec.Container, path); err != nil {
		return Result{Log: log.String()}, err
	}
	if err := b.check(ctx, log, spec, spec.Container); err != nil {
		return Result{Log: log.String()}, err
	}
	return Result{Log: log.String()}, nil
}

// fetch downloads the object and decompresses it, returning the path of the
// plain dump. It is written to disk rather than held in memory because it is
// read twice -- once into the scratch container, once into the real one.
func (b *Backuper) fetch(ctx context.Context, log *runLog, spec model.BackupSpec, dir string) (string, error) {
	body, err := b.client.Get(ctx, spec.Storage, spec.Key)
	if err != nil {
		log.note(err.Error())
		return "", err
	}
	defer body.Close()

	gz, err := gzip.NewReader(body)
	if err != nil {
		return "", fmt.Errorf("backup: read %s: %w", spec.Key, err)
	}
	defer gz.Close()

	path := filepath.Join(dir, "dump")
	file, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("backup: create %s: %w", path, err)
	}
	defer file.Close()
	size, err := io.Copy(file, gz)
	if err != nil {
		return "", fmt.Errorf("backup: read %s: %w", spec.Key, err)
	}
	log.note(fmt.Sprintf("fetched %s, %d bytes uncompressed", spec.Key, size))
	return path, nil
}

// start brings up the scratch container and waits for the engine in it to
// answer. Redis is the one engine whose data is in place before it starts:
// its dump is the file it loads, so it is created, filled and only then
// started.
func (b *Backuper) start(ctx context.Context, log *runLog, spec model.BackupSpec, scratch, dump string) error {
	if err := b.stepEnv(ctx, log, spec.Engine, nil, nil, scratchEnv(spec), func(envFile string) (string, []string) {
		return createCommand(spec, scratch, envFile)
	}); err != nil {
		return err
	}
	if spec.Engine == model.EngineRedis {
		if err := b.copyRDB(ctx, log, scratch, dump); err != nil {
			return err
		}
		if err := b.step(ctx, log, nil, nil, "docker", "start", scratch); err != nil {
			return err
		}
	}
	return b.waitReady(ctx, log, spec, scratch)
}

// waitReady polls the engine until it answers twice in a row, or gives up and says so. Once is not enough for
// PostgreSQL: its image starts a temporary server for its init scripts and tears it down before the real one comes up,
// and that server answers pg_isready, so a restore that began then would run against a server on its way out. A second
// consecutive success tells the two apart.
func (b *Backuper) waitReady(ctx context.Context, log *runLog, spec model.BackupSpec, container string) error {
	var last error
	consecutive := 0
	for range b.tries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if last = b.quiet(ctx, spec.Engine, readyEnv(spec), func(envFile string) (string, []string) {
			return readyCommand(spec, container, envFile)
		}); last == nil {
			consecutive++
			if consecutive >= 2 {
				log.note(container + " is ready")
				return nil
			}
		} else {
			consecutive = 0
		}
		if !sleep(ctx, b.pause) {
			return ctx.Err()
		}
	}
	if name, args := readyCommand(spec, container, ""); name != "" {
		log.command(name, args)
	}
	return fmt.Errorf("%s never became ready: %w", container, last)
}

// restoreInto feeds the dump to one container.
func (b *Backuper) restoreInto(ctx context.Context, log *runLog, spec model.BackupSpec, container, dump string) error {
	if spec.Engine == model.EngineRedis {
		// Redis is restored by putting its own file back and reloading it:
		// an RDB is a snapshot, not a stream of commands anything could
		// replay. Persistence is switched off first so that the shutdown the
		// restart begins with does not write the old data back over it.
		if err := b.stepEnv(ctx, log, spec.Engine, nil, nil, clientEnv(spec), func(envFile string) (string, []string) {
			return saveOffCommand(spec, container, envFile)
		}); err != nil {
			return err
		}
		if err := b.copyRDB(ctx, log, container, dump); err != nil {
			return err
		}
		return b.step(ctx, log, nil, nil, "docker", "restart", container)
	}
	file, err := os.Open(dump)
	if err != nil {
		return fmt.Errorf("backup: open %s: %w", dump, err)
	}
	defer file.Close()
	return b.stepEnv(ctx, log, spec.Engine, file, nil, clientEnv(spec), func(envFile string) (string, []string) {
		return restoreCommand(spec, container, envFile)
	})
}

// check asks a restored copy whether it holds anything: the engine's own
// "are you up", and then a query only a database that actually opened its
// files can answer.
func (b *Backuper) check(ctx context.Context, log *runLog, spec model.BackupSpec, container string) error {
	if err := b.waitReady(ctx, log, spec, container); err != nil {
		return err
	}
	return b.stepEnv(ctx, log, spec.Engine, nil, nil, clientEnv(spec), func(envFile string) (string, []string) {
		return checkCommand(spec, container, envFile)
	})
}

// Save has the Redis server in the spec's container write its snapshot to its volume and answer that it did, so
// that a container recreated from the same volume starts with everything written before the answer.
func (b *Backuper) Save(ctx context.Context, spec model.BackupSpec) (Result, error) {
	log := &runLog{}
	if err := validate(spec); err != nil {
		return Result{Log: log.String()}, err
	}
	if spec.Engine != model.EngineRedis {
		return Result{Log: log.String()}, fmt.Errorf("backup: a snapshot is saved by Redis only, not %s", spec.Engine)
	}
	var reply strings.Builder
	if err := b.stepEnv(ctx, log, spec.Engine, nil, &reply, clientEnv(spec), func(envFile string) (string, []string) {
		return saveCommand(spec, spec.Container, envFile)
	}); err != nil {
		return Result{Log: log.String()}, err
	}
	log.output(reply.String())
	if strings.TrimSpace(reply.String()) != "OK" {
		return Result{Log: log.String()}, fmt.Errorf("backup: redis did not answer OK to SAVE")
	}
	return Result{Log: log.String()}, nil
}

// copyRDB puts a Redis dump into a container's data directory. `docker cp`
// reads a tar archive from standard input, which is why one is built here
// rather than a file being written into the container some other way.
func (b *Backuper) copyRDB(ctx context.Context, log *runLog, container, dump string) error {
	info, err := os.Stat(dump)
	if err != nil {
		return fmt.Errorf("backup: stat %s: %w", dump, err)
	}
	file, err := os.Open(dump)
	if err != nil {
		return fmt.Errorf("backup: open %s: %w", dump, err)
	}
	defer file.Close()

	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{Name: model.RedisDumpFile, Mode: 0o644, Size: info.Size()})
		if err == nil {
			_, err = io.Copy(tw, file)
		}
		if err == nil {
			err = tw.Close()
		}
		// The reader is `docker cp`; closing with the error is what makes it
		// fail rather than accept a truncated archive.
		_ = pw.CloseWithError(err)
	}()
	return b.step(ctx, log, pr, nil, "docker", "cp", "-", container+":"+model.EngineRedis.DataDir())
}

// spool makes the directory one run's dump lives in and the function that
// removes it. A dump is a copy of the whole database and is deleted whether
// the run worked or not.
func (b *Backuper) spool() (string, func(), error) {
	if err := os.MkdirAll(b.root, 0o700); err != nil {
		return "", nil, fmt.Errorf("backup: create %s: %w", b.root, err)
	}
	dir, err := os.MkdirTemp(b.root, "run-")
	if err != nil {
		return "", nil, fmt.Errorf("backup: create a spool directory under %s: %w", b.root, err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// step runs one program, records the invocation and whatever it wrote to
// standard error, and returns the error naming the step.
func (b *Backuper) step(ctx context.Context, log *runLog, in io.Reader, out io.Writer, name string, args ...string) error {
	log.command(name, args)
	stderr, err := b.run.RunStream(ctx, in, out, name, args...)
	log.output(string(stderr))
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(redact(args), " "), err)
	}
	return nil
}

// stepEnv is step for a command that needs an env-file: build is given the file's path, and the file is gone when
// the command has returned.
func (b *Backuper) stepEnv(ctx context.Context, log *runLog, engine model.DatabaseEngine, in io.Reader,
	out io.Writer, env []string, build func(envFile string) (string, []string)) error {
	return b.withEnvFile(env, func(envFile string) error {
		name, args := build(envFile)
		if name == "" {
			return noCommand(engine)
		}
		return b.step(ctx, log, in, out, name, args...)
	})
}

// quiet is step without the log, for the readiness poll: sixty failed probes
// of a container that is still starting are noise, and the one worth keeping
// is written by whoever gives up.
func (b *Backuper) quiet(ctx context.Context, engine model.DatabaseEngine, env []string,
	build func(envFile string) (string, []string)) error {
	return b.withEnvFile(env, func(envFile string) error {
		name, args := build(envFile)
		if name == "" {
			return noCommand(engine)
		}
		_, err := b.run.RunStream(ctx, nil, nil, name, args...)
		return err
	})
}

// noCommand is the failure of a builder that has no program for an engine: nothing runs.
func noCommand(engine model.DatabaseEngine) error {
	return fmt.Errorf("backup: no command for engine %s", engine)
}

// sleep waits for d or until ctx is done, reporting whether it was the wait
// that finished.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// validate refuses a spec before a single program runs. Nothing here is
// sanitised: a container, a database name, an engine or a version that is not
// what it claims to be is the command being wrong, not something to correct.
func validate(spec model.BackupSpec) error {
	if !spec.Engine.Valid() {
		return fmt.Errorf("backup: %q is not a database engine", spec.Engine)
	}
	if !model.ValidName(spec.Container) {
		return fmt.Errorf("backup: %q is not a container name", spec.Container)
	}
	if !model.ValidDatabaseName(spec.Name) {
		return fmt.Errorf("backup: %q is not a database name", spec.Name)
	}
	if spec.Version != "" && !model.ValidDatabaseVersion(spec.Version) {
		return fmt.Errorf("backup: %q is not an image tag", spec.Version)
	}
	if !model.ValidName(spec.DatabaseID) {
		return fmt.Errorf("backup: %q is not a database id", spec.DatabaseID)
	}
	if strings.ContainsAny(spec.Password, "\n\r") {
		return fmt.Errorf("backup: the password holds a line break, which an environment file cannot carry")
	}
	if spec.Engine == model.EngineRedis && !model.ValidRedisPassword(spec.Password) {
		return fmt.Errorf("backup: the password holds a quote or a backslash, which Redis's configuration cannot carry")
	}
	return nil
}

// runLog is a backup's output: every command in the order it ran, and what
// it printed. It is what the dashboard shows and what the API returns, so it
// is assembled for a person to read and parsed by nothing.
type runLog struct {
	b strings.Builder
}

// command records an invocation as the line an operator would have typed.
func (l *runLog) command(name string, args []string) {
	l.b.WriteString("$ " + name + " " + strings.Join(redact(args), " ") + "\n")
}

// output records what a command printed, ending it with a newline if it did
// not.
func (l *runLog) output(out string) {
	if out == "" {
		return
	}
	l.b.WriteString(out)
	if !strings.HasSuffix(out, "\n") {
		l.b.WriteByte('\n')
	}
}

// note records something the executor did itself rather than something it
// ran.
func (l *runLog) note(s string) {
	l.b.WriteString("# " + s + "\n")
}

func (l *runLog) String() string { return l.b.String() }

// redact hides the value after the flags a password reaches an engine
// through: -e NAME=value keeps its name, -a and --requirepass keep nothing.
// This log is served by the hub to whoever can read a backup, and a database
// password in it would be a second copy of the secret in clear.
func redact(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out)-1; i++ {
		switch out[i] {
		case "-e", "--env":
			if name, _, ok := strings.Cut(out[i+1], "="); ok {
				out[i+1] = name + "=<redacted>"
			}
			i++
		case "-a", "--requirepass":
			out[i+1] = "<redacted>"
			i++
		}
	}
	return out
}
