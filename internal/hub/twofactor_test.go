package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/totp"
)

// syncBuffer is a log destination a test reads while the service writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// tfx is a hub with a secrets key, two organizations and the people a
// second-factor test needs, on a clock the test moves.
type tfx struct {
	t      *testing.T
	dsn    string
	key    string
	st     *store.Store
	svc    *Service
	clk    *clock
	log    *syncBuffer
	orgA   model.Organization
	orgB   model.Organization
	people map[string]*person
}

// person is a user and the password CreateUser returned for them.
type person struct {
	user     model.User
	password string
}

func newTFX(t *testing.T) *tfx {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random: %v", err)
	}
	dsn := storetest.DSN(t)
	f := &tfx{t: t, dsn: dsn, key: base64.StdEncoding.EncodeToString(raw), clk: &clock{now: base}, log: &syncBuffer{},
		people: map[string]*person{}}
	f.st = f.open(t, f.key)
	ctx := context.Background()
	var err error
	if f.orgA, err = f.st.AddOrganization(ctx, "alpha"); err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if f.orgB, err = f.st.AddOrganization(ctx, "beta"); err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	f.svc = f.service(f.st, false)
	return f
}

// open opens a store on the fixture's database with key installed, or none.
func (f *tfx) open(t *testing.T, key string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), f.dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if key != "" {
		if err := st.UseSecretsKey(key); err != nil {
			t.Fatalf("UseSecretsKey: %v", err)
		}
	}
	return st
}

// service is a Service over st on the fixture's clock and log.
func (f *tfx) service(st *store.Store, require bool) *Service {
	logger := slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return New(st, Config{Clock: f.clk.Now, Logger: logger, RequireTwoFactor: require,
		PublicURL: "https://hub.example.com:8443"}, nil)
}

// add creates a user, optionally a member of organizations with a role each.
func (f *tfx) add(name string, admin bool, memberships map[string]model.Role) *person {
	f.t.Helper()
	ctx := context.Background()
	user, password, err := f.st.CreateUser(ctx, store.NewUser{Email: name + "@example.com", IsAdmin: admin})
	if err != nil {
		f.t.Fatalf("CreateUser: %v", err)
	}
	for orgID, role := range memberships {
		if _, err := f.st.AddMembership(ctx, orgID, user.ID, role); err != nil {
			f.t.Fatalf("AddMembership: %v", err)
		}
	}
	p := &person{user: user, password: password}
	f.people[name] = p
	return p
}

// viewer is who a signed-in person is, in the organization with this role.
func (f *tfx) viewer(p *person, org model.Organization, role model.Role) Viewer {
	f.t.Helper()
	user, err := f.st.UserByID(context.Background(), p.user.ID)
	if err != nil {
		f.t.Fatalf("UserByID: %v", err)
	}
	return Viewer{User: user, Organizations: []model.Organization{org}, Current: org, Role: role}
}

// code is the TOTP code for secret at the fixture's clock.
func (f *tfx) code(secret string) string {
	f.t.Helper()
	code, err := totp.Code(secret, totp.Step(f.clk.Now()))
	if err != nil {
		f.t.Fatalf("totp.Code: %v", err)
	}
	return code
}

// next moves the clock one step on and returns the code for it, which is a
// code no earlier use can have taken.
func (f *tfx) next(secret string) string {
	f.clk.advance(totp.StepSeconds * time.Second)
	return f.code(secret)
}

// enrol takes a person through enrolment and returns their secret and recovery
// codes. The clock ends one step on, so the next f.code is a fresh one.
func (f *tfx) enrol(p *person, org model.Organization, role model.Role) (string, []string) {
	f.t.Helper()
	ctx := context.Background()
	e, err := f.svc.StartEnrolment(ctx, f.viewer(p, org, role), p.password)
	if err != nil {
		f.t.Fatalf("StartEnrolment: %v", err)
	}
	codes, err := f.svc.ConfirmEnrolment(ctx, f.viewer(p, org, role), "", f.code(e.Secret))
	if err != nil {
		f.t.Fatalf("ConfirmEnrolment: %v", err)
	}
	f.clk.advance(totp.StepSeconds * time.Second)
	return e.Secret, codes
}

// events lists one kind of event in an organization.
func (f *tfx) events(org model.Organization, kind string) []model.Event {
	f.t.Helper()
	events, err := f.st.Org(org.ID).Events(context.Background(), store.EventFilter{Kind: kind})
	if err != nil {
		f.t.Fatalf("Events: %v", err)
	}
	return events
}

// signInPending signs a person in and returns the pending cookie, failing if
// anything else came back.
func (f *tfx) signInPending(p *person) string {
	f.t.Helper()
	res, err := f.svc.SignIn(context.Background(), p.user.Email, p.password, "203.0.113.5", "test")
	if err != nil || res.Pending == "" || res.Session != "" {
		f.t.Fatalf("SignIn = %+v, %v; want a pending sign-in and no session", res, err)
	}
	return res.Pending
}

func (f *tfx) sessions(p *person) int {
	f.t.Helper()
	sessions, err := f.st.SessionsForUser(context.Background(), p.user.ID)
	if err != nil {
		f.t.Fatalf("SessionsForUser: %v", err)
	}
	return len(sessions)
}

func TestSignInOpensAPendingSignInForAnEnrolledUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)

	cookie := f.signInPending(ann)
	if n := f.sessions(ann); n != 0 {
		t.Errorf("a pending sign-in opened %d sessions, want 0", n)
	}
	if _, err := f.svc.Viewer(ctx, cookie, ""); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("Viewer resolved a pending cookie: %v", err)
	}
	info, err := f.svc.Pending(ctx, cookie)
	if err != nil || info.Email != ann.user.Email || info.Enrol {
		t.Errorf("Pending = %+v, %v; want ann asked for a code", info, err)
	}

	t.Run("a wrong password opens nothing", func(t *testing.T) {
		if _, err := f.svc.SignIn(ctx, ann.user.Email, "not the password", "", ""); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("SignIn with a wrong password = %v, want ErrUnauthorized", err)
		}
	})
	t.Run("the pending sign-in expires after ten minutes", func(t *testing.T) {
		f.clk.advance(pendingTTL + time.Second)
		if _, err := f.svc.Pending(ctx, cookie); !errors.Is(err, ErrNoPendingSignIn) {
			t.Errorf("Pending after ten minutes = %v, want ErrNoPendingSignIn", err)
		}
		if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrNoPendingSignIn) {
			t.Errorf("SecondStep after ten minutes = %v, want ErrNoPendingSignIn", err)
		}
	})
	t.Run("the fifth wrong code ends it", func(t *testing.T) {
		cookie := f.signInPending(ann)
		for i := range 5 {
			if _, err := f.svc.SecondStep(ctx, cookie, "000000", "", ""); !errors.Is(err, ErrCodeInvalid) {
				t.Fatalf("wrong code %d = %v, want ErrCodeInvalid", i+1, err)
			}
		}
		if _, err := f.svc.SecondStep(ctx, cookie, f.next(secret), "", ""); !errors.Is(err, ErrNoPendingSignIn) {
			t.Errorf("a correct code after five wrong ones = %v, want ErrNoPendingSignIn", err)
		}
	})
	t.Run("a deactivated user is refused at the second step", func(t *testing.T) {
		f.clk.advance(time.Hour) // past the lock the previous case started
		cookie := f.signInPending(ann)
		conn, err := pgx.Connect(ctx, f.dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `UPDATE users SET active = FALSE WHERE id = $1`, ann.user.ID); err != nil {
			t.Fatalf("deactivate: %v", err)
		}
		if _, err := f.svc.SecondStep(ctx, cookie, f.next(secret), "", ""); !errors.Is(err, ErrNoPendingSignIn) {
			t.Errorf("SecondStep for a deactivated user = %v, want ErrNoPendingSignIn", err)
		}
	})
}

func TestSecondStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner, f.orgB.ID: model.RoleViewer})
	secret, recovery := f.enrol(ann, f.orgA, model.RoleOwner)

	t.Run("a correct code opens the session and records the address", func(t *testing.T) {
		cookie := f.signInPending(ann)
		session, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "198.51.100.7", "agent/1")
		if err != nil || session == "" {
			t.Fatalf("SecondStep = %q, %v", session, err)
		}
		sessions, _ := f.st.SessionsForUser(ctx, ann.user.ID)
		if len(sessions) != 1 || sessions[0].IP != "198.51.100.7" || sessions[0].UserAgent != "agent/1" {
			t.Errorf("sessions = %+v, want one from 198.51.100.7", sessions)
		}
		if _, err := f.svc.Viewer(ctx, session, ""); err != nil {
			t.Errorf("Viewer of the new session: %v", err)
		}
		if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrNoPendingSignIn) {
			t.Errorf("the pending sign-in survived becoming a session: %v", err)
		}
	})
	t.Run("a replayed code is refused", func(t *testing.T) {
		code := f.next(secret)
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), code, "", ""); err != nil {
			t.Fatalf("the first use: %v", err)
		}
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), code, "", ""); !errors.Is(err, ErrCodeInvalid) {
			t.Errorf("the same code again = %v, want ErrCodeInvalid", err)
		}
	})
	t.Run("a code one step out is accepted", func(t *testing.T) {
		f.clk.advance(2 * totp.StepSeconds * time.Second)
		late, _ := totp.Code(secret, totp.Step(f.clk.Now())+1)
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), late, "", ""); err != nil {
			t.Errorf("a code from the next step = %v, want it accepted", err)
		}
	})
	t.Run("a recovery code works once", func(t *testing.T) {
		typed := strings.ToUpper(recovery[0])
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), typed, "", ""); err != nil {
			t.Fatalf("a recovery code typed in capitals = %v", err)
		}
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), recovery[0], "", ""); !errors.Is(err, ErrCodeInvalid) {
			t.Errorf("the same recovery code again = %v, want ErrCodeInvalid", err)
		}
	})
	t.Run("a correct value clears the failure count", func(t *testing.T) {
		// The refused recovery code above counted once; this is the second.
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), "111111", "", ""); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("a wrong code = %v", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Failures != 2 {
			t.Fatalf("failures = %d, want 2 before the correct code", tf.Failures)
		}
		// The code one step ahead above took the next step; move past it.
		f.clk.advance(2 * totp.StepSeconds * time.Second)
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), f.next(secret), "", ""); err != nil {
			t.Fatalf("a correct code after wrong ones: %v", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Failures != 0 {
			t.Errorf("failures = %d, want 0", tf.Failures)
		}
	})
}

func TestWrongCodesLockTheSecondStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner, f.orgB.ID: model.RoleViewer})
	lonely := f.add("lonely", false, nil)
	secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
	const wrong = "246810"

	// Three wrong codes on one pending sign-in and two on another: the count is
	// the user's, not the pending sign-in's.
	first, second := f.signInPending(ann), f.signInPending(ann)
	for i, cookie := range []string{first, first, first, second, second} {
		if _, err := f.svc.SecondStep(ctx, cookie, wrong, "203.0.113.9", ""); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("wrong code %d = %v, want ErrCodeInvalid", i+1, err)
		}
	}
	lockedAt := f.clk.Now()
	for _, org := range []model.Organization{f.orgA, f.orgB} {
		events := f.events(org, model.EventTwoFactorLocked)
		if len(events) != 1 {
			t.Fatalf("organization %s has %d two_factor_locked events, want 1", org.Name, len(events))
		}
		if events[0].Subject != ann.user.Email || events[0].Severity != model.Warning ||
			!strings.Contains(events[0].Message, "after 5 wrong codes") {
			t.Errorf("event = %+v", events[0])
		}
	}
	tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID)
	if !tf.LockedUntil.Equal(lockedAt.Add(15 * time.Minute).Truncate(time.Microsecond)) {
		t.Errorf("locked until %v, want 15 minutes after %v", tf.LockedUntil, lockedAt)
	}

	t.Run("a correct code during the lock is refused and not counted", func(t *testing.T) {
		cookie := f.signInPending(ann)
		if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrSecondStepLocked) {
			t.Fatalf("a correct code during the lock = %v, want ErrSecondStepLocked", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Failures != 5 {
			t.Errorf("failures = %d, want it still 5", tf.Failures)
		}
		if _, err := f.svc.Pending(ctx, cookie); err != nil {
			t.Errorf("a refused request ended the pending sign-in: %v", err)
		}
	})
	t.Run("the lock survives a fresh service", func(t *testing.T) {
		fresh := f.service(f.open(t, f.key), false)
		cookie := fresh.openPending(ann.user.ID)
		if _, err := fresh.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrSecondStepLocked) {
			t.Errorf("SecondStep on a fresh service = %v, want ErrSecondStepLocked", err)
		}
	})
	t.Run("after the lock a correct code is accepted", func(t *testing.T) {
		f.clk.advance(15*time.Minute + time.Second)
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), f.code(secret), "", ""); err != nil {
			t.Errorf("a correct code after the lock = %v", err)
		}
	})
	t.Run("the log has the email and the address and not the value", func(t *testing.T) {
		out := f.log.String()
		if !strings.Contains(out, "second factor refused") || !strings.Contains(out, ann.user.Email) ||
			!strings.Contains(out, "203.0.113.9") {
			t.Errorf("the log lacks the refusal, the email or the address:\n%s", out)
		}
		for _, secretValue := range []string{wrong, secret} {
			if strings.Contains(out, secretValue) {
				t.Errorf("the log holds %q", secretValue)
			}
		}
	})
	t.Run("a user in no organization is recorded in default", func(t *testing.T) {
		secret, _ := f.enrol(lonely, model.Organization{}, "")
		for range 5 {
			if _, err := f.svc.SecondStep(ctx, f.signInPending(lonely), "135791", "", ""); !errors.Is(err, ErrCodeInvalid) {
				t.Fatalf("wrong code: %v", err)
			}
		}
		def := model.Organization{ID: store.DefaultOrgID}
		if events := f.events(def, model.EventTwoFactorLocked); len(events) != 1 || events[0].Subject != lonely.user.Email {
			t.Errorf("default organization events = %+v, want one for lonely", events)
		}
		_ = secret
	})
}

// TestEnrolmentOnceTheKeyWasRetired is a hub in wrapped mode that runs on while its data keys go.
func TestEnrolmentOnceTheKeyWasRetired(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	v := f.viewer(ann, f.orgA, model.RoleViewer)
	fileKey := make([]byte, 32)
	if _, err := rand.Read(fileKey); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AdoptKeyFile(ctx, fileKey, f.key); err != nil {
		t.Fatal(err)
	}
	wrapped := f.open(t, "")
	if err := wrapped.UseKeyFiles(ctx, fileKey); err != nil {
		t.Fatal(err)
	}
	svc := f.service(wrapped, false)
	e, err := svc.StartEnrolment(ctx, v, ann.password)
	if err != nil {
		t.Fatalf("StartEnrolment: %v", err)
	}
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `DELETE FROM secrets_keys`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmEnrolment(ctx, v, "", f.code(e.Secret)); !errors.Is(err, ErrNoSecretsKey) {
		t.Errorf("ConfirmEnrolment = %v, want ErrNoSecretsKey", err)
	}
	if _, err := svc.StartEnrolment(ctx, v, ann.password); !errors.Is(err, ErrNoSecretsKey) {
		t.Errorf("StartEnrolment = %v, want ErrNoSecretsKey", err)
	}
}

func TestEnrolment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	v := f.viewer(ann, f.orgA, model.RoleViewer)

	t.Run("the password is needed to start", func(t *testing.T) {
		if _, err := f.svc.StartEnrolment(ctx, v, "wrong"); !errors.Is(err, ErrPasswordWrong) {
			t.Fatalf("StartEnrolment with a wrong password = %v, want ErrPasswordWrong", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.HasSecret {
			t.Error("a wrong password still stored a secret")
		}
	})
	t.Run("a hub with no key refuses", func(t *testing.T) {
		keyless := f.service(f.open(t, ""), false)
		if _, err := keyless.StartEnrolment(ctx, v, ann.password); !errors.Is(err, ErrNoSecretsKey) {
			t.Errorf("StartEnrolment with no key = %v, want ErrNoSecretsKey", err)
		}
	})
	e, err := f.svc.StartEnrolment(ctx, v, ann.password)
	if err != nil {
		t.Fatalf("StartEnrolment: %v", err)
	}
	if want := "otpauth://totp/hub.example.com:ann@example.com?secret=" + e.Secret + "&issuer=hub.example.com"; e.URI != want {
		t.Errorf("URI = %q, want %q", e.URI, want)
	}

	t.Run("an unconfirmed enrolment gates no sign-in", func(t *testing.T) {
		res, err := f.svc.SignIn(ctx, ann.user.Email, ann.password, "", "")
		if err != nil || res.Session == "" || res.Pending != "" {
			t.Errorf("SignIn with an unconfirmed secret = %+v, %v; want a session", res, err)
		}
	})
	t.Run("a wrong code confirms nothing", func(t *testing.T) {
		if _, err := f.svc.ConfirmEnrolment(ctx, v, "", "000000"); !errors.Is(err, ErrCodeInvalid) {
			t.Errorf("ConfirmEnrolment with a wrong code = %v, want ErrCodeInvalid", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Enabled {
			t.Error("a wrong code enabled the second factor")
		}
	})
	t.Run("a correct code enables it and ends the other sessions", func(t *testing.T) {
		keep, _ := f.st.CreateSession(ctx, ann.user.ID, time.Hour, "", "")
		if _, err := f.st.CreateSession(ctx, ann.user.ID, time.Hour, "", ""); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		codes, err := f.svc.ConfirmEnrolment(ctx, v, keep, f.code(e.Secret))
		if err != nil || len(codes) != totp.RecoveryCodes {
			t.Fatalf("ConfirmEnrolment = %d codes, %v; want %d", len(codes), err, totp.RecoveryCodes)
		}
		if len(codes[0]) != 19 || codes[0][4] != '-' {
			t.Errorf("recovery code %q is not shown as xxxx-xxxx-xxxx-xxxx", codes[0])
		}
		sessions, _ := f.st.SessionsForUser(ctx, ann.user.ID)
		if len(sessions) != 1 {
			t.Errorf("%d sessions left, want only the one the request used", len(sessions))
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); !tf.Enabled || tf.LastStep != totp.Step(f.clk.Now()) {
			t.Errorf("TwoFactorOf = %+v, want enabled at the confirming step", tf)
		}
	})
	t.Run("the confirming code is refused at the next sign-in", func(t *testing.T) {
		if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), f.code(e.Secret), "", ""); !errors.Is(err, ErrCodeInvalid) {
			t.Errorf("the confirming code at sign-in = %v, want ErrCodeInvalid", err)
		}
	})
	t.Run("starting while enabled is refused", func(t *testing.T) {
		if _, err := f.svc.StartEnrolment(ctx, f.viewer(ann, f.orgA, model.RoleViewer), ann.password); !errors.Is(err, ErrAlreadyEnrolled) {
			t.Errorf("StartEnrolment while enabled = %v, want ErrAlreadyEnrolled", err)
		}
	})
}

func TestEnrolmentExpires(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	v := f.viewer(ann, f.orgA, model.RoleViewer)
	e, err := f.svc.StartEnrolment(ctx, v, ann.password)
	if err != nil {
		t.Fatalf("StartEnrolment: %v", err)
	}
	f.clk.advance(11 * time.Minute)
	if _, err := f.svc.ConfirmEnrolment(ctx, v, "", f.code(e.Secret)); !errors.Is(err, ErrEnrolmentExpired) {
		t.Fatalf("a correct code at eleven minutes = %v, want ErrEnrolmentExpired", err)
	}
	if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Enabled || tf.HasSecret || !tf.StartedAt.IsZero() {
		t.Errorf("TwoFactorOf after expiry = %+v, want the secret cleared", tf)
	}
}

func TestPendingEnrolmentUnderTheRequirement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	f.svc = f.service(f.st, true)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	res, err := f.svc.SignIn(ctx, ann.user.Email, ann.password, "", "")
	if err != nil || res.Pending == "" || !res.Enrol || res.Session != "" {
		t.Fatalf("SignIn = %+v, %v; want a pending sign-in that enrols", res, err)
	}
	if _, err := f.svc.SecondStep(ctx, res.Pending, "123456", "", ""); !errors.Is(err, ErrNoPendingSignIn) {
		t.Errorf("SecondStep for a user with no second factor = %v, want ErrNoPendingSignIn", err)
	}
	e, err := f.svc.StartPendingEnrolment(ctx, res.Pending)
	if err != nil {
		t.Fatalf("StartPendingEnrolment: %v", err)
	}
	if _, _, err := f.svc.ConfirmPendingEnrolment(ctx, res.Pending, "000000", "", ""); !errors.Is(err, ErrCodeInvalid) {
		t.Errorf("ConfirmPendingEnrolment with a wrong code = %v, want ErrCodeInvalid", err)
	}
	if f.sessions(ann) != 0 {
		t.Fatal("a wrong code opened a session")
	}
	session, codes, err := f.svc.ConfirmPendingEnrolment(ctx, res.Pending, f.code(e.Secret), "198.51.100.1", "ua")
	if err != nil || session == "" || len(codes) != totp.RecoveryCodes {
		t.Fatalf("ConfirmPendingEnrolment = %q, %d codes, %v", session, len(codes), err)
	}
	if _, err := f.svc.Viewer(ctx, session, ""); err != nil {
		t.Errorf("the session the enrolment opened: %v", err)
	}
	if _, err := f.svc.Pending(ctx, res.Pending); !errors.Is(err, ErrNoPendingSignIn) {
		t.Errorf("the pending sign-in outlived its enrolment: %v", err)
	}
}

func TestPendingEnrolmentEndsTheSessionsOpenedBefore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	old, err := f.svc.SignIn(ctx, ann.user.Email, ann.password, "", "")
	if err != nil || old.Session == "" {
		t.Fatalf("SignIn before the requirement = %+v, %v; want a session", old, err)
	}

	f.svc = f.service(f.st, true)
	pending := f.signInPending(ann)
	e, err := f.svc.StartPendingEnrolment(ctx, pending)
	if err != nil {
		t.Fatalf("StartPendingEnrolment: %v", err)
	}
	session, _, err := f.svc.ConfirmPendingEnrolment(ctx, pending, f.code(e.Secret), "", "")
	if err != nil {
		t.Fatalf("ConfirmPendingEnrolment: %v", err)
	}
	if _, err := f.svc.Viewer(ctx, old.Session, ""); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("the password-only session opened before the enrolment = %v, want ErrUnauthorized", err)
	}
	if _, err := f.svc.Viewer(ctx, session, ""); err != nil {
		t.Errorf("the session the enrolment opened: %v", err)
	}
	if n := f.sessions(ann); n != 1 {
		t.Errorf("sessions after the enrolment = %d, want 1", n)
	}
}

func TestPasswordOnlySignInDoesNotOpenASessionForAnEnrolledUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	stale := ann.user // read before the person enrolled, as AuthenticateUser's row is
	f.enrol(ann, f.orgA, model.RoleOwner)
	res, err := f.svc.afterPassword(ctx, stale, "", "")
	if err != nil || res.Session != "" || res.Pending == "" {
		t.Fatalf("afterPassword = %+v, %v; want a pending sign-in and no session", res, err)
	}
	if n := f.sessions(ann); n != 0 {
		t.Errorf("%d sessions after a password-only sign-in for an enrolled user, want 0", n)
	}
}

func TestReservingTheSixthAttemptKeepsThePendingSignIn(t *testing.T) {
	t.Parallel()
	f := newTFX(t)
	cookie := f.svc.openPending("u")
	for range pendingMaxWrong {
		if reserved, _ := f.svc.reservePending(cookie); !reserved {
			t.Fatal("an attempt within the budget was refused")
		}
	}
	if reserved, gone := f.svc.reservePending(cookie); reserved || gone {
		t.Fatalf("a sixth attempt: reserved = %v, gone = %v; want both false", reserved, gone)
	}
	f.svc.releasePending(cookie)
	if reserved, _ := f.svc.reservePending(cookie); !reserved {
		t.Error("the sign-in was ended by a refused sixth attempt, though the others were released")
	}
}

func TestASecondStepBeyondTheReservedBudgetKeepsTheSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
	cookie := f.signInPending(ann)
	for range pendingMaxWrong {
		if reserved, _ := f.svc.reservePending(cookie); !reserved {
			t.Fatal("an attempt within the budget was refused")
		}
	}
	if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrSecondStepLocked) {
		t.Fatalf("a post beyond the reserved budget: %v, want ErrSecondStepLocked", err)
	}
	for range pendingMaxWrong {
		f.svc.releasePending(cookie)
	}
	if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); err != nil {
		t.Errorf("the sign-in after the reserved attempts were released: %v", err)
	}
}

func TestASecondStepForAGonePendingSignInIsNotLocked(t *testing.T) {
	t.Parallel()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	f.enrol(ann, f.orgA, model.RoleOwner)
	closed := f.signInPending(ann)
	f.svc.closePending(closed)
	tests := []struct {
		name   string
		cookie string
	}{
		{"a cookie that was never issued", "no-such-cookie"},
		{"a pending sign-in that was ended", closed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if reserved, gone := f.svc.reservePending(tc.cookie); reserved || !gone {
				t.Errorf("reservePending = reserved %v, gone %v; want gone only", reserved, gone)
			}
		})
	}
}

func TestAFailureAfterTheCodeVerifiedGivesBackOnlyWhatIsHeld(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// triggers make the store fail at one step; the users one may also stand in for a concurrent reservation.
		triggers     []string
		wantFailures int
	}{
		{
			"clearing the failures fails",
			// Only the first such update fails, so the release that follows can run; a sequence outlives the rollback.
			[]string{`CREATE SEQUENCE once`,
				`CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN IF nextval('once') = 1 THEN RAISE 'refused'; END IF; RETURN NEW; END $$`,
				`CREATE TRIGGER fail BEFORE UPDATE ON users FOR EACH ROW
					WHEN (NEW.totp_failures = 0 AND OLD.totp_failures > 0) EXECUTE FUNCTION fail()`},
			0,
		},
		{
			"creating the session fails after another request reserved an attempt",
			[]string{`CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$`,
				`CREATE TRIGGER fail BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION fail()`,
				`CREATE SEQUENCE once`,
				`CREATE FUNCTION other() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN IF nextval('once') = 1 THEN NEW.totp_failures := 1; END IF; RETURN NEW; END $$`,
				`CREATE TRIGGER other BEFORE UPDATE ON users FOR EACH ROW
					WHEN (NEW.totp_failures = 0 AND OLD.totp_failures > 0) EXECUTE FUNCTION other()`},
			1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newTFX(t)
			ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
			secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
			cookie := f.signInPending(ann)
			conn, err := pgx.Connect(ctx, f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(ctx)
			for _, q := range tt.triggers {
				if _, err := conn.Exec(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			if _, err := f.svc.SecondStep(ctx, cookie, f.code(secret), "", ""); err == nil {
				t.Fatal("SecondStep succeeded with the store failing")
			}
			f.svc.pendingMu.Lock()
			wrong := f.svc.pending[pendingKey(cookie)].wrong
			f.svc.pendingMu.Unlock()
			if wrong != 0 {
				t.Errorf("the pending sign-in holds %d attempts, want 0", wrong)
			}
			if tf, err := f.st.TwoFactorOf(ctx, ann.user.ID); err != nil || tf.Failures != tt.wantFailures {
				t.Errorf("failures = %d (%v), want %d", tf.Failures, err, tt.wantFailures)
			}
		})
	}
}

func TestStoreErrorsInASecondStepDoNotLeakReservations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
	// A store with no secrets key cannot open the secret, so takeCode fails for a TOTP code.
	broken := f.service(f.open(t, ""), false)
	cookie := broken.openPending(ann.user.ID)
	for i := range pendingMaxWrong {
		if _, err := broken.SecondStep(ctx, cookie, f.code(secret), "", ""); !errors.Is(err, ErrNoSecretsKey) {
			t.Fatalf("attempt %d = %v, want ErrNoSecretsKey", i+1, err)
		}
	}
	if tf, err := f.st.TwoFactorOf(ctx, ann.user.ID); err != nil || tf.Failures != 0 || !tf.LockedUntil.IsZero() {
		t.Fatalf("after %d store errors: failures %d, locked until %v, err %v; want 0, none",
			pendingMaxWrong, tf.Failures, tf.LockedUntil, err)
	}
	broken.st = f.st
	if _, err := broken.SecondStep(ctx, cookie, f.code(secret), "", ""); err != nil {
		t.Errorf("a right code after %d store errors = %v, want a session", pendingMaxWrong, err)
	}
}

func TestParallelWrongCodesVerifyAtMostTheBudget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
	cookie := f.signInPending(ann)
	const parallel = 20
	results := make(chan error, parallel)
	start := make(chan struct{})
	for range parallel {
		go func() {
			<-start
			_, err := f.svc.SecondStep(ctx, cookie, "246810", "", "")
			results <- err
		}()
	}
	close(start)
	checked := 0
	for range parallel {
		if err := <-results; errors.Is(err, ErrCodeInvalid) {
			checked++
		}
	}
	if checked > pendingMaxWrong {
		t.Errorf("%d parallel wrong codes were verified on one pending sign-in, want at most %d", checked, pendingMaxWrong)
	}
	tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID)
	if tf.Failures > pendingMaxWrong {
		t.Errorf("failures = %d, want at most %d", tf.Failures, pendingMaxWrong)
	}
	if _, err := f.svc.SecondStep(ctx, f.signInPending(ann), f.code(secret), "", ""); !errors.Is(err, ErrSecondStepLocked) {
		t.Errorf("a correct code after the lock = %v, want ErrSecondStepLocked", err)
	}
}

func TestTheRequirement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	member := f.add("member", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	operator := f.add("operator", true, nil)
	enrolled := f.add("enrolled", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	secret, _ := f.enrol(enrolled, f.orgA, model.RoleViewer)

	t.Run("with it off a person with no second factor signs in with a password", func(t *testing.T) {
		res, err := f.svc.SignIn(ctx, member.user.Email, member.password, "", "")
		if err != nil || res.Session == "" || res.Pending != "" {
			t.Errorf("SignIn = %+v, %v; want a session", res, err)
		}
	})
	t.Run("with it off an enrolled person is still asked", func(t *testing.T) {
		res, err := f.svc.SignIn(ctx, enrolled.user.Email, enrolled.password, "", "")
		if err != nil || res.Pending == "" || res.Enrol {
			t.Errorf("SignIn = %+v, %v; want a pending sign-in asking for a code", res, err)
		}
		_ = secret
	})

	old, err := f.svc.SignIn(ctx, member.user.Email, member.password, "", "")
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	oldOperator, err := f.svc.SignIn(ctx, operator.user.Email, operator.password, "", "")
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	strict := f.service(f.st, true)
	t.Run("a session from before the requirement stops working", func(t *testing.T) {
		if _, err := strict.Viewer(ctx, old.Session, ""); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("Viewer with the requirement on = %v, want ErrUnauthorized", err)
		}
		if _, err := f.svc.Viewer(ctx, old.Session, ""); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("the refused session was not ended: %v", err)
		}
	})
	t.Run("the platform operator is not exempt", func(t *testing.T) {
		if _, err := strict.Viewer(ctx, oldOperator.Session, ""); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("Viewer of the platform operator = %v, want ErrUnauthorized", err)
		}
		res, err := strict.SignIn(ctx, operator.user.Email, operator.password, "", "")
		if err != nil || res.Pending == "" || !res.Enrol {
			t.Errorf("SignIn of the platform operator = %+v, %v; want enrolment", res, err)
		}
	})
	t.Run("an enrolled person's session still works", func(t *testing.T) {
		session, err := strict.SecondStep(ctx, strict.openPending(enrolled.user.ID), f.next(secret), "", "")
		if err != nil {
			t.Fatalf("SecondStep: %v", err)
		}
		if _, err := strict.Viewer(ctx, session, ""); err != nil {
			t.Errorf("Viewer: %v", err)
		}
	})
	t.Run("a sign-up enrols before its first session", func(t *testing.T) {
		hosted := New(f.st, Config{Hosted: true, RequireTwoFactor: true, Clock: f.clk.Now}, nil)
		res, err := hosted.SignUp(ctx, store.NewSignUp{
			Email: "new@example.com", Password: "a long enough password", OrganizationName: "gamma",
		}, "", "")
		if err != nil || res.Pending == "" || !res.Enrol || res.Session != "" {
			t.Errorf("SignUp = %+v, %v; want a pending sign-in that enrols", res, err)
		}
	})
}

func TestDisableReplaceAndNewRecoveryCodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	ann := f.add("ann", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	secret, recovery := f.enrol(ann, f.orgA, model.RoleOwner)
	view := func() Viewer { return f.viewer(ann, f.orgA, model.RoleOwner) }
	unused := func() int {
		n, _ := f.st.UnusedRecoveryCodes(ctx, ann.user.ID)
		return n
	}

	for _, tc := range []struct {
		name string
		call func(password, code string) error
	}{
		{"disable", func(p, c string) error { return f.svc.DisableTwoFactor(ctx, view(), p, c) }},
		{"replace", func(p, c string) error { return f.svc.ReplaceTwoFactor(ctx, view(), p, c) }},
		{"recovery codes", func(p, c string) error {
			_, err := f.svc.NewRecoveryCodes(ctx, view(), p, c)
			return err
		}},
	} {
		t.Run(tc.name+" refuses a wrong password even with a right code", func(t *testing.T) {
			code := f.next(secret)
			if err := tc.call("wrong", code); !errors.Is(err, ErrPasswordWrong) {
				t.Fatalf("%s with a wrong password = %v, want ErrPasswordWrong", tc.name, err)
			}
			if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); !tf.Enabled || unused() != totp.RecoveryCodes {
				t.Errorf("a refused %s changed something: %+v, %d codes", tc.name, tf, unused())
			}
			// The right code was not spent by the refusal.
			if err := tc.call(ann.password, "000000"); !errors.Is(err, ErrCodeInvalid) {
				t.Fatalf("%s with a wrong code = %v, want ErrCodeInvalid", tc.name, err)
			}
			if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); !tf.Enabled || tf.LastStep == totp.Step(f.clk.Now()) {
				t.Errorf("a refused %s spent the step: %+v", tc.name, tf)
			}
		})
	}

	t.Run("new recovery codes need a current TOTP code, not a recovery code", func(t *testing.T) {
		if _, err := f.svc.NewRecoveryCodes(ctx, view(), ann.password, recovery[0]); !errors.Is(err, ErrCodeInvalid) {
			t.Errorf("NewRecoveryCodes with a recovery code = %v, want ErrCodeInvalid", err)
		}
		codes, err := f.svc.NewRecoveryCodes(ctx, view(), ann.password, f.next(secret))
		if err != nil || len(codes) != totp.RecoveryCodes {
			t.Fatalf("NewRecoveryCodes = %d codes, %v", len(codes), err)
		}
		recovery = codes
		if used, _ := f.st.UseRecoveryCode(ctx, ann.user.ID, "0000000000000000", f.clk.Now()); used {
			t.Error("an unknown code was accepted")
		}
	})
	t.Run("replace ends every session and clears the factor", func(t *testing.T) {
		if _, err := f.st.CreateSession(ctx, ann.user.ID, time.Hour, "", ""); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := f.svc.ReplaceTwoFactor(ctx, view(), ann.password, recovery[1]); err != nil {
			t.Fatalf("ReplaceTwoFactor with a recovery code: %v", err)
		}
		if f.sessions(ann) != 0 {
			t.Error("replace left a session")
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Enabled || tf.HasSecret || unused() != 0 {
			t.Errorf("replace left a second factor: %+v", tf)
		}
		if res, err := f.svc.SignIn(ctx, ann.user.Email, ann.password, "", ""); err != nil || res.Session == "" {
			t.Errorf("SignIn after replace = %+v, %v; want a password-only session", res, err)
		}
	})
	t.Run("nothing is enabled to disable", func(t *testing.T) {
		if err := f.svc.DisableTwoFactor(ctx, f.viewer(ann, f.orgA, model.RoleOwner), ann.password, "123456"); !errors.Is(err, ErrNotEnrolled) {
			t.Errorf("DisableTwoFactor with none enabled = %v, want ErrNotEnrolled", err)
		}
	})
	t.Run("disable clears it and keeps the sessions", func(t *testing.T) {
		secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
		if _, err := f.st.CreateSession(ctx, ann.user.ID, time.Hour, "", ""); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := f.svc.DisableTwoFactor(ctx, view(), ann.password, f.next(secret)); err != nil {
			t.Fatalf("DisableTwoFactor: %v", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); tf.Enabled || tf.HasSecret || unused() != 0 {
			t.Errorf("disable left a second factor: %+v", tf)
		}
		if f.sessions(ann) != 1 {
			t.Error("disable ended the person's sessions")
		}
	})
	t.Run("disable is refused while the hub requires a second factor", func(t *testing.T) {
		secret, _ := f.enrol(ann, f.orgA, model.RoleOwner)
		strict := f.service(f.st, true)
		if err := strict.DisableTwoFactor(ctx, view(), ann.password, f.next(secret)); !errors.Is(err, ErrTwoFactorRequired) {
			t.Fatalf("DisableTwoFactor under the requirement = %v, want ErrTwoFactorRequired", err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, ann.user.ID); !tf.Enabled {
			t.Error("a refused disable cleared the second factor")
		}
		// Replace still works, and leads back to enrolment.
		if err := strict.ReplaceTwoFactor(ctx, view(), ann.password, f.next(secret)); err != nil {
			t.Fatalf("ReplaceTwoFactor under the requirement: %v", err)
		}
		res, err := strict.SignIn(ctx, ann.user.Email, ann.password, "", "")
		if err != nil || res.Pending == "" || !res.Enrol {
			t.Errorf("SignIn after replace under the requirement = %+v, %v; want enrolment", res, err)
		}
	})
	t.Run("the log names the email and never a secret or a code", func(t *testing.T) {
		out := f.log.String()
		for _, forbidden := range append(append([]string{secret}, recovery...), ann.password) {
			if strings.Contains(out, forbidden) {
				t.Errorf("the log holds %q", forbidden)
			}
		}
		if !strings.Contains(out, "second factor disabled") {
			t.Errorf("the log has no line for the disable:\n%s", out)
		}
	})
}

func TestResetMemberTwoFactor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	owner := f.add("owner", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	adminRole := f.add("adminrole", false, map[string]model.Role{f.orgA.ID: model.RoleAdmin})
	member := f.add("member", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	bare := f.add("bare", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	foreign := f.add("foreign", false, map[string]model.Role{f.orgB.ID: model.RoleViewer})
	both := f.add("both", false, map[string]model.Role{f.orgA.ID: model.RoleViewer, f.orgB.ID: model.RoleViewer})
	operator := f.add("operator", true, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	for _, p := range []*person{member, foreign, both, operator, owner} {
		role := model.RoleViewer
		org := f.orgA
		if p == foreign {
			org = f.orgB
		}
		f.enrol(p, org, role)
	}
	principal := func(p *person, role model.Role) model.Principal {
		u := p.user
		return model.Principal{OrgID: f.orgA.ID, User: &u, Role: role, Reach: model.ReachAll()}
	}

	t.Run("a member of another organization is not found", func(t *testing.T) {
		if _, err := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), foreign.user.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("reset of a foreign user = %v, want ErrNotFound", err)
		}
	})
	t.Run("an admin may not", func(t *testing.T) {
		if _, err := f.svc.ResetMemberTwoFactor(ctx, principal(adminRole, model.RoleAdmin), member.user.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("reset by an admin = %v, want ErrForbidden", err)
		}
	})
	t.Run("a person may not reset their own", func(t *testing.T) {
		if _, err := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), owner.user.ID); !errors.Is(err, ErrResetSelf) {
			t.Errorf("reset of oneself = %v, want ErrResetSelf", err)
		}
	})
	t.Run("a member of two organizations and the platform operator get one refusal", func(t *testing.T) {
		_, errBoth := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), both.user.ID)
		_, errOperator := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), operator.user.ID)
		if !errors.Is(errBoth, ErrResetByOperator) || !errors.Is(errOperator, ErrResetByOperator) ||
			errBoth.Error() != errOperator.Error() {
			t.Errorf("refusals = %v and %v, want the identical ErrResetByOperator", errBoth, errOperator)
		}
		for _, p := range []*person{both, operator} {
			if tf, _ := f.st.TwoFactorOf(ctx, p.user.ID); !tf.Enabled {
				t.Errorf("a refused reset cleared %s", p.user.Email)
			}
		}
	})
	t.Run("a token is refused by the service", func(t *testing.T) {
		token := model.Principal{OrgID: f.orgA.ID, Token: &model.Token{Name: "ci", Scopes: []model.Scope{model.ScopeAct}}, Reach: model.ReachAll()}
		if _, err := f.svc.ResetMemberTwoFactor(ctx, token, member.user.ID); !errors.Is(err, ErrResetIsAPersons) {
			t.Errorf("reset by a token = %v, want ErrResetIsAPersons", err)
		}
	})
	t.Run("a member with no second factor writes nothing", func(t *testing.T) {
		before := len(f.events(f.orgA, model.EventAction))
		reset, err := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), bare.user.ID)
		if err != nil || reset {
			t.Errorf("reset of a member with none = %t, %v; want false, nil", reset, err)
		}
		if got := len(f.events(f.orgA, model.EventAction)); got != before {
			t.Errorf("an action event was written: %d before, %d after", before, got)
		}
	})
	t.Run("an owner resets a member", func(t *testing.T) {
		secret, _ := f.st.TOTPSecret(ctx, member.user.ID)
		if _, err := f.st.CreateSession(ctx, member.user.ID, time.Hour, "", ""); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		for range 5 {
			if _, _, _, err := f.st.ReserveTwoFactorAttempt(ctx, member.user.ID, f.clk.Now()); err != nil {
				t.Fatalf("ReserveTwoFactorAttempt: %v", err)
			}
		}
		reset, err := f.svc.ResetMemberTwoFactor(ctx, principal(owner, model.RoleOwner), member.user.ID)
		if err != nil || !reset {
			t.Fatalf("reset = %t, %v; want true, nil", reset, err)
		}
		if tf, _ := f.st.TwoFactorOf(ctx, member.user.ID); tf != (store.TwoFactor{}) {
			t.Errorf("TwoFactorOf after reset = %+v, want the zero value", tf)
		}
		if f.sessions(member) != 0 {
			t.Error("the member's sessions survived the reset")
		}
		events := f.events(f.orgA, model.EventAction)
		if len(events) != 1 || events[0].Actor != owner.user.Email || events[0].Subject != member.user.Email ||
			events[0].Message != "second factor reset for member@example.com" {
			t.Errorf("action events = %+v, want one naming the owner and the member", events)
		}
		if _, err := f.st.TOTPSecret(ctx, member.user.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the secret survived the reset (%q): %v", secret, err)
		}
	})
}

func TestResetTwoFactorByEmail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	both := f.add("both", false, map[string]model.Role{f.orgA.ID: model.RoleViewer, f.orgB.ID: model.RoleViewer})
	operator := f.add("operator", true, nil)
	bare := f.add("bare", false, nil)
	f.enrol(both, f.orgA, model.RoleViewer)
	f.enrol(operator, model.Organization{}, "")

	if reset, err := f.svc.ResetTwoFactorByEmail(ctx, "nobody@example.com", "x"); reset || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown email = %t, %v; want ErrNotFound", reset, err)
	}
	if reset, err := f.svc.ResetTwoFactorByEmail(ctx, bare.user.Email, "x"); reset || err != nil {
		t.Errorf("a user with none = %t, %v; want false, nil", reset, err)
	}
	if reset, err := f.svc.ResetTwoFactorByEmail(ctx, both.user.Email, "machinator (root)"); !reset || err != nil {
		t.Fatalf("reset of a member of two organizations = %t, %v", reset, err)
	}
	if reset, err := f.svc.ResetTwoFactorByEmail(ctx, operator.user.Email, "machinator (root)"); !reset || err != nil {
		t.Fatalf("reset of the platform operator = %t, %v", reset, err)
	}
	for _, org := range []model.Organization{f.orgA, f.orgB, {ID: store.DefaultOrgID}} {
		events := f.events(org, model.EventAction)
		if len(events) != 1 || events[0].Actor != "machinator (root)" {
			t.Errorf("organization %s events = %+v, want one action by the program", org.ID, events)
		}
	}
}

func TestSecurityView(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTFX(t)
	owner := f.add("owner", false, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	member := f.add("member", false, map[string]model.Role{f.orgA.ID: model.RoleViewer})
	operator := f.add("operator", true, map[string]model.Role{f.orgA.ID: model.RoleOwner})
	f.enrol(member, f.orgA, model.RoleViewer)

	view, err := f.svc.Security(ctx, f.viewer(owner, f.orgA, model.RoleOwner))
	if err != nil || len(view.Members) != 3 || view.Enabled {
		t.Fatalf("an owner's view = %+v, %v; want the list of 3 members", view, err)
	}
	for _, m := range view.Members {
		if want := m.Email == member.user.Email; m.CanReset != want {
			t.Errorf("CanReset for %s = %t, want %t", m.Email, m.CanReset, want)
		}
	}
	for name, v := range map[string]Viewer{
		"a viewer":                      f.viewer(member, f.orgA, model.RoleViewer),
		"an admin":                      f.viewer(owner, f.orgA, model.RoleAdmin),
		"the platform operator":         f.viewer(operator, f.orgA, model.RoleOwner),
		"an owner with no organization": f.viewer(owner, model.Organization{}, model.RoleOwner),
	} {
		got, err := f.svc.Security(ctx, v)
		if err != nil || got.Members != nil {
			t.Errorf("%s sees %+v, %v; want no member list", name, got, err)
		}
	}
}
