package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

const (
	// attemptCookie holds one single sign-on attempt between its two requests and reaches no other path.
	attemptCookie  = "machinator_oidc"
	attemptPath    = hub.SingleSignOnPath
	attemptMaxAge  = 600
	attemptVersion = "v1"
)

const (
	signOnNotCompleted = "that sign-in could not be completed; try again"
	signOnUnavailable  = "single sign-on is unavailable; sign in with your password"
)

func setAttemptCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: attemptCookie, Value: value, Path: attemptPath, MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isTLS(r),
	})
}

func readAttemptCookie(r *http.Request) (hub.SingleSignOnAttempt, bool) {
	parts := strings.Split(cookieValue(r, attemptCookie), ".")
	if len(parts) != 4 || parts[0] != attemptVersion || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return hub.SingleSignOnAttempt{}, false
	}
	return hub.SingleSignOnAttempt{State: parts[1], Nonce: parts[2], Verifier: parts[3]}, true
}

// refuseSignOn draws the sign-in page with why single sign-on did not happen.
func (s *server) refuseSignOn(w http.ResponseWriter, status int, why string) {
	s.renderStatus(w, status, "login", loginPage{page: page{Nav: "login", Version: s.version}, Error: why})
}

// handleSingleSignOnStart serves GET /login/oidc. It is not rate limited: any site can make a visitor's browser send
// it, so a count would let a stranger close the link, and it reaches the issuer only through the discovery cache.
func (s *server) handleSingleSignOnStart(w http.ResponseWriter, r *http.Request) {
	redirect, a, err := s.svc.StartSingleSignOn(r.Context())
	if errors.Is(err, hub.ErrSingleSignOnUnavailable) {
		s.refuseSignOn(w, http.StatusServiceUnavailable, signOnUnavailable)
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	setAttemptCookie(w, r, strings.Join([]string{attemptVersion, a.State, a.Nonce, a.Verifier}, "."), attemptMaxAge)
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// handleSingleSignOnCallback serves GET /login/oidc/callback, where the issuer sends the browser back.
func (s *server) handleSingleSignOnCallback(w http.ResponseWriter, r *http.Request) {
	// The code is in this request's address.
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	setAttemptCookie(w, r, "", -1)

	q := r.URL.Query()
	a, ok := readAttemptCookie(r)
	if !ok || !a.Matches(q.Get("state")) {
		s.refuseSignOn(w, http.StatusBadRequest, signOnNotCompleted)
		return
	}
	// Counted only here: from this point the issuer is called, and a stranger's link cannot spend the window.
	addr := clientAddr(r, s.trusted)
	if !s.oidc.Allow(addr) {
		s.refuseSignOn(w, http.StatusTooManyRequests, tooManyAttempts)
		return
	}
	if code := q.Get("error"); code != "" {
		s.log.Info("web: the issuer refused a single sign-on", "error", errorCode(code))
		s.refuseSignOn(w, http.StatusBadRequest, signOnNotCompleted)
		return
	}
	session, id, err := s.svc.FinishSingleSignOn(r.Context(), a, q.Get("state"), q.Get("code"), addr, r.UserAgent())
	switch {
	case errors.Is(err, hub.ErrSingleSignOnAttempt):
		s.refuseSignOn(w, http.StatusBadRequest, signOnNotCompleted)
	case errors.Is(err, hub.ErrSingleSignOnUnavailable):
		s.refuseSignOn(w, http.StatusServiceUnavailable, signOnUnavailable)
	case errors.Is(err, hub.ErrSingleSignOnUnknown):
		s.refuseIdentity(w, "This hub does not know this identity. Give the operator this subject: "+id.Subject)
	case errors.Is(err, hub.ErrSingleSignOnNoAccount):
		s.refuseIdentity(w, "no account for that address")
	case err != nil:
		s.serverError(w, err)
	default:
		setPendingCookie(w, r, "", -1)
		setCookie(w, r, sessionCookie, session, int(hub.SessionTTL.Seconds()))
		s.afterSession(w, r)
	}
}

func (s *server) refuseIdentity(w http.ResponseWriter, body string) {
	s.renderStatus(w, http.StatusForbidden, "message", messagePage{
		page:  page{Nav: "login", Version: s.version},
		Title: "Sign in", Heading: "Single sign-on", Body: body,
	})
}

// errorCode is an issuer's error parameter as it may be logged: its text only in the shape RFC 6749 gives a code.
func errorCode(v string) string {
	if len(v) > 64 || strings.Trim(v, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return "unreadable"
	}
	return v
}
