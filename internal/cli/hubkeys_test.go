package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

const (
	hubDirectMode = "this hub keeps its data keys in the database; it needs --secrets-key-file " +
		"(MACHINATOR_SECRETS_KEY_FILE)"
	hubWrongFile = "the key file does not open this hub's data keys"
)

// hubRefused runs the hub until it refuses to start and returns what it printed.
func hubRefused(t *testing.T, ctx context.Context, dsn string, args ...string) string {
	t.Helper()
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	var out, errb bytes.Buffer
	all := append([]string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, args...)
	if code := run(ctx, all, strings.NewReader(""), &out, &errb); code != exitError && code != exitUsage {
		t.Fatalf("the hub exited %d, want a refusal; stderr:\n%s", code, errb.String())
	}
	return errb.String()
}

// wrappedDatabase moves a database to wrapped mode under a key file and returns its path and the database.
func wrappedDatabase(t *testing.T) (dsn, path string) {
	t.Helper()
	ctx := context.Background()
	dsn = storetest.DSN(t)
	path = keyFile(t, randomKey(t), 0o600)
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	key, err := readSecretsKeyFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptKeyFile(ctx, key, ""); err != nil {
		t.Fatalf("AdoptKeyFile: %v", err)
	}
	return dsn, path
}

// wrappedEarlier is wrappedDatabase holding what an earlier release sealed.
func wrappedEarlier(t *testing.T) (dsn, path string) {
	t.Helper()
	dsn = earlierDSN(t)
	path = keyFile(t, randomKey(t), 0o600)
	adopt(t, dsn, path, storetest.EarlierSecretsKey, time.Now())
	return dsn, path
}

// adopt moves a database to wrapped mode under the key file at path, as of at.
func adopt(t *testing.T, dsn, path, env string, at time.Time) {
	t.Helper()
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	st.Clock = func() time.Time { return at }
	if _, err := st.AdoptKeyFile(context.Background(), mustKey(t, path), env); err != nil {
		t.Fatalf("AdoptKeyFile: %v", err)
	}
}

func TestHubKeyRefusals(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")
	ctx := context.Background()
	sixteen := keyFile(t, base64.StdEncoding.EncodeToString(make([]byte, 16)), 0o600)

	tests := []struct {
		name  string
		setup func(t *testing.T) (dsn string, args []string, env map[string]string)
		want  string
	}{
		{"a schedule that is not a duration", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-rotate-every", "soon"}, nil
		}, `invalid value "soon" for flag -secrets-rotate-every`},
		{"a schedule that is not positive", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-rotate-every", "-1h"}, nil
		}, "hub: refusing to start: --secrets-rotate-every must be a positive duration"},
		{"a schedule with no key file", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-rotate-every", "2160h"}, nil
		}, "hub: refusing to start: --secrets-rotate-every needs a key file (MACHINATOR_SECRETS_KEY_FILE)"},
		{"a schedule with the variable still set", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-rotate-every", "2160h", "--secrets-key-file",
					keyFile(t, randomKey(t), 0o600)},
				map[string]string{"MACHINATOR_SECRETS_KEY": randomKey(t)}
		}, "hub: refusing to start: --secrets-rotate-every is set while MACHINATOR_SECRETS_KEY is still in the environment"},
		{"a next file on a hub that has not moved", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-key-file", keyFile(t, randomKey(t), 0o600),
				"--secrets-key-next-file", keyFile(t, randomKey(t), 0o600)}, nil
		}, "hub: refusing to start: --secrets-key-next-file needs a hub in wrapped mode"},
		{"a key file that is not a key", func(t *testing.T) (string, []string, map[string]string) {
			return storetest.DSN(t), []string{"--secrets-key-file", sixteen}, nil
		}, "hub: refusing to start: secrets key file " + sixteen + ": 16 bytes, want 32"},
		{"a wrapped hub with the variable alone", func(t *testing.T) (string, []string, map[string]string) {
			dsn, _ := wrappedDatabase(t)
			return dsn, nil, map[string]string{"MACHINATOR_SECRETS_KEY": randomKey(t)}
		}, "hub: refusing to start: " + hubDirectMode},
		{"a wrapped hub with the wrong file", func(t *testing.T) (string, []string, map[string]string) {
			dsn, _ := wrappedDatabase(t)
			return dsn, []string{"--secrets-key-file", keyFile(t, randomKey(t), 0o600)}, nil
		}, "hub: refusing to start: " + hubWrongFile},
		{"a database holding values the file does not open", func(t *testing.T) (string, []string, map[string]string) {
			return earlierDSN(t), []string{"--secrets-key-file", keyFile(t, randomKey(t), 0o600)}, nil
		}, "the database holds values in variables sealed under a key this hub was not given; " +
			"start it once with MACHINATOR_SECRETS_KEY set as well"},
		{"a database the variable does not open", func(t *testing.T) (string, []string, map[string]string) {
			return earlierDSN(t), []string{"--secrets-key-file", keyFile(t, randomKey(t), 0o600)},
				map[string]string{"MACHINATOR_SECRETS_KEY": randomKey(t)}
		}, "MACHINATOR_SECRETS_KEY does not open this database's values in variables"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsn, args, env := tt.setup(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			got := hubRefused(t, ctx, dsn, args...)
			if !strings.Contains(got, tt.want) {
				t.Errorf("stderr lacks %q:\n%s", tt.want, got)
			}
			for _, v := range env {
				if strings.Contains(got, v) {
					t.Error("stderr holds the variable's key")
				}
			}
		})
	}

	t.Run("the rotation lock held past the hub's context", func(t *testing.T) {
		dsn := storetest.DSN(t)
		holder, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Close() }()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(5566804604971733793)`); err != nil {
			t.Fatal(err)
		}
		short, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		got := hubRefused(t, short, dsn, "--secrets-key-file", keyFile(t, randomKey(t), 0o600))
		for _, want := range []string{"waiting for the secrets rotation lock",
			"hub: refusing to start: the secrets rotation lock is held"} {
			if !strings.Contains(got, want) {
				t.Errorf("stderr lacks %q:\n%s", want, got)
			}
		}
		if n, _ := holder.Wrapped(ctx); n {
			t.Error("secrets_keys was written without the lock")
		}
	})
}

func TestHubKeyModes(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")

	// rotate is `secrets rotate` on a wrapped hub, which opens the data keys with the key file.
	rotate := func(t *testing.T, dsn string, args ...string) (int, string, string) {
		t.Helper()
		return runCLI(t, append([]string{"secrets", "rotate", "--database-url", dsn}, args...)...)
	}

	t.Run("a hub with a key file alone starts and moves to wrapped mode", func(t *testing.T) {
		dsn := storetest.DSN(t)
		path := keyFile(t, randomKey(t), 0o600)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
			"--secrets-key-file", path)
		cancel()
		waitExit(t, done)
		if code, stdout, stderr := rotate(t, dsn, "--secrets-key-file", path); code != exitOK {
			t.Fatalf("secrets rotate: %d %s %s", code, stdout, stderr)
		}
		code, stdout, stderr := runCLI(t, "secrets", "status", "--database-url", dsn)
		if code != exitOK || !strings.Contains(stdout, "mode: wrapped") {
			t.Errorf("secrets status against a wrapped hub with no key: %d %s %s", code, stdout, stderr)
		}
		if code, _, stderr := rotate(t, dsn); code != exitError || !strings.Contains(stderr, hubDirectMode) {
			t.Errorf("secrets rotate with no key file: exit %d, %s", code, stderr)
		}
	})

	t.Run("the hosted hub moves and warns about the variable", func(t *testing.T) {
		dsn := earlierDSN(t)
		envKey, path := storetest.EarlierSecretsKey, keyFile(t, randomKey(t), 0o600)
		t.Setenv("MACHINATOR_SECRETS_KEY", envKey)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, errb := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
			"--secrets-key-file", path)
		cancel()
		waitExit(t, done)
		if !strings.Contains(errb.String(), "MACHINATOR_SECRETS_KEY is set in the environment; move the key to a file "+
			"(MACHINATOR_SECRETS_KEY_FILE)") {
			t.Errorf("no warning about the variable:\n%s", errb.String())
		}
		if strings.Contains(errb.String(), envKey) {
			t.Error("the hub's log holds the variable's key")
		}
		t.Setenv("MACHINATOR_SECRETS_KEY", "")
		code, stdout, stderr := rotate(t, dsn, "--secrets-key-file", path)
		if code != exitOK || !strings.Contains(stdout, earlierRotated) {
			t.Errorf("secrets rotate through the key file: exit %d, %q, %s", code, stdout, stderr)
		}
		if code, _, _ := rotate(t, dsn, "--secrets-key", envKey); code == exitOK {
			t.Error("a moved hub answered a command given the variable alone")
		}
	})

	t.Run("replacing the key file", func(t *testing.T) {
		dsn, first := wrappedEarlier(t)
		next := keyFile(t, randomKey(t), 0o600)
		opens := func(path string) int {
			code, _, _ := rotate(t, dsn, "--secrets-key-file", path)
			return code
		}
		if opens(first) != exitOK || opens(next) != exitError {
			t.Fatal("before the re-wrap the first file must open and the next not")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
			"--secrets-key-file", first, "--secrets-key-next-file", next)
		cancel()
		waitExit(t, done)
		if opens(first) != exitError || opens(next) != exitOK {
			t.Error("after the re-wrap the next file must open and the first not")
		}
		if _, _, stderr := rotate(t, dsn, "--secrets-key-file", first); !strings.Contains(stderr, hubWrongFile) {
			t.Errorf("the first file after the re-wrap: %s", stderr)
		}
	})
}

// TestHubRotatesItsOwnDataKey drives the whole path through the hub's command: a rotation that is due is made by
// the hub alone, every sealed kind still works afterwards, and a second start of the same hub starts no second one.
func TestHubRotatesItsOwnDataKey(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")
	ctx := context.Background()
	dsn := earlierDSN(t)
	path := keyFile(t, randomKey(t), 0o600)
	fileKey := mustKey(t, path)
	now := time.Now()
	adopt(t, dsn, path, storetest.EarlierSecretsKey, now.Add(-2*time.Hour))
	st := openWrapped(t, dsn, fileKey)
	user, _, err := st.CreateUser(ctx, store.NewUser{Email: "ann@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	const recoveryCode = "abcdefghjkmnpqrs"
	if err := st.StartTOTPEnrolment(ctx, user.ID, "JBSWY3DPEHPK3PXP", now); err != nil {
		t.Fatal(err)
	}
	if err := st.ConfirmTOTP(ctx, user.ID, 1, []string{recoveryCode}, ""); err != nil {
		t.Fatal(err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	// factor is the second factor as it is stored and as it opens.
	factor := func(st *store.Store) (sealed []byte, secret string) {
		t.Helper()
		err := conn.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, user.ID).Scan(&sealed)
		if err != nil {
			t.Fatal(err)
		}
		if secret, err = st.TOTPSecret(ctx, user.ID); err != nil {
			t.Fatalf("open the second factor: %v", err)
		}
		return sealed, secret
	}
	sealedBefore, secretBefore := factor(st)
	count := func(query string) int {
		var n int
		if err := conn.QueryRow(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	hubArgs := []string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0", "--secrets-key-file", path,
		"--secrets-rotate-every", "1h"}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, done, errb := startHub(t, runCtx, hubArgs...)
	deadline := time.Now().Add(30 * time.Second)
	for count(`SELECT COUNT(*) FROM secrets_keys WHERE purpose = 'data' AND state = 'active' AND generation = 2
		AND resealed_at IS NOT NULL AND recorded_at IS NOT NULL`) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the hub never rotated; log:\n%s", errb.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	later := openWrapped(t, dsn, fileKey)
	sealedAfter, secretAfter := factor(later)
	if bytes.Equal(sealedAfter, sealedBefore) {
		t.Error("the rotation left the second factor sealed as it was")
	}
	if secretAfter != secretBefore {
		t.Error("the second factor opens to another secret after the rotation")
	}
	if ok, err := later.UseRecoveryCode(ctx, user.ID, recoveryCode, time.Now()); err != nil || !ok {
		t.Errorf("a recovery code made before the rotation = %v, %v", ok, err)
	}
	if strings.Contains(errb.String(), base64.StdEncoding.EncodeToString(fileKey)) {
		t.Error("the hub's log holds the key file's key")
	}
	cancel()
	waitExit(t, done)

	runCtx2, cancel2 := context.WithCancel(ctx)
	defer cancel2()
	_, done2, _ := startHub(t, runCtx2, hubArgs...)
	time.Sleep(time.Second)
	cancel2()
	waitExit(t, done2)
	if n := count(`SELECT COUNT(*) FROM secrets_keys WHERE purpose = 'data'`); n != 2 {
		t.Errorf("a second start left %d data keys, want the 2 of the first rotation", n)
	}
	// A pass run once more opens every sealed row under the new key and counts it as already moved: a row that did
	// not open would fail it.
	const unpass = `UPDATE secrets_keys SET resealed_at = NULL WHERE purpose = 'data' AND generation = 2`
	if _, err := conn.Exec(ctx, unpass); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, "secrets", "rotate", "--secrets-key-file", path, "--database-url", dsn)
	const opened = "skipped 7 variables, 1 cloud credentials, 2 git sources, 1 registries, 2 tunnel credentials, " +
		"2 databases, 1 storage targets, 2 engine targets, 1 hook secrets and 1 second factors, already under the new key"
	if code != exitOK || !strings.Contains(stdout, opened) {
		t.Errorf("secrets rotate after the hub's rotation: exit %d, %q, %s", code, stdout, stderr)
	}
}

func openWrapped(t *testing.T, dsn string, fileKey []byte) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.UseKeyFiles(context.Background(), fileKey); err != nil {
		t.Fatal(err)
	}
	return st
}
