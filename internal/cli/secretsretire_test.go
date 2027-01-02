package cli

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestSecretsRetire(t *testing.T) {
	for _, name := range keySettings {
		t.Setenv(name, "")
	}
	t.Setenv("USER", "someone")
	ctx := context.Background()
	retire := func(t *testing.T, dsn string, args ...string) (int, string, string) {
		t.Helper()
		return runCLI(t, append([]string{"secrets", "retire", "--database-url", dsn}, args...)...)
	}

	for _, tc := range []struct {
		name     string
		database func(t *testing.T) (dsn, path string)
		dataKeys string
	}{
		{"direct", func(t *testing.T) (string, string) { return earlierDSN(t), "" }, "0 data keys"},
		{"wrapped", wrappedEarlier, "2 data keys"},
	} {
		t.Run(tc.name+": counts, discards, and the hub starts without a key", func(t *testing.T) {
			dsn, path := tc.database(t)
			before := storetest.RowsAt(t, dsn)
			code, counted, stderr := retire(t, dsn)
			if code != exitOK {
				t.Fatalf("secrets retire: %d %s", code, stderr)
			}
			want := append([]string{" variables\n", " hook secrets\n", tc.dataKeys, "nothing was changed"}, keySettings...)
			for _, w := range want {
				if !strings.Contains(counted, w) {
					t.Errorf("the report lacks %q:\n%s", w, counted)
				}
			}
			for table, digest := range storetest.RowsAt(t, dsn) {
				if digest != before[table] {
					t.Errorf("the report changed %s", table)
				}
			}
			if message := hubRefused(t, ctx, dsn); !strings.Contains(message, "MACHINATOR_SECRETS_KEY") {
				t.Errorf("before the retirement a hub without a key says %s", message)
			}

			code, discarded, stderr := retire(t, dsn, "--discard")
			if code != exitOK || !strings.Contains(discarded, "all of it is discarded") {
				t.Fatalf("secrets retire --discard: %d %s %s", code, discarded, stderr)
			}
			secrets := []string{storetest.EarlierSecretsKey}
			if path != "" {
				secrets = append(secrets, base64.StdEncoding.EncodeToString(mustKey(t, path)))
			}
			for _, secret := range secrets {
				if strings.Contains(counted+discarded+stderr, secret) {
					t.Error("the output holds a key")
				}
			}
			if code, again, _ := retire(t, dsn, "--discard"); code != exitOK ||
				!strings.Contains(again, "there was nothing to discard") {
				t.Errorf("a second run: %d %s", code, again)
			}

			hubCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			_, done, _ := startHub(t, hubCtx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
			cancel()
			waitExit(t, done)

			st, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			events, err := st.Org(store.DefaultOrgID).Events(ctx, store.EventFilter{Kind: model.EventAction})
			if err != nil {
				t.Fatal(err)
			}
			found := 0
			for _, e := range events {
				if e.Subject == "secrets key" && e.Actor == "machinator (someone)" &&
					strings.HasPrefix(e.Message, "secrets key retired; discarded ") {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%d events of the retirement, want 1: %+v", found, events)
			}
		})
	}

	t.Run("refused while a second factor is on, and the report names who", func(t *testing.T) {
		dsn := storetest.DSN(t)
		st, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		if err := st.UseSecretsKey(randomKey(t)); err != nil {
			t.Fatal(err)
		}
		user, _, err := st.CreateUser(ctx, store.NewUser{Email: "ann@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.StartTOTPEnrolment(ctx, user.ID, "JBSWY3DPEHPK3PXP", st.Clock()); err != nil {
			t.Fatal(err)
		}
		if err := st.ConfirmTOTP(ctx, user.ID, 7, []string{"aaaaaaaaaaaaaaaa"}, ""); err != nil {
			t.Fatal(err)
		}
		if code, stdout, _ := retire(t, dsn); code != exitOK || !strings.Contains(stdout, "first: ann@example.com") {
			t.Errorf("the report: %d %s", code, stdout)
		}
		code, _, stderr := retire(t, dsn, "--discard")
		if code != exitError || !strings.Contains(stderr, `"machinator user reset-two-factor" for: ann@example.com`) {
			t.Errorf("--discard: %d %s", code, stderr)
		}
	})

	t.Run("an argument is refused", func(t *testing.T) {
		if code, _, _ := retire(t, storetest.DSN(t), "now"); code != exitUsage {
			t.Errorf("exit %d, want %d", code, exitUsage)
		}
	})
}
