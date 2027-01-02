package hubbackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/backup"
	"github.com/blagojsk/machinator/v2/internal/collect"
)

// docker runs one docker command, feeding stdin, and returns its standard output.
func docker(t *testing.T, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args[:min(len(args), 3)], " "), err, errb.String())
	}
	return out.String()
}

// TestAgainstARealDatabase runs the three operations through collect.ExecRunner against a real PostgreSQL holding
// two organizations' rows under forced row-level security, and checks the bytes with openssl and pg_restore alone.
func TestAgainstARealDatabase(t *testing.T) {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	container := "machinator-hubbackup-test-" + hex.EncodeToString(raw)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", container).Run() })
	docker(t, nil, "run", "-d", "--name", container, "--tmpfs", "/var/lib/postgresql",
		"-e", "POSTGRES_USER=machinator", "-e", "POSTGRES_PASSWORD=test", "postgres:19")
	for i := 0; ; i++ {
		probe := exec.Command("docker", "exec", container, "psql", "-U", "machinator", "-d", "machinator", "-c", "select 1")
		if probe.Run() == nil {
			break
		}
		if i > 120 {
			t.Fatal("the database never answered")
		}
		time.Sleep(500 * time.Millisecond)
	}
	psql := func(db, sql string) string {
		return docker(t, nil, "exec", container, "psql", "-U", "machinator", "-d", db, "-X", "-q", "-At", "-c", sql)
	}
	psql("machinator", `
		CREATE ROLE hub_owner LOGIN NOSUPERUSER NOBYPASSRLS;
		CREATE TABLE notes (org text NOT NULL, body text NOT NULL);
		ALTER TABLE notes OWNER TO hub_owner;
		ALTER TABLE notes ENABLE ROW LEVEL SECURITY;
		ALTER TABLE notes FORCE ROW LEVEL SECURITY;
		CREATE POLICY by_org ON notes USING (org = current_setting('app.org', true));
		INSERT INTO notes VALUES ('org-a', 'one'), ('org-a', 'two'), ('org-b', 'three');`)

	store := newFakeStore(t)
	cfg := validConfig(t)
	cfg.S3Endpoint, cfg.S3PathStyle, cfg.DatabaseUser = store.server.URL, "1", "machinator"
	cfg.execPrefixTests = []string{"docker", "exec", "-i", container}
	var out, errw bytes.Buffer
	cmds := &Commands{
		Config: cfg, Runner: collect.ExecRunner{}, Client: backup.NewClient(store.server.Client(), nil),
		Now:     func() time.Time { return testClock },
		Version: "v1.9.0", Random: rand.Reader, Stdout: &out, Stderr: &errw,
	}
	ctx := context.Background()

	if err := cmds.Backup(ctx); err != nil {
		t.Fatalf("Backup: %v\n%s", err, errw.String())
	}
	keys := store.keys()
	if len(keys) != 1 {
		t.Fatalf("the bucket holds %v", keys)
	}

	t.Run("openssl and pg_restore alone read the upload", func(t *testing.T) {
		keyPath := cfg.KeyFile
		docker(t, nil, "cp", keyPath, container+":/tmp/key")
		plain := docker(t, store.objects[keys[0]], "exec", "-i", container,
			"openssl", "enc", "-d", "-aes-256-cbc", "-pbkdf2", "-iter", "200000", "-pass", "file:/tmp/key")
		list := docker(t, []byte(plain), "exec", "-i", container, "pg_restore", "--list")
		if !strings.Contains(list, "TABLE DATA") || !strings.Contains(list, "notes") {
			t.Errorf("the listing does not name the table:\n%s", list)
		}
	})

	t.Run("a restore holds both organizations' rows", func(t *testing.T) {
		var dump bytes.Buffer
		if err := cmds.Restore(ctx, "", "", &dump); err != nil {
			t.Fatal(err)
		}
		psql("machinator", "CREATE DATABASE restored")
		docker(t, dump.Bytes(), "exec", "-i", container, "pg_restore", "-U", "machinator",
			"--no-owner", "--no-privileges", "-d", "restored")
		got := psql("restored", "SELECT org || ':' || count(*) FROM notes GROUP BY org ORDER BY org")
		if got != "org-a:2\norg-b:1\n" {
			t.Errorf("the restored rows are %q", got)
		}
	})

	t.Run("the drill prints its line and leaves no scratch database", func(t *testing.T) {
		out.Reset()
		if err := cmds.Drill(ctx); err != nil {
			t.Fatalf("Drill: %v", err)
		}
		if !strings.HasPrefix(out.String(), "hub restore-drill: "+keys[0]+" restored with ") {
			t.Errorf("stdout = %q", out.String())
		}
		if got := psql("machinator", "SELECT count(*) FROM pg_database WHERE datname = 'machinator_drill'"); got != "0\n" {
			t.Errorf("machinator_drill exists: %q", got)
		}
	})

	t.Run("a dump as the bound owner role fails and uploads nothing", func(t *testing.T) {
		bound := *cmds
		bound.Config.DatabaseUser = "hub_owner"
		bound.Now = func() time.Time { return testClock.Add(time.Hour) }
		bound.Stdout, bound.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
		if err := bound.Backup(ctx); err == nil {
			t.Fatal("a dump as a role row-level security binds succeeded")
		}
		if got := store.keys(); len(got) != 1 {
			t.Errorf("the bucket holds %v", got)
		}
		if names := (&harness{Commands: &bound}).spoolEntries(t); len(names) != 0 {
			t.Errorf("the spool holds %v", names)
		}
	})
}
