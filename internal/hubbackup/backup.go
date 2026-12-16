package hubbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/backup"
)

const stampLayout = "20060102T150405Z"

// Commands is what the three hub commands run with: the validated settings and everything they reach the world
// through, so a test drives them with a recording runner, an httptest object store and a fixed clock.
type Commands struct {
	Config  Config
	Runner  backup.Runner
	Client  *backup.Client
	Now     func() time.Time
	Version string    // the binary's version, as written into a key
	Random  io.Reader // the source of salts
	Stdout  io.Writer
	Stderr  io.Writer

	comparePass []byte // a test's seam: the passphrase the compare of a file decrypts with
}

// session is one run: the passphrase read once, and the spool files this run created, which are the only ones it
// removes.
type session struct {
	*Commands
	pass    []byte
	created []string
}

func (c *Commands) begin() (*session, error) {
	if err := c.Config.Validate(); err != nil {
		return nil, err
	}
	pass, err := c.Config.Passphrase()
	if err != nil {
		return nil, err
	}
	return &session{Commands: c, pass: pass}, nil
}

func (s *session) cleanup() {
	for _, p := range s.created {
		_ = os.Remove(p)
	}
}

// create makes one spool file exclusively, so a second run in the same second fails on its name instead of
// overwriting the first's.
func (s *session) create(name string) (*os.File, string, error) {
	if err := os.MkdirAll(s.Config.Dir, 0o700); err != nil {
		return nil, "", fmt.Errorf("create the spool directory: %w", err)
	}
	path := filepath.Join(s.Config.Dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("create the spool file: %w", err)
	}
	s.created = append(s.created, path)
	return f, path, nil
}

// run starts one program through the runner and wraps a failure with what it said on standard error.
func (c *Commands) run(ctx context.Context, in io.Reader, out io.Writer, argv []string) error {
	stderr, err := c.Runner.RunStream(ctx, in, out, argv[0], argv[1:]...)
	if err != nil {
		name := argv[0]
		if n := len(c.Config.prefixArgv()); n < len(argv) && name != argv[n] && !isTool(name) {
			name = argv[n]
		}
		return fmt.Errorf("%s failed: %w%s", name, err, tail(stderr))
	}
	return nil
}

// isTool reports whether a program is one of PostgreSQL's own, which is what an error should name.
func isTool(name string) bool { return strings.HasPrefix(name, "pg_") }

func tail(stderr []byte) string {
	s := strings.TrimSpace(string(stderr))
	if len(s) > 1024 {
		s = s[len(s)-1024:]
	}
	if s == "" {
		return ""
	}
	return ": " + s
}

var unsafeVersion = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// keyBase is `<prefix>hub-<stamp>-<version>`, which every object of one run shares.
func (c *Commands) keyBase(stamp time.Time) string {
	v := unsafeVersion.ReplaceAllString(c.Version, "_")
	if v == "" {
		v = "unknown"
	}
	return c.Config.Prefix + "hub-" + stamp.UTC().Format(stampLayout) + "-" + v
}

// spoolName is the key's last element with .part, which is where a run spools it.
func spoolName(key string) string { return key[strings.LastIndex(key, "/")+1:] + ".part" }

// staged is an encrypted object waiting in the spool.
type staged struct {
	key, path string
	size      int64
	sum       string
}

// stage encrypts what write produces into a new spool file, sizing and hashing the ciphertext as it goes.
func (s *session) stage(key string, write func(w io.Writer) error) (staged, error) {
	f, path, err := s.create(spoolName(key))
	if err != nil {
		return staged{}, err
	}
	defer f.Close()
	h := sha256.New()
	var n int64
	counted := countingWriter{n: &n}
	enc, err := NewEncrypter(io.MultiWriter(f, h, counted), s.pass, s.Random)
	if err != nil {
		return staged{}, err
	}
	if err := write(enc); err != nil {
		return staged{}, err
	}
	if err := enc.Close(); err != nil {
		return staged{}, fmt.Errorf("write the spool file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return staged{}, fmt.Errorf("write the spool file: %w", err)
	}
	return staged{key: key, path: path, size: n, sum: hex.EncodeToString(h.Sum(nil))}, nil
}

type countingWriter struct{ n *int64 }

func (w countingWriter) Write(p []byte) (int, error) {
	*w.n += int64(len(p))
	return len(p), nil
}

// open opens a staged object for an upload.
func (st staged) open() (*os.File, error) { return os.Open(st.path) }

// plainTo decrypts a staged object into w with pass.
func (st staged) plainTo(w io.Writer, pass []byte) error {
	f, err := st.open()
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, NewDecrypter(f, pass))
	return err
}

// stageFile reads one named file, encrypts it, decrypts the result and compares it with what was read.
func (s *session) stageFile(key, path string) (staged, error) {
	f, err := os.Open(path)
	if err != nil {
		return staged{}, fmt.Errorf("%s: %s: %w", VarFiles, path, errors.Unwrap(err))
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return staged{}, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxFileSize {
		return staged{}, fmt.Errorf("%s is larger than %d bytes", path, maxFileSize)
	}
	st, err := s.stage(key, func(w io.Writer) error { _, err := w.Write(data); return err })
	if err != nil {
		return staged{}, err
	}
	pass := s.pass
	if s.comparePass != nil {
		pass = s.comparePass
	}
	var back bytes.Buffer
	if err := st.plainTo(&back, pass); err != nil || !bytes.Equal(back.Bytes(), data) {
		return staged{}, fmt.Errorf("the encrypted copy of %s does not decrypt to the file", path)
	}
	return st, nil
}

func (s *session) upload(ctx context.Context, st staged) error {
	f, err := st.open()
	if err != nil {
		return err
	}
	defer f.Close()
	return s.Client.Put(ctx, s.Config.Storage(), st.key, f, st.size, st.sum)
}

// Backup dumps the hub's database, encrypts and checks it, uploads it with the named files and prunes old
// objects. A run that fails leaves nothing it created in the spool.
func (c *Commands) Backup(ctx context.Context) error {
	s, err := c.begin()
	if err != nil {
		return err
	}
	defer s.cleanup()

	now := c.Now()
	base := c.keyBase(now)

	var files []staged
	for _, p := range c.Config.FileList() {
		st, err := s.stageFile(base+".file-"+filepath.Base(p)+".enc", p)
		if err != nil {
			return err
		}
		files = append(files, st)
	}

	dump, err := s.stage(base+".dump.enc", func(w io.Writer) error { return c.run(ctx, nil, w, c.Config.DumpArgv()) })
	if err != nil {
		return err
	}
	if err := s.check(ctx, dump); err != nil {
		return err
	}

	if err := s.upload(ctx, dump); err != nil {
		return err
	}
	written := map[string]bool{dump.key: true}
	for _, st := range files {
		written[st.key] = true
		if err := s.upload(ctx, st); err != nil {
			return err
		}
	}
	if err := s.prune(ctx, now, written); err != nil {
		return err
	}
	fmt.Fprintf(c.Stdout, "hub backup: %s (%d bytes) uploaded\n", dump.key, dump.size)
	return nil
}

// check decrypts the spooled dump into the source's listing command, and then reads what that left unread, so the
// padding is checked even by a runner that stops early.
func (s *session) check(ctx context.Context, st staged) error {
	f, err := st.open()
	if err != nil {
		return err
	}
	defer f.Close()
	dec := &trackedReader{r: NewDecrypter(f, s.pass)}
	if err := s.run(ctx, dec, nil, s.Config.CheckArgv()); err != nil {
		return fmt.Errorf("the dump does not list: %w", err)
	}
	if _, err := io.Copy(io.Discard, dec); err != nil {
		return fmt.Errorf("the dump does not decrypt: %w", err)
	}
	if dec.err != nil {
		return fmt.Errorf("the dump does not decrypt: %w", dec.err)
	}
	return nil
}

// trackedReader remembers the first error that is not the end of the input.
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && t.err == nil {
		t.err = err
	}
	return n, err
}

// prune deletes this capability's own objects whose stamp is past the keep window, and never one this run wrote.
func (s *session) prune(ctx context.Context, now time.Time, written map[string]bool) error {
	objects, err := s.Client.List(ctx, s.Config.Storage(), s.Config.Prefix)
	if err != nil {
		return fmt.Errorf("list %s: %w", s.Config.Prefix, err)
	}
	own := ownKey(s.Config.Prefix)
	cutoff := now.Add(-s.Config.KeepFor())
	for _, o := range objects {
		m := own.FindStringSubmatch(o.Key)
		if m == nil || written[o.Key] {
			continue
		}
		stamp, err := time.Parse(stampLayout, m[1])
		if err != nil || !stamp.Before(cutoff) {
			continue
		}
		if err := s.Client.Delete(ctx, s.Config.Storage(), o.Key); err != nil {
			fmt.Fprintf(s.Stderr, "hub backup: could not prune %s: %v\n", o.Key, err)
		}
	}
	return nil
}

// ownKey matches every object this capability writes under a prefix, and captures its stamp.
func ownKey(prefix string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `hub-([0-9]{8}T[0-9]{6}Z)-[A-Za-z0-9._-]+\.enc$`)
}
