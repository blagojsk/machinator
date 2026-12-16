package cli

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func TestSecretsRotateWrapped(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")
	ctx := context.Background()

	t.Run("a wrapped hub rotates from the command and records it as cli", func(t *testing.T) {
		dsn, path := wrappedDatabase(t)
		if code, _, stderr := runCLI(t, "var", "set", "A=sealed", "--secrets-key-file", path,
			"--database-url", dsn); code != exitOK {
			t.Fatalf("var set: %s", stderr)
		}
		code, stdout, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("secrets rotate exit %d: %s", code, stderr)
		}
		for _, want := range []string{"started data key generation 2", "VARIABLES", "HOOK_SECRETS", "second factors",
			"the previous key is retired 24 hours after the last row moved"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout lacks %q:\n%s", want, stdout)
			}
		}
		keyText, _ := readSecretsKeyFile(path, nil)
		if strings.Contains(stdout+stderr, base64.StdEncoding.EncodeToString(keyText)) {
			t.Error("the output holds the key")
		}
		st := openWrapped(t, dsn, mustKey(t, path))
		events, err := st.Org(store.DefaultOrgID).Events(ctx, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, e := range events {
			if e.Subject == "secrets key" && e.Actor == "cli" && strings.Contains(e.Message, "generation 2") {
				found = true
			}
		}
		if !found {
			t.Errorf("no action event from cli naming generation 2: %+v", events)
		}
		if code, out, stderr := runCLI(t, "var", "list", "--secrets-key-file", path, "--database-url", dsn); code != exitOK ||
			!strings.Contains(out, "A") {
			t.Errorf("var list after the rotation: %d %s %s", code, out, stderr)
		}
	})

	t.Run("each form is refused in the other mode", func(t *testing.T) {
		dsn, path := wrappedDatabase(t)
		code, _, stderr := runCLI(t, "secrets", "rotate", "--new-key", randomKey(t), "--secrets-key-file", path,
			"--database-url", dsn)
		if code != exitUsage || !strings.Contains(stderr, "this hub keeps its data keys in the database; "+
			"run secrets rotate without --new-key, or replace the key file") {
			t.Errorf("--new-key on a wrapped hub: %d %s", code, stderr)
		}
		direct := storetest.DSN(t)
		code, _, stderr = runCLI(t, "secrets", "rotate", "--secrets-key", randomKey(t), "--database-url", direct)
		if code != exitUsage || !strings.Contains(stderr, "--new-key is required") {
			t.Errorf("no --new-key on a direct hub: %d %s", code, stderr)
		}
	})

	t.Run("the variable in the environment is refused on a wrapped hub", func(t *testing.T) {
		dsn, path := wrappedDatabase(t)
		t.Setenv("MACHINATOR_SECRETS_KEY", randomKey(t))
		code, _, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--database-url", dsn)
		if code != exitUsage || !strings.Contains(stderr, "remove MACHINATOR_SECRETS_KEY from the environment "+
			"before rotating") {
			t.Errorf("rotate with the variable set: %d %s", code, stderr)
		}
	})

	t.Run("a rotation already running is a failure", func(t *testing.T) {
		dsn, path := wrappedDatabase(t)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(5566804604971733793)`); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--database-url", dsn)
		if code == exitOK || !strings.Contains(stderr, "a rotation is already running") {
			t.Errorf("rotate under a held lock: %d %s", code, stderr)
		}
	})

	t.Run("a direct hub rotates with its key in a file", func(t *testing.T) {
		dsn := storetest.DSN(t)
		path := keyFile(t, randomKey(t), 0o600)
		if code, _, stderr := runCLI(t, "var", "set", "A=b", "--secrets-key-file", path, "--database-url", dsn); code != exitOK {
			t.Fatalf("var set: %s", stderr)
		}
		next := randomKey(t)
		code, stdout, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--new-key", next,
			"--database-url", dsn)
		if code != exitOK || !strings.Contains(stdout, "re-encrypted 1 variables") {
			t.Fatalf("direct rotate: %d %s %s", code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, next) {
			t.Error("the output holds the new key")
		}
	})
}

func TestSecretsStatus(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")

	t.Run("a direct hub", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "secrets", "status", "--database-url", storetest.DSN(t))
		if code != exitOK || !strings.Contains(stdout, "mode: direct") || !strings.Contains(stdout, "key source: none") {
			t.Errorf("status: %d %s %s", code, stdout, stderr)
		}
	})

	t.Run("a wrapped hub after a rotation, with an error recorded", func(t *testing.T) {
		dsn, path := wrappedDatabase(t)
		if code, _, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--database-url", dsn); code != exitOK {
			t.Fatalf("rotate: %s", stderr)
		}
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `UPDATE secrets_keys SET last_error = 'a pass failed', last_error_at = now()
			WHERE purpose = 'data' AND generation = 2`); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runCLI(t, "secrets", "status", "--secrets-key-file", path, "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("status: %d %s", code, stderr)
		}
		for _, want := range []string{"mode: wrapped", "key source: file", "data", "recovery", "active", "previous",
			"cli", "last error (data generation 2,", "a pass failed"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("status lacks %q:\n%s", want, stdout)
			}
		}
		key, _ := readSecretsKeyFile(path, nil)
		if strings.Contains(stdout, base64.StdEncoding.EncodeToString(key)) {
			t.Error("status holds the key")
		}
	})
}

func mustKey(t *testing.T, path string) []byte {
	t.Helper()
	key, err := readSecretsKeyFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
