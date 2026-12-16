package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// twoFactorFixture is a database with a secrets key installed and the users a
// second-factor test needs.
type twoFactorFixture struct {
	st  *store.Store
	dsn string
	key string
	ann model.User
	bo  model.User
}

func newTwoFactorFixture(t *testing.T) twoFactorFixture {
	t.Helper()
	dsn := storetest.DSN(t)
	key := randomKey(t)
	st := openWithKey(t, dsn, key)
	ctx := context.Background()
	ann, _, err := st.CreateUser(ctx, store.NewUser{Email: "ann@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	bo, _, err := st.CreateUser(ctx, store.NewUser{Email: "bo@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return twoFactorFixture{st: st, dsn: dsn, key: key, ann: ann, bo: bo}
}

// enrol gives a user an enabled second factor with the secret and codes.
func (f twoFactorFixture) enrol(t *testing.T, u model.User, secret string, step int64, codes ...string) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.StartTOTPEnrolment(ctx, u.ID, secret, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	if err := f.st.ConfirmTOTP(ctx, u.ID, step, codes, ""); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
}

func TestTwoFactorSchema(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	conn := connect(t, f.dsn)

	t.Run("an enabled row with no secret is refused", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `UPDATE users SET totp_enabled = TRUE WHERE id = $1`, f.ann.ID); err == nil {
			t.Fatal("the database accepted totp_enabled with no secret")
		}
	})
	t.Run("deleting a user deletes their recovery codes", func(t *testing.T) {
		f.enrol(t, f.bo, "JBSWY3DPEHPK3PXP", 5, "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb")
		before, err := f.st.Count(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = $1`, f.bo.ID)
		if err != nil || before != 2 {
			t.Fatalf("recovery codes before = %d, %v; want 2", before, err)
		}
		if _, err := conn.Exec(ctx, `DELETE FROM users WHERE id = $1`, f.bo.ID); err != nil {
			t.Fatalf("delete user: %v", err)
		}
		after, err := f.st.Count(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = $1`, f.bo.ID)
		if err != nil || after != 0 {
			t.Errorf("recovery codes after = %d, %v; want 0", after, err)
		}
	})
}

func TestTOTPSecretIsSealedPerUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	conn := connect(t, f.dsn)
	const secret = "JBSWY3DPEHPK3PXP"
	if err := f.st.StartTOTPEnrolment(ctx, f.ann.ID, secret, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}

	t.Run("it round trips and is not stored in clear", func(t *testing.T) {
		got, err := f.st.TOTPSecret(ctx, f.ann.ID)
		if err != nil || got != secret {
			t.Fatalf("TOTPSecret = %q, %v; want %q", got, err, secret)
		}
		var sealed []byte
		if err := conn.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, f.ann.ID).
			Scan(&sealed); err != nil {
			t.Fatalf("read ciphertext: %v", err)
		}
		if string(sealed) == secret || len(sealed) <= len(secret) {
			t.Errorf("the stored value is not a sealed secret: %d bytes", len(sealed))
		}
	})
	t.Run("another user's id does not open it", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `UPDATE users SET totp_secret_ciphertext =
			(SELECT totp_secret_ciphertext FROM users WHERE id = $1) WHERE id = $2`, f.ann.ID, f.bo.ID); err != nil {
			t.Fatalf("copy ciphertext: %v", err)
		}
		if _, err := f.st.TOTPSecret(ctx, f.bo.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("TOTPSecret on a copied row = %v, want ErrDecrypt", err)
		}
	})
	t.Run("a tampered byte does not open", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `UPDATE users SET totp_secret_ciphertext =
			set_byte(totp_secret_ciphertext, 20, get_byte(totp_secret_ciphertext, 20) # 1) WHERE id = $1`,
			f.ann.ID); err != nil {
			t.Fatalf("tamper: %v", err)
		}
		if _, err := f.st.TOTPSecret(ctx, f.ann.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("TOTPSecret on a tampered row = %v, want ErrDecrypt", err)
		}
	})
	t.Run("another key does not open it", func(t *testing.T) {
		other := openWithKey(t, f.dsn, randomKey(t))
		if _, err := other.TOTPSecret(ctx, f.ann.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("TOTPSecret under another key = %v, want ErrDecrypt", err)
		}
	})
	t.Run("no key refuses and writes nothing", func(t *testing.T) {
		st, err := store.Open(ctx, f.dsn)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		if err := st.StartTOTPEnrolment(ctx, f.bo.ID, secret, time.Now()); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("StartTOTPEnrolment with no key = %v, want ErrNoSecretsKey", err)
		}
		if err := st.ReplaceRecoveryCodes(ctx, f.bo.ID, []string{"cccccccccccccccc"}); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("ReplaceRecoveryCodes with no key = %v, want ErrNoSecretsKey", err)
		}
		if _, err := st.UseRecoveryCode(ctx, f.bo.ID, "cccccccccccccccc", time.Now()); !errors.Is(err, store.ErrNoSecretsKey) {
			t.Errorf("UseRecoveryCode with no key = %v, want ErrNoSecretsKey", err)
		}
		tf, err := st.TwoFactorOf(ctx, f.bo.ID)
		if err != nil || !tf.StartedAt.IsZero() {
			t.Errorf("a refused enrolment left started_at set: %+v, %v", tf, err)
		}
	})
}

func TestRecoveryCodeIsStoredAsAKeyedHash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	conn := connect(t, f.dsn)
	const code = "abcdefghjkmnpqrs"
	f.enrol(t, f.ann, "JBSWY3DPEHPK3PXP", 5, code)

	var hash string
	if err := conn.QueryRow(ctx, `SELECT code_hash FROM recovery_codes WHERE user_id = $1`, f.ann.ID).
		Scan(&hash); err != nil {
		t.Fatalf("read code_hash: %v", err)
	}
	plain := sha256.Sum256([]byte(code))
	if hash == hex.EncodeToString(plain[:]) || hash == code {
		t.Errorf("code_hash is the plain SHA-256 or the code itself")
	}
	if len(hash) != 64 {
		t.Errorf("code_hash has %d characters, want a hex HMAC-SHA256 of 64", len(hash))
	}
	other := openWithKey(t, f.dsn, randomKey(t))
	if used, err := other.UseRecoveryCode(ctx, f.ann.ID, code, time.Now()); err != nil || used {
		t.Errorf("the code was found under another secrets key: %t, %v", used, err)
	}
	if used, err := f.st.UseRecoveryCode(ctx, f.ann.ID, code, time.Now()); err != nil || !used {
		t.Errorf("the code was not found under its own key: %t, %v", used, err)
	}
}

func TestTwoFactorLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	now := time.Now()

	if err := f.st.StartTOTPEnrolment(ctx, f.ann.ID, "AAAAAAAAAAAAAAAA", now); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	if err := f.st.StartTOTPEnrolment(ctx, f.ann.ID, "BBBBBBBBBBBBBBBB", now); err != nil {
		t.Fatalf("starting again must replace an unconfirmed secret: %v", err)
	}
	if got, _ := f.st.TOTPSecret(ctx, f.ann.ID); got != "BBBBBBBBBBBBBBBB" {
		t.Errorf("secret = %q, want the second one", got)
	}
	tf, err := f.st.TwoFactorOf(ctx, f.ann.ID)
	if err != nil || tf.Enabled || !tf.HasSecret || tf.StartedAt.IsZero() {
		t.Fatalf("TwoFactorOf after start = %+v, %v; want an unconfirmed secret", tf, err)
	}
	if ok, err := f.st.AcceptTOTPStep(ctx, f.ann.ID, 10); err != nil || ok {
		t.Errorf("an unconfirmed secret accepted a step: %t, %v", ok, err)
	}

	if err := f.st.ConfirmTOTP(ctx, f.ann.ID, 7, []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"}, ""); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	tf, _ = f.st.TwoFactorOf(ctx, f.ann.ID)
	if !tf.Enabled || tf.LastStep != 7 || !tf.StartedAt.IsZero() {
		t.Errorf("TwoFactorOf after confirm = %+v, want enabled at step 7 with no started_at", tf)
	}
	if err := f.st.ConfirmTOTP(ctx, f.ann.ID, 8, nil, ""); !errors.Is(err, store.ErrCodeRefused) {
		t.Errorf("confirming an enabled factor = %v, want ErrCodeRefused", err)
	}
	if err := f.st.StartTOTPEnrolment(ctx, f.ann.ID, "CCCCCCCCCCCCCCCC", now); !errors.Is(err, store.ErrTwoFactorEnabled) {
		t.Errorf("starting over an enabled factor = %v, want ErrTwoFactorEnabled", err)
	}
	if n, _ := f.st.UnusedRecoveryCodes(ctx, f.ann.ID); n != 2 {
		t.Errorf("unused recovery codes = %d, want 2", n)
	}

	for _, tc := range []struct {
		step int64
		want bool
	}{{7, false}, {6, false}, {8, true}, {8, false}, {9, true}} {
		if ok, err := f.st.AcceptTOTPStep(ctx, f.ann.ID, tc.step); err != nil || ok != tc.want {
			t.Errorf("AcceptTOTPStep(%d) = %t, %v; want %t", tc.step, ok, err, tc.want)
		}
	}

	if used, _ := f.st.UseRecoveryCode(ctx, f.ann.ID, "aaaaaaaaaaaaaaaa", now); !used {
		t.Error("an unused code was refused")
	}
	if used, _ := f.st.UseRecoveryCode(ctx, f.ann.ID, "aaaaaaaaaaaaaaaa", now); used {
		t.Error("a used code was accepted again")
	}
	if used, _ := f.st.UseRecoveryCode(ctx, f.ann.ID, "zzzzzzzzzzzzzzzz", now); used {
		t.Error("an unknown code was accepted")
	}
	if n, _ := f.st.UnusedRecoveryCodes(ctx, f.ann.ID); n != 1 {
		t.Errorf("unused recovery codes = %d, want 1", n)
	}
	if err := f.st.ReplaceRecoveryCodes(ctx, f.ann.ID, []string{"cccccccccccccccc"}); err != nil {
		t.Fatalf("ReplaceRecoveryCodes: %v", err)
	}
	if used, _ := f.st.UseRecoveryCode(ctx, f.ann.ID, "bbbbbbbbbbbbbbbb", now); used {
		t.Error("a code from the replaced set was accepted")
	}

	t.Run("clearing with sessions", func(t *testing.T) {
		secret, err := f.st.CreateSession(ctx, f.ann.ID, time.Hour, "", "")
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		for range 5 {
			if _, _, _, err := f.st.ReserveTwoFactorAttempt(ctx, f.ann.ID, now); err != nil {
				t.Fatalf("ReserveTwoFactorAttempt: %v", err)
			}
		}
		if err := f.st.ClearTwoFactor(ctx, f.ann.ID, false); err != nil {
			t.Fatalf("ClearTwoFactor: %v", err)
		}
		if _, err := f.st.SessionUser(ctx, secret); err != nil {
			t.Errorf("a session ended though endSessions was false: %v", err)
		}
		tf, _ := f.st.TwoFactorOf(ctx, f.ann.ID)
		if tf != (store.TwoFactor{}) {
			t.Errorf("TwoFactorOf after clear = %+v, want the zero value", tf)
		}
		if n, _ := f.st.UnusedRecoveryCodes(ctx, f.ann.ID); n != 0 {
			t.Errorf("recovery codes after clear = %d, want 0", n)
		}
		f.enrol(t, f.ann, "DDDDDDDDDDDDDDDD", 3, "dddddddddddddddd")
		if err := f.st.ClearTwoFactor(ctx, f.ann.ID, true); err != nil {
			t.Fatalf("ClearTwoFactor: %v", err)
		}
		if _, err := f.st.SessionUser(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("a session survived endSessions: %v", err)
		}
	})
}

func TestTwoFactorAcceptsOnceUnderRace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	f.enrol(t, f.ann, "JBSWY3DPEHPK3PXP", 1, "aaaaaaaaaaaaaaaa")

	race := func(attempt func() (bool, error)) int {
		var wins int
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, err := attempt()
				if err != nil {
					t.Errorf("attempt: %v", err)
				}
				if ok {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return wins
	}
	t.Run("one step", func(t *testing.T) {
		if wins := race(func() (bool, error) { return f.st.AcceptTOTPStep(ctx, f.ann.ID, 99) }); wins != 1 {
			t.Errorf("%d requests carrying one step were accepted, want exactly 1", wins)
		}
	})
	t.Run("one recovery code", func(t *testing.T) {
		wins := race(func() (bool, error) {
			return f.st.UseRecoveryCode(ctx, f.ann.ID, "aaaaaaaaaaaaaaaa", time.Now())
		})
		if wins != 1 {
			t.Errorf("%d requests carrying one recovery code were accepted, want exactly 1", wins)
		}
	})
	t.Run("one confirmation", func(t *testing.T) {
		if err := f.st.StartTOTPEnrolment(ctx, f.bo.ID, "JBSWY3DPEHPK3PXP", time.Now()); err != nil {
			t.Fatalf("StartTOTPEnrolment: %v", err)
		}
		wins := race(func() (bool, error) {
			err := f.st.ConfirmTOTP(ctx, f.bo.ID, 4, []string{"bbbbbbbbbbbbbbbb"}, "")
			if errors.Is(err, store.ErrCodeRefused) {
				return false, nil
			}
			return err == nil, err
		})
		if wins != 1 {
			t.Errorf("%d confirmations of one enrolment were accepted, want exactly 1", wins)
		}
	})
}

func TestReleaseTwoFactorAttempt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name         string
		reserve      int
		release      int // the count passed to the release
		wantFailures int
		wantLocked   bool
	}{
		{"the only attempt", 1, 1, 0, false},
		{"the attempt that started a lock", 5, 5, 4, false},
		{"a count that has moved on", 2, 1, 2, false},
		{"a lock another attempt started", 6, 5, 6, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newTwoFactorFixture(t)
			for i := range tt.reserve {
				at := now
				if i == 5 {
					at = now.Add(time.Hour)
				}
				if _, _, ok, err := f.st.ReserveTwoFactorAttempt(ctx, f.ann.ID, at); err != nil || !ok {
					t.Fatalf("ReserveTwoFactorAttempt %d = %v, %v", i+1, ok, err)
				}
			}
			if err := f.st.ReleaseTwoFactorAttempt(ctx, f.ann.ID, tt.release); err != nil {
				t.Fatalf("ReleaseTwoFactorAttempt: %v", err)
			}
			tf, err := f.st.TwoFactorOf(ctx, f.ann.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tf.Failures != tt.wantFailures || tf.LockedUntil.IsZero() == tt.wantLocked {
				t.Errorf("failures %d, locked until %v; want %d, locked %v",
					tf.Failures, tf.LockedUntil, tt.wantFailures, tt.wantLocked)
			}
		})
	}
}

func TestTwoFactorFailuresLockOnSchedule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	lockAt := map[int]time.Duration{
		5: 15 * time.Minute, 10: time.Hour, 15: 4 * time.Hour, 20: 24 * time.Hour, 25: 24 * time.Hour,
	}
	at := now
	for attempt := 1; attempt <= 25; attempt++ {
		failures, locked, reserved, err := f.st.ReserveTwoFactorAttempt(ctx, f.ann.ID, at)
		if err != nil || !reserved {
			t.Fatalf("ReserveTwoFactorAttempt %d = %v, %v", attempt, reserved, err)
		}
		if failures != attempt {
			t.Fatalf("failures = %d, want %d", failures, attempt)
		}
		want, starts := lockAt[attempt]
		switch {
		case starts && !locked.Equal(at.Add(want)):
			t.Errorf("after attempt %d locked until %v, want %v", attempt, locked, at.Add(want))
		case !starts && attempt < 5 && !locked.IsZero():
			t.Errorf("after attempt %d locked until %v, want no lock", attempt, locked)
		}
		if starts {
			if _, _, again, err := f.st.ReserveTwoFactorAttempt(ctx, f.ann.ID, at); err != nil || again {
				t.Fatalf("an attempt during the lock was reserved = %v, %v", again, err)
			}
			if tf, _ := f.st.TwoFactorOf(ctx, f.ann.ID); tf.Failures != attempt {
				t.Fatalf("a refused attempt was counted: %d, want %d", tf.Failures, attempt)
			}
			at = locked
		}
	}
	t.Run("the count and the lock survive a fresh store", func(t *testing.T) {
		fresh := openWithKey(t, f.dsn, f.key)
		tf, err := fresh.TwoFactorOf(ctx, f.ann.ID)
		if err != nil || tf.Failures != 25 || tf.LockedUntil.IsZero() {
			t.Errorf("TwoFactorOf = %+v, %v; want 25 failures and a lock", tf, err)
		}
	})
	t.Run("a correct value clears the count and the lock", func(t *testing.T) {
		if err := f.st.ClearTwoFactorFailures(ctx, f.ann.ID); err != nil {
			t.Fatalf("ClearTwoFactorFailures: %v", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, f.ann.ID); tf.Failures != 0 || !tf.LockedUntil.IsZero() {
			t.Errorf("TwoFactorOf = %+v, want 0 failures and no lock", tf)
		}
	})
	t.Run("parallel attempts reserve at most the five before the lock", func(t *testing.T) {
		var mu sync.Mutex
		granted := 0
		var wg sync.WaitGroup
		for range 30 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, ok, err := f.st.ReserveTwoFactorAttempt(ctx, f.ann.ID, now)
				if err != nil {
					t.Errorf("ReserveTwoFactorAttempt: %v", err)
				}
				if ok {
					mu.Lock()
					granted++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if granted != 5 {
			t.Errorf("%d parallel attempts were reserved, want exactly 5", granted)
		}
	})
}

func TestMembers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	a, _ := f.st.AddOrganization(ctx, "a")
	b, _ := f.st.AddOrganization(ctx, "b")
	for _, m := range []struct {
		org  string
		user model.User
		role model.Role
	}{
		{a.ID, f.ann, model.RoleOwner}, {a.ID, f.bo, model.RoleViewer}, {b.ID, f.bo, model.RoleViewer},
	} {
		if _, err := f.st.AddMembership(ctx, m.org, m.user.ID, m.role); err != nil {
			t.Fatalf("AddMembership: %v", err)
		}
	}
	f.enrol(t, f.bo, "JBSWY3DPEHPK3PXP", 1, "aaaaaaaaaaaaaaaa")

	members, err := f.st.MembersWithTwoFactor(ctx, a.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("MembersWithTwoFactor = %d members, %v; want 2", len(members), err)
	}
	if members[0].User.Email != "ann@example.com" || members[0].User.TwoFactor || members[0].Role != model.RoleOwner {
		t.Errorf("first member = %+v, want ann as owner without a second factor", members[0])
	}
	if members[1].User.Email != "bo@example.com" || !members[1].User.TwoFactor {
		t.Errorf("second member = %+v, want bo with a second factor", members[1])
	}
	if n, err := f.st.CountMemberships(ctx, f.bo.ID); err != nil || n != 2 {
		t.Errorf("CountMemberships(bo) = %d, %v; want 2", n, err)
	}
	if _, _, err := f.st.MemberOf(ctx, b.ID, f.ann.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("MemberOf for a non-member = %v, want ErrNotFound", err)
	}
	if u, role, err := f.st.MemberOf(ctx, a.ID, f.bo.ID); err != nil || role != model.RoleViewer || !u.TwoFactor {
		t.Errorf("MemberOf = %+v, %q, %v", u, role, err)
	}
}

func TestCountTOTPSecretsCountsAnUnconfirmedOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	if n, _ := f.st.CountTOTPSecrets(ctx); n != 0 {
		t.Fatalf("CountTOTPSecrets on a fresh hub = %d, want 0", n)
	}
	if err := f.st.StartTOTPEnrolment(ctx, f.ann.ID, "JBSWY3DPEHPK3PXP", time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	if n, _ := f.st.CountTOTPSecrets(ctx); n != 1 {
		t.Errorf("CountTOTPSecrets with an unconfirmed secret = %d, want 1", n)
	}
	if err := f.st.ClearUnconfirmedTOTP(ctx, f.ann.ID); err != nil {
		t.Fatalf("ClearUnconfirmedTOTP: %v", err)
	}
	if n, _ := f.st.CountTOTPSecrets(ctx); n != 0 {
		t.Errorf("CountTOTPSecrets after clearing = %d, want 0", n)
	}
}

// rotationFixture is two organizations holding one variable each and two users
// who have enrolled with five recovery codes apiece, under key first.
type rotationFixture struct {
	dsn           string
	first, second string
	st            *store.Store
	orgs          []string
	users         []model.User
}

func newRotationFixture(t *testing.T) rotationFixture {
	t.Helper()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	r := rotationFixture{dsn: f.dsn, first: f.key, second: randomKey(t), st: f.st, users: []model.User{f.ann, f.bo}}
	for _, name := range []string{"a", "b"} {
		org, err := f.st.AddOrganization(ctx, name)
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		set(t, f.st.Org(org.ID), model.Variable{Scope: model.OrganizationScope, Name: "V", Value: name})
		r.orgs = append(r.orgs, org.ID)
	}
	for i, u := range r.users {
		prefix := string(rune('a' + i))
		codes := make([]string, 0, 5)
		for j := range 5 {
			codes = append(codes, prefix+prefix+prefix+prefix+prefix+prefix+prefix+prefix+
				prefix+prefix+prefix+prefix+prefix+prefix+prefix+string(rune('0'+j)))
		}
		f.enrol(t, u, "JBSWY3DPEHPK3PXP", 1, codes...)
	}
	return r
}

func TestRotationCoversSecondFactors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRotationFixture(t)

	rotation, err := r.st.RotateSecretsKey(ctx, r.second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	if rotation.Users != 2 || rotation.SkippedUsers != 0 || rotation.RecoveryCodes != 10 {
		t.Errorf("rotation = %+v, want 2 users re-encrypted, 0 skipped and 10 recovery codes deleted", rotation)
	}
	fresh := openWithKey(t, r.dsn, r.second)
	stale := openWithKey(t, r.dsn, r.first)
	for _, u := range r.users {
		if secret, err := fresh.TOTPSecret(ctx, u.ID); err != nil || secret != "JBSWY3DPEHPK3PXP" {
			t.Errorf("TOTPSecret under the new key = %q, %v", secret, err)
		}
		if _, err := stale.TOTPSecret(ctx, u.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("TOTPSecret under the old key = %v, want ErrDecrypt", err)
		}
		if n, _ := fresh.UnusedRecoveryCodes(ctx, u.ID); n != 0 {
			t.Errorf("recovery codes after a rotation = %d, want 0", n)
		}
		if tf, _ := fresh.TwoFactorOf(ctx, u.ID); !tf.Enabled {
			t.Error("a rotation turned a second factor off; the authenticator must still work")
		}
	}
}

func TestRotationCanBeRunAgainAfterAFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRotationFixture(t)
	conn := connect(t, r.dsn)
	var original []byte
	if err := conn.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, r.users[1].ID).
		Scan(&original); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = '\x00112233'::bytea WHERE id = $1`,
		r.users[1].ID); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	failed, err := r.st.RotateSecretsKey(ctx, r.second)
	if !errors.Is(err, store.ErrDecrypt) {
		t.Fatalf("RotateSecretsKey with a corrupt secret = %v, want ErrDecrypt", err)
	}
	rotatedBefore := 0
	for _, c := range failed.Organizations {
		rotatedBefore += c.Variables
	}
	if rotatedBefore != 2 {
		t.Fatalf("%d variables were rotated before the failure, want 2: %+v", rotatedBefore, failed)
	}
	if n, _ := r.st.UnusedRecoveryCodes(ctx, r.users[0].ID); n != 5 {
		t.Errorf("a failed rotation deleted recovery codes: %d left, want 5", n)
	}
	if _, err := conn.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = $2 WHERE id = $1`,
		r.users[1].ID, original); err != nil {
		t.Fatalf("repair: %v", err)
	}

	resumed, err := r.st.RotateSecretsKey(ctx, r.second)
	if err != nil {
		t.Fatalf("the same command after a failure: %v", err)
	}
	for _, c := range resumed.Organizations {
		if c.Variables != 0 {
			t.Errorf("organization %s on the resumed run = %+v, want nothing re-encrypted", c.OrgID, c)
		}
	}
	if skipped := skippedVariables(resumed); skipped != 2 {
		t.Errorf("the resumed run skipped %d variables, want 2", skipped)
	}
	if resumed.Users != 2 || resumed.RecoveryCodes != 10 {
		t.Errorf("resumed run = %+v, want both second factors re-encrypted and 10 codes deleted", resumed)
	}

	t.Run("a run on a rotated hub changes nothing", func(t *testing.T) {
		made := []string{"cccccccccccccccc", "dddddddddddddddd"}
		if err := openWithKey(t, r.dsn, r.second).ReplaceRecoveryCodes(ctx, r.users[0].ID, made); err != nil {
			t.Fatalf("make recovery codes under the new key: %v", err)
		}
		again, err := openWithKey(t, r.dsn, r.first).RotateSecretsKey(ctx, r.second)
		if err != nil {
			t.Fatalf("a third run: %v", err)
		}
		if again.Users != 0 || again.SkippedUsers != 2 || again.RecoveryCodes != 0 {
			t.Errorf("third run = %+v, want 0 re-encrypted, 2 skipped users and no recovery code deleted", again)
		}
		fresh := openWithKey(t, r.dsn, r.second)
		if n, _ := fresh.UnusedRecoveryCodes(ctx, r.users[0].ID); n != 2 {
			t.Errorf("recovery codes made after the first run = %d after a repeat, want 2", n)
		}
		if used, _ := fresh.UseRecoveryCode(ctx, r.users[0].ID, made[0], time.Now()); !used {
			t.Error("a recovery code made under the new key was refused after a repeated run")
		}
		for _, c := range again.Organizations {
			if c.Variables != 0 {
				t.Errorf("third run, organization %s = %+v, want nothing re-encrypted", c.OrgID, c)
			}
		}
		if skipped := skippedVariables(again); skipped != 2 {
			t.Errorf("the third run skipped %d variables, want 2", skipped)
		}
	})
}

func TestRotationDoesNotOverwriteAnEnrolmentMadeDuringTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRotationFixture(t)
	cy, _, err := r.st.CreateUser(ctx, store.NewUser{Email: "cy@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	const before, during = "JBSWY3DPEHPK3PXP", "KRSXG5CTMVRXEZLU"
	if err := r.st.StartTOTPEnrolment(ctx, cy.ID, during, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}
	conn := connect(t, r.dsn)
	var sealedDuring []byte
	if err := conn.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, cy.ID).
		Scan(&sealedDuring); err != nil {
		t.Fatalf("read ciphertext: %v", err)
	}
	if err := r.st.StartTOTPEnrolment(ctx, cy.ID, before, time.Now()); err != nil {
		t.Fatalf("StartTOTPEnrolment: %v", err)
	}

	// The running hub holds the row while the rotation reads it, then
	// replaces the secret, as a started enrolment does.
	hub, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := hub.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, cy.ID); err != nil {
		t.Fatalf("lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.st.RotateSecretsKey(ctx, r.second)
		done <- err
	}()
	waitForLockWait(t, r.dsn)
	if _, err := hub.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = $2 WHERE id = $1`, cy.ID, sealedDuring); err != nil {
		t.Fatalf("replace the secret: %v", err)
	}
	if err := hub.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	got, err := openWithKey(t, r.dsn, r.second).TOTPSecret(ctx, cy.ID)
	if err != nil || got != during {
		t.Errorf("the secret after the rotation = %q, %v; want the one made during the run, %q", got, err, during)
	}
}

// waitForLockWait returns once a statement in this test's own database waits
// on a lock; each test has a database of its own.
func waitForLockWait(t *testing.T, dsn string) {
	t.Helper()
	ctx := context.Background()
	probe := connect(t, dsn)
	for deadline := time.Now().Add(10 * time.Second); ; {
		var waiting int
		if err := probe.QueryRow(ctx, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND datname = current_database() AND pid <> pg_backend_pid()`).
			Scan(&waiting); err != nil {
			t.Fatalf("probe: %v", err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waited on a lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRotationLetsARecoveryCodeInsertThrough(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRotationFixture(t)
	conn := connect(t, r.dsn)
	var victim, blocker string
	if err := conn.QueryRow(ctx, `SELECT MIN(id), MAX(id) FROM users WHERE totp_secret_ciphertext IS NOT NULL`).
		Scan(&victim, &blocker); err != nil || victim == blocker {
		t.Fatalf("pick users: %q %q %v", victim, blocker, err)
	}
	// The rotation locks the rows in id order, so it holds the victim's by the
	// time it waits on the blocker's.
	hold, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := hold.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, blocker); err != nil {
		t.Fatalf("lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.st.RotateSecretsKey(ctx, r.second)
		done <- err
	}()
	waitForLockWait(t, r.dsn)
	insert, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := openWithKey(t, r.dsn, r.first).ReplaceRecoveryCodes(insert, victim, []string{"cccccccccccccccc"}); err != nil {
		t.Errorf("a recovery code insert while the rotation held the users rows: %v", err)
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
}

func TestSessionWithoutSecondFactor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	if secret, err := f.st.CreateSessionWithoutSecondFactor(ctx, f.ann.ID, time.Hour, "", ""); err != nil || secret == "" {
		t.Fatalf("a session for a user with no second factor = %q, %v", secret, err)
	}
	f.enrol(t, f.bo, "JBSWY3DPEHPK3PXP", 1, "aaaaaaaaaaaaaaaa")
	if _, err := f.st.CreateSessionWithoutSecondFactor(ctx, f.bo.ID, time.Hour, "", ""); !errors.Is(err, store.ErrTwoFactorEnabled) {
		t.Errorf("a session for a user with a second factor = %v, want ErrTwoFactorEnabled", err)
	}

	t.Run("one racing a confirmation does not outlive it", func(t *testing.T) {
		cy, _, err := f.st.CreateUser(ctx, store.NewUser{Email: "cy@example.com"})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		if err := f.st.StartTOTPEnrolment(ctx, cy.ID, "JBSWY3DPEHPK3PXP", time.Now()); err != nil {
			t.Fatalf("StartTOTPEnrolment: %v", err)
		}
		conn := connect(t, f.dsn)
		confirm, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := confirm.Exec(ctx, `UPDATE users SET totp_enabled = TRUE WHERE id = $1`, cy.ID); err != nil {
			t.Fatalf("enable: %v", err)
		}
		result := make(chan error, 1)
		go func() {
			_, err := f.st.CreateSessionWithoutSecondFactor(ctx, cy.ID, time.Hour, "", "")
			result <- err
		}()
		waitForLockWait(t, f.dsn)
		if _, err := confirm.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, cy.ID); err != nil {
			t.Fatalf("delete sessions: %v", err)
		}
		if err := confirm.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		if err := <-result; !errors.Is(err, store.ErrTwoFactorEnabled) {
			t.Errorf("the password-only session racing the confirmation = %v, want ErrTwoFactorEnabled", err)
		}
		if sessions, _ := f.st.SessionsForUser(ctx, cy.ID); len(sessions) != 0 {
			t.Errorf("%d sessions outlived the confirmation", len(sessions))
		}
	})
}

func TestConfirmTOTPEndsSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTwoFactorFixture(t)
	for _, tc := range []struct {
		name      string
		keepFirst bool
	}{{"keeping one", true}, {"keeping none", false}} {
		t.Run(tc.name, func(t *testing.T) {
			u, _, err := f.st.CreateUser(ctx, store.NewUser{Email: strings.ReplaceAll(tc.name, " ", "-") + "@example.com"})
			if err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			if err := f.st.StartTOTPEnrolment(ctx, u.ID, "JBSWY3DPEHPK3PXP", time.Now()); err != nil {
				t.Fatalf("StartTOTPEnrolment: %v", err)
			}
			first, _ := f.st.CreateSession(ctx, u.ID, time.Hour, "", "")
			second, _ := f.st.CreateSession(ctx, u.ID, time.Hour, "", "")
			keep := ""
			if tc.keepFirst {
				keep = first
			}
			if err := f.st.ConfirmTOTP(ctx, u.ID, 1, []string{"aaaaaaaaaaaaaaaa"}, keep); err != nil {
				t.Fatalf("ConfirmTOTP: %v", err)
			}
			_, errFirst := f.st.SessionUser(ctx, first)
			_, errSecond := f.st.SessionUser(ctx, second)
			if !errors.Is(errSecond, store.ErrNotFound) || (errFirst == nil) != tc.keepFirst {
				t.Errorf("sessions after confirming: first %v, second %v; keepFirst=%t", errFirst, errSecond, tc.keepFirst)
			}
		})
	}
}

func TestRotationWithTheKeyInUseKeepsTheRecoveryCodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRotationFixture(t)

	rotation, err := r.st.RotateSecretsKey(ctx, r.first)
	if err != nil {
		t.Fatalf("RotateSecretsKey with the key in use: %v", err)
	}
	if rotation.Users != 0 || rotation.SkippedUsers != 2 || rotation.RecoveryCodes != 0 {
		t.Errorf("rotation = %+v, want nothing rotated and no recovery code deleted", rotation)
	}
	if n, _ := r.st.UnusedRecoveryCodes(ctx, r.users[0].ID); n != 5 {
		t.Errorf("unused recovery codes = %d, want 5", n)
	}
}

// skippedVariables is how many variables a rotation found already rotated.
func skippedVariables(r store.Rotation) int {
	n := 0
	for _, c := range r.Organizations {
		n += c.SkippedVariables
	}
	return n
}
