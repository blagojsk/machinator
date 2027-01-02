package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func newKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestRequireTwoFactorEnv(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        bool
		wantErr     bool
	}{
		{"unset", "", false, false},
		{"zero", "0", false, false},
		{"one", "1", true, false},
		{"true", "true", false, true},
		{"yes", "yes", false, true},
		{"padded", " 1", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(requireTwoFactorEnv, tc.value)
			got, err := requireTwoFactorFromEnv()
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("requireTwoFactorFromEnv() = %t, %v; want %t, error %t", got, err, tc.want, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), requireTwoFactorEnv) {
				t.Errorf("error %q does not name %s", err, requireTwoFactorEnv)
			}
		})
	}
}

func TestHubRefusesAnUnreadableRequireTwoFactor(t *testing.T) {
	t.Setenv(requireTwoFactorEnv, "true")
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	code, _, stderr := runCLI(t, "hub", "--database-url", storetest.DSN(t), "--listen", "127.0.0.1:0")
	if code == exitOK || !strings.Contains(stderr, requireTwoFactorEnv) || !strings.Contains(stderr, "1") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestHubRefusesToStartWithoutAKeyForASecondFactor(t *testing.T) {
	ctx := context.Background()
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	t.Run("the requirement without a key", func(t *testing.T) {
		dsn := storetest.DSN(t)
		code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0", "--require-two-factor")
		if code == exitOK || !strings.Contains(stderr, "hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
	})
	t.Run("a stored secret without a key", func(t *testing.T) {
		dsn := storetest.DSN(t)
		st, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		defer st.Close()
		if err := st.UseSecretsKey(newKey(t)); err != nil {
			t.Fatalf("UseSecretsKey: %v", err)
		}
		u, _, err := st.CreateUser(ctx, store.NewUser{Email: "a@example.com"})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		if err := st.StartTOTPEnrolment(ctx, u.ID, "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", time.Now()); err != nil {
			t.Fatalf("StartTOTPEnrolment: %v", err)
		}
		code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
		if code == exitOK || !strings.Contains(stderr,
			"hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
	})
}

func TestUserResetTwoFactor(t *testing.T) {
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.UseSecretsKey(newKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	a, _ := st.AddOrganization(ctx, "alpha")
	b, _ := st.AddOrganization(ctx, "beta")
	both, _, _ := st.CreateUser(ctx, store.NewUser{Email: "both@example.com"})
	op, _, _ := st.CreateUser(ctx, store.NewUser{Email: "op@example.com", IsAdmin: true})
	bare, _, _ := st.CreateUser(ctx, store.NewUser{Email: "bare@example.com"})
	for _, o := range []model.Organization{a, b} {
		if _, err := st.AddMembership(ctx, o.ID, both.ID, model.RoleViewer); err != nil {
			t.Fatalf("AddMembership: %v", err)
		}
	}
	for _, u := range []model.User{both, op} {
		if err := st.StartTOTPEnrolment(ctx, u.ID, "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", time.Now()); err != nil {
			t.Fatalf("StartTOTPEnrolment: %v", err)
		}
		if err := st.ConfirmTOTP(ctx, u.ID, 1, []string{"x"}, ""); err != nil {
			t.Fatalf("ConfirmTOTP: %v", err)
		}
	}
	count := func(orgID string) int {
		events, err := st.Org(orgID).Events(ctx, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		return len(events)
	}

	for _, tc := range []struct {
		name    string
		args    []string
		code    int
		out     string
		actions map[string]int
	}{
		{"missing email", []string{"user", "reset-two-factor"}, exitUsage, "", nil},
		{"unknown email", []string{"user", "reset-two-factor", "--email", "no@example.com"}, exitError, "",
			map[string]int{a.ID: 0, b.ID: 0, store.DefaultOrgID: 0}},
		{"no second factor", []string{"user", "reset-two-factor", "--email", bare.Email}, exitOK,
			"bare@example.com has no second factor", map[string]int{a.ID: 0, b.ID: 0, store.DefaultOrgID: 0}},
		{"two organizations", []string{"user", "reset-two-factor", "--email", both.Email}, exitOK,
			"second factor reset for both@example.com", map[string]int{a.ID: 1, b.ID: 1, store.DefaultOrgID: 0}},
		{"platform operator", []string{"user", "reset-two-factor", "--email", op.Email}, exitOK,
			"second factor reset for op@example.com", map[string]int{a.ID: 1, b.ID: 1, store.DefaultOrgID: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append(tc.args, "--database-url", dsn)...)
			if code != tc.code || !strings.Contains(stdout, tc.out) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d and %q", code, stdout, stderr, tc.code, tc.out)
			}
			for org, want := range tc.actions {
				if got := count(org); got != want {
					t.Errorf("org %s has %d action events, want %d", org, got, want)
				}
			}
		})
	}
}

func TestHubEnvExampleNamesTheRequirement(t *testing.T) {
	data, err := os.ReadFile("../../deploy/hub.env.example")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains("\n"+string(data), "\n# MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1\n") {
		t.Error("deploy/hub.env.example lacks the line `# MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1`")
	}
}
