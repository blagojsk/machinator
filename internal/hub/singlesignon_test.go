package hub

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

// ssoIssuer is a test issuer on the fixture's clock.
func ssoIssuer(t *testing.T, f *tfx) *oidctest.Issuer {
	t.Helper()
	iss := oidctest.New(t)
	iss.Clock = f.clk.Now
	return iss
}

// ssoService is a Service that signs the pinned subjects in through issuer.
func (f *tfx) ssoService(require bool, iss *oidctest.Issuer, issuer string, pins map[string]string) *Service {
	logger := slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return New(f.st, Config{Clock: f.clk.Now, Logger: logger, RequireTwoFactor: require,
		PublicURL: "https://hub.example.com/", SingleSignOn: &SingleSignOn{Issuer: issuer, ClientID: iss.ClientID,
			ClientSecret: iss.ClientSecret, Subjects: pins, Client: iss.Client()}}, nil)
}

// ssoTrip is one attempt as the browser carries it back.
type ssoTrip struct {
	attempt     SingleSignOnAttempt
	state, code string
}

func ssoStart(t *testing.T, svc *Service, iss *oidctest.Issuer) ssoTrip {
	t.Helper()
	redirect, a, err := svc.StartSingleSignOn(context.Background())
	if err != nil {
		t.Fatalf("StartSingleSignOn: %v", err)
	}
	back, err := url.Parse(iss.Authorize(t, iss.Client(), redirect))
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Scheme + "://" + back.Host + back.Path; got != "https://hub.example.com/login/oidc/callback" {
		t.Fatalf("redirect URI = %q", got)
	}
	return ssoTrip{a, back.Query().Get("state"), back.Query().Get("code")}
}

func (f *tfx) count(table string) int {
	f.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		f.t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var n int
	if err := conn.QueryRow(ctx, "SELECT COUNT(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
		f.t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func (f *tfx) deactivate(p *person) {
	f.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		f.t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "UPDATE users SET active = FALSE WHERE id = $1", p.user.ID); err != nil {
		f.t.Fatalf("deactivate: %v", err)
	}
}

// noSecrets fails the test when the log holds anything it must not.
func (f *tfx) noSecrets(t *testing.T, iss *oidctest.Issuer, trips ...ssoTrip) {
	t.Helper()
	log := f.log.String()
	secrets := []string{iss.ClientSecret, url.QueryEscape(iss.ClientSecret)}
	for _, trip := range trips {
		secrets = append(secrets, trip.code, trip.attempt.State, trip.attempt.Nonce, trip.attempt.Verifier)
	}
	if token := iss.LastIDToken(); token != "" {
		secrets = append(secrets, strings.Split(token, ".")...)
	}
	for i, s := range secrets {
		if s != "" && strings.Contains(log, s) {
			t.Errorf("the log holds secret %d", i)
		}
	}
}

func TestFinishSingleSignOn(t *testing.T) {
	t.Parallel()
	pins := map[string]string{
		"sub-member": " Member@Example.com ", "sub-admin": "root@example.com",
		"sub-ghost": "ghost@example.com", "sub-gone": "gone@example.com",
	}
	tests := []struct {
		name    string
		subject string
		email   string
		bend    func(*oidctest.Issuer)
		trip    func(*ssoTrip)
		user    string // who is signed in, when nobody is refused
		want    error
	}{
		{name: "a pinned member", subject: "sub-member", user: "member"},
		{name: "a pinned platform operator", subject: "sub-admin", user: "root"},
		{name: "an unpinned subject with the operator's email", subject: "sub-thief", email: "root@example.com",
			want: ErrSingleSignOnUnknown},
		{name: "a pinned email with no user", subject: "sub-ghost", want: ErrSingleSignOnNoAccount},
		{name: "a deactivated user", subject: "sub-gone", want: ErrSingleSignOnNoAccount},
		{name: "a wrong state", subject: "sub-member", want: ErrSingleSignOnAttempt,
			trip: func(s *ssoTrip) { s.state = "another" }},
		{name: "no state", subject: "sub-member", want: ErrSingleSignOnAttempt,
			trip: func(s *ssoTrip) { s.state, s.attempt.State = "", "" }},
		{name: "no code", subject: "sub-member", want: ErrSingleSignOnAttempt, trip: func(s *ssoTrip) { s.code = "" }},
		{name: "a refused code", subject: "sub-member", want: ErrSingleSignOnAttempt,
			trip: func(s *ssoTrip) { s.code = "not-issued" }},
		{name: "a wrong nonce", subject: "sub-member", want: ErrSingleSignOnAttempt,
			trip: func(s *ssoTrip) { s.attempt.Nonce = "another" }},
		{name: "the issuer down", subject: "sub-member", want: ErrSingleSignOnUnavailable,
			bend: func(i *oidctest.Issuer) { i.Down(true) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newTFX(t)
			f.add("member", false, map[string]model.Role{f.orgA.ID: model.RoleOperator})
			f.add("root", true, nil)
			f.deactivate(f.add("gone", false, nil))
			iss := ssoIssuer(t, f)
			svc := f.ssoService(true, iss, iss.URL, pins)
			iss.SignInAs(tt.subject, tt.email)
			trip := ssoStart(t, svc, iss)
			if tt.bend != nil {
				tt.bend(iss)
			}
			sent := trip
			if tt.trip != nil {
				tt.trip(&sent)
			}
			users, members := f.count("users"), f.count("memberships")

			session, id, err := svc.FinishSingleSignOn(context.Background(), sent.attempt, sent.state, sent.code,
				"203.0.113.5", "test")

			if u, m := f.count("users"), f.count("memberships"); u != users || m != members {
				t.Errorf("users %d -> %d, memberships %d -> %d", users, u, members, m)
			}
			f.noSecrets(t, iss, trip)
			if tt.name == "a wrong state" || tt.name == "no state" || tt.name == "no code" {
				if n := iss.Hits(oidctest.TokenPath); n != 0 {
					t.Errorf("the token endpoint was asked %d times", n)
				}
			}
			if tt.want != nil {
				if !errors.Is(err, tt.want) || session != "" || f.count("sessions") != 0 {
					t.Fatalf("session %t, err = %v; want none and %v", session != "", err, tt.want)
				}
				named := tt.want == ErrSingleSignOnUnknown || tt.want == ErrSingleSignOnNoAccount
				if named != (id.Subject == tt.subject) {
					t.Errorf("identity = %+v", id)
				}
				return
			}
			if err != nil {
				t.Fatalf("FinishSingleSignOn: %v", err)
			}
			v, err := svc.Viewer(context.Background(), session, "")
			if err != nil || v.User.ID != f.people[tt.user].user.ID {
				t.Fatalf("Viewer = %q, %v; want %s", v.User.Email, err, tt.user)
			}
			if _, err := svc.AdminOrganizations(context.Background(), v); (err == nil) != v.User.IsAdmin {
				t.Errorf("AdminOrganizations error = %v for is_admin %t", err, v.User.IsAdmin)
			}
		})
	}
}

func TestViewerAndSingleSignOnSessions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name              string
		require, enrolled bool
	}{
		{name: "off, not enrolled"},
		{name: "off, enrolled", enrolled: true},
		{name: "required, not enrolled", require: true},
		{name: "required, enrolled", require: true, enrolled: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newTFX(t)
			p := f.add("member", false, map[string]model.Role{f.orgA.ID: model.RoleOperator})
			if tt.enrolled {
				f.enrol(p, f.orgA, model.RoleOperator)
			}
			iss := ssoIssuer(t, f)
			pins := map[string]string{"sub-member": p.user.Email}
			svc := f.ssoService(tt.require, iss, iss.URL, pins)
			iss.SignInAs("sub-member", "")

			signIn := func() string {
				trip := ssoStart(t, svc, iss)
				session, _, err := svc.FinishSingleSignOn(ctx, trip.attempt, trip.state, trip.code, "", "")
				if err != nil {
					t.Fatalf("FinishSingleSignOn: %v", err)
				}
				return session
			}
			session := signIn()
			if _, err := svc.Viewer(ctx, session, ""); err != nil {
				t.Fatalf("the single sign-on session: %v", err)
			}

			res, err := svc.SignIn(ctx, p.user.Email, p.password, "", "")
			if err != nil {
				t.Fatalf("SignIn: %v", err)
			}
			if pending := tt.require || tt.enrolled; (res.Pending != "") != pending || res.Enrol != (pending && !tt.enrolled) {
				t.Errorf("SignIn with the password: pending %t, enrol %t", res.Pending != "", res.Enrol)
			}
			if !tt.enrolled {
				password, err := f.st.CreateSession(ctx, p.user.ID, SessionTTL, "", "")
				if err != nil {
					t.Fatalf("CreateSession: %v", err)
				}
				if _, err := svc.Viewer(ctx, password, ""); (err != nil) != tt.require {
					t.Errorf("a password session: %v with the requirement %t", err, tt.require)
				}
			}

			for _, gone := range []struct {
				name string
				svc  *Service
			}{
				{"the pin removed", f.ssoService(tt.require, iss, iss.URL, map[string]string{})},
				{"the email pinned to another subject",
					f.ssoService(tt.require, iss, iss.URL, map[string]string{"sub-other": p.user.Email})},
				{"another issuer", f.ssoService(tt.require, iss, "https://elsewhere.example.com", pins)},
				{"no provider", f.service(f.st, tt.require)},
			} {
				t.Run(gone.name, func(t *testing.T) {
					session := signIn()
					if _, err := gone.svc.Viewer(ctx, session, ""); !errors.Is(err, ErrUnauthorized) {
						t.Fatalf("Viewer error = %v, want ErrUnauthorized", err)
					}
					// Ended, not merely refused: putting the pin back does not revive it.
					if _, err := svc.Viewer(ctx, session, ""); !errors.Is(err, ErrUnauthorized) {
						t.Errorf("the session came back: %v", err)
					}
				})
			}
		})
	}
}

func TestAnIssuerThatIsDownIsLoggedOnceAMinute(t *testing.T) {
	f := newTFX(t)
	iss := ssoIssuer(t, f)
	iss.Down(true)
	svc := f.ssoService(false, iss, iss.URL, nil)
	for _, want := range []int{1, 2} {
		for range 5 {
			if _, _, err := svc.StartSingleSignOn(context.Background()); !errors.Is(err, ErrSingleSignOnUnavailable) {
				t.Fatalf("StartSingleSignOn: %v, want ErrSingleSignOnUnavailable", err)
			}
		}
		if got := strings.Count(f.log.String(), "single sign-on could not start"); got != want {
			t.Fatalf("the log has %d lines about it, want %d", got, want)
		}
		f.clk.advance(time.Minute)
	}
}

func TestSingleSignOnOff(t *testing.T) {
	t.Parallel()
	f := newTFX(t)
	if f.svc.SingleSignOnEnabled() {
		t.Error("enabled with no issuer")
	}
	if _, _, err := f.svc.StartSingleSignOn(context.Background()); !errors.Is(err, ErrSingleSignOnOff) {
		t.Errorf("StartSingleSignOn error = %v", err)
	}
	a := SingleSignOnAttempt{State: "s"}
	if _, _, err := f.svc.FinishSingleSignOn(context.Background(), a, "s", "c", "", ""); !errors.Is(err,
		ErrSingleSignOnOff) {
		t.Errorf("FinishSingleSignOn error = %v", err)
	}
}
