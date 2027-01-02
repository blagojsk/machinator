package hub

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/oidc"
)

const (
	// SingleSignOnPath starts a single sign-on.
	SingleSignOnPath = "/login/oidc"
	// SingleSignOnCallbackPath is where the issuer sends the browser back.
	SingleSignOnCallbackPath = "/login/oidc/callback"
)

var (
	// ErrSingleSignOnOff means the hub was given no issuer.
	ErrSingleSignOnOff = errors.New("hub: single sign-on is off")
	// ErrSingleSignOnUnavailable means the issuer did not answer usably, or refused this hub as its client.
	ErrSingleSignOnUnavailable = errors.New("hub: single sign-on is unavailable")
	// ErrSingleSignOnAttempt means this attempt cannot be completed, and starting again may.
	ErrSingleSignOnAttempt = errors.New("hub: that sign-in could not be completed")
	// ErrSingleSignOnUnknown means the subject is not pinned to anybody.
	ErrSingleSignOnUnknown = errors.New("hub: this hub does not know that identity")
	// ErrSingleSignOnNoAccount means the subject is pinned to an email no active user has.
	ErrSingleSignOnNoAccount = errors.New("hub: no account for that address")
)

// SingleSignOn is the one OpenID Connect issuer a hub signs people in through.
type SingleSignOn struct {
	Issuer, ClientID, ClientSecret string
	// Subjects is who may sign in: each of the issuer's subjects and the email of the user it signs in as.
	Subjects map[string]string
	// Client makes the requests to the issuer; nil means the default transport.
	Client *http.Client
}

// SingleSignOnAttempt is what one attempt holds in the browser between its two requests.
type SingleSignOnAttempt struct {
	State, Nonce, Verifier string
}

// Matches reports whether state is this attempt's.
func (a SingleSignOnAttempt) Matches(state string) bool {
	return a.State != "" && subtle.ConstantTimeCompare([]byte(a.State), []byte(state)) == 1
}

// singleSignOn is the configured issuer as the service holds it; it does not change while the hub runs.
type singleSignOn struct {
	provider *oidc.Provider
	issuer   string
	pins     map[string]string // subject to email
	tags     map[string]string // email to the tag of its pin
}

func newSingleSignOn(cfg *SingleSignOn, publicURL string, clock func() time.Time) *singleSignOn {
	if cfg == nil {
		return nil
	}
	s := &singleSignOn{
		provider: oidc.New(oidc.Config{
			Issuer: cfg.Issuer, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Client: cfg.Client, Clock: clock,
			RedirectURL: strings.TrimRight(publicURL, "/") + SingleSignOnCallbackPath,
		}),
		issuer: cfg.Issuer, pins: map[string]string{}, tags: map[string]string{},
	}
	for subject, email := range cfg.Subjects {
		email = strings.ToLower(strings.TrimSpace(email))
		s.pins[subject] = email
		s.tags[email] = store.SingleSignOnTag(cfg.Issuer, subject)
	}
	return s
}

// stands reports whether secret is a session of the pin email has now.
func (s *singleSignOn) stands(secret, email string) bool {
	if s == nil {
		return false
	}
	tag, ok := store.SingleSignOnSession(secret)
	want, pinned := s.tags[email]
	return ok && pinned && subtle.ConstantTimeCompare([]byte(tag), []byte(want)) == 1
}

// SingleSignOnEnabled reports whether the hub signs people in through an issuer.
func (s *Service) SingleSignOnEnabled() bool { return s.sso != nil }

// StartSingleSignOn makes an attempt and returns where to send the browser with it.
func (s *Service) StartSingleSignOn(ctx context.Context) (string, SingleSignOnAttempt, error) {
	if s.sso == nil {
		return "", SingleSignOnAttempt{}, ErrSingleSignOnOff
	}
	a := SingleSignOnAttempt{State: randomAttemptValue(), Nonce: randomAttemptValue(), Verifier: randomAttemptValue()}
	redirect, err := s.sso.provider.AuthURL(ctx, a.State, a.Nonce, a.Verifier)
	if err != nil {
		// Anybody can send this request, so a failure is logged when it happens and not each time it is met again.
		if !errors.Is(err, oidc.ErrRemembered) {
			s.log.Warn("hub: single sign-on could not start", "issuer", s.sso.issuer, "error", err)
		}
		return "", SingleSignOnAttempt{}, ErrSingleSignOnUnavailable
	}
	return redirect, a, nil
}

func randomAttemptValue() string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("hub: read random bytes: %v", err))
	}
	return hex.EncodeToString(raw)
}

// FinishSingleSignOn completes an attempt with what the issuer sent back and opens a session, whose secret it
// returns once. No second factor of this hub's is asked for. It creates no user and no membership. The identity is
// returned with [ErrSingleSignOnUnknown] and [ErrSingleSignOnNoAccount] too.
func (s *Service) FinishSingleSignOn(ctx context.Context, a SingleSignOnAttempt, state, code, ip,
	userAgent string) (string, oidc.Identity, error) {
	if s.sso == nil {
		return "", oidc.Identity{}, ErrSingleSignOnOff
	}
	if !a.Matches(state) || code == "" {
		return "", oidc.Identity{}, ErrSingleSignOnAttempt
	}
	id, err := s.sso.provider.Exchange(ctx, code, a.Verifier, a.Nonce)
	if err != nil {
		if errors.Is(err, oidc.ErrUnavailable) {
			s.log.Warn("hub: single sign-on failed", "issuer", s.sso.issuer, "error", err)
			return "", oidc.Identity{}, ErrSingleSignOnUnavailable
		}
		s.log.Info("hub: single sign-on refused", "issuer", s.sso.issuer, "reason", err)
		return "", oidc.Identity{}, ErrSingleSignOnAttempt
	}
	refused := func(err error, attrs ...any) (string, oidc.Identity, error) {
		// provider_email is the issuer's word, shown to help the operator pin and never looked up.
		s.log.Info("hub: single sign-on refused", append([]any{"issuer", s.sso.issuer, "subject", id.Subject,
			"provider_email", id.Email, "reason", err}, attrs...)...)
		return "", id, err
	}
	email, pinned := s.sso.pins[id.Subject]
	if !pinned {
		return refused(ErrSingleSignOnUnknown)
	}
	user, err := s.st.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return refused(ErrSingleSignOnNoAccount, "email", email)
	}
	if err != nil {
		return "", oidc.Identity{}, err
	}
	if !user.Active {
		return refused(ErrSingleSignOnNoAccount, "email", email)
	}
	secret, err := s.st.CreateSingleSignOnSession(ctx, user.ID, store.SingleSignOnTag(s.sso.issuer, id.Subject),
		SessionTTL, ip, userAgent)
	if err != nil {
		return "", oidc.Identity{}, err
	}
	return secret, id, nil
}
