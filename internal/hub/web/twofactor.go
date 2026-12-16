package web

import (
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
)

// The pending sign-in's cookie. It is the half-way state between a correct
// password and a session, so it is read by the routes under /login/two-factor
// and by nothing else: its path keeps the browser from sending it anywhere
// else, and nothing that resolves a session reads it.
const (
	pendingCookie = "machinator_pending"
	pendingPath   = "/login"
	pendingMaxAge = 600
)

// tooManyAttempts is what a limit answers with, wherever it applies.
const tooManyAttempts = "too many attempts; wait a while and try again"

// setPendingCookie sets the pending sign-in's cookie.
func setPendingCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     pendingCookie,
		Value:    value,
		Path:     pendingPath,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isTLS(r),
	})
}

// finishPassword is what a correct password at /login or /signup ends in: the
// session cookie, or the pending sign-in's and the page that goes with it.
func (s *server) finishPassword(w http.ResponseWriter, r *http.Request, result hub.SignInResult) {
	if result.Pending == "" {
		setCookie(w, r, sessionCookie, result.Session, int(hub.SessionTTL.Seconds()))
		s.afterSession(w, r)
		return
	}
	setPendingCookie(w, r, result.Pending, pendingMaxAge)
	if result.Enrol {
		http.Redirect(w, r, "/login/two-factor/enrol", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/login/two-factor", http.StatusSeeOther)
}

// twoFactorPage is what the code step renders.
type twoFactorPage struct {
	page
	Error string
}

// pendingFor resolves the request's pending sign-in. When there is none it
// redirects to /login and reports false.
func (s *server) pendingFor(w http.ResponseWriter, r *http.Request) (hub.PendingInfo, bool) {
	info, err := s.svc.Pending(r.Context(), cookieValue(r, pendingCookie))
	if err != nil {
		if !errors.Is(err, hub.ErrNoPendingSignIn) {
			s.serverError(w, err)
			return hub.PendingInfo{}, false
		}
		setPendingCookie(w, r, "", -1)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return hub.PendingInfo{}, false
	}
	return info, true
}

// handleTwoFactorForm serves GET /login/two-factor.
func (s *server) handleTwoFactorForm(w http.ResponseWriter, r *http.Request) {
	info, ok := s.pendingFor(w, r)
	if !ok {
		return
	}
	if info.Enrol {
		http.Redirect(w, r, "/login/two-factor/enrol", http.StatusSeeOther)
		return
	}
	s.render(w, "twofactor", twoFactorPage{page: page{Nav: "login", Version: s.version}})
}

// handleTwoFactor serves POST /login/two-factor. The email the limiter counts
// under is the pending sign-in's, never the form's.
func (s *server) handleTwoFactor(w http.ResponseWriter, r *http.Request) {
	info, ok := s.pendingFor(w, r)
	if !ok {
		return
	}
	if info.Enrol {
		http.Redirect(w, r, "/login/two-factor/enrol", http.StatusSeeOther)
		return
	}
	fail := func(status int, message string) {
		s.renderStatus(w, status, "twofactor", twoFactorPage{
			page: page{Nav: "login", Version: s.version}, Error: message,
		})
	}
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "could not read the form")
		return
	}
	addr := clientAddr(r, s.trusted)
	if !s.limiter.Allow("email:"+info.Email) || !s.limiter.Allow("ip:"+addr) {
		fail(http.StatusTooManyRequests, tooManyAttempts)
		return
	}
	session, err := s.svc.SecondStep(r.Context(), cookieValue(r, pendingCookie), r.PostFormValue("code"), addr, r.UserAgent())
	switch {
	case errors.Is(err, hub.ErrNoPendingSignIn):
		setPendingCookie(w, r, "", -1)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	case errors.Is(err, hub.ErrCodeInvalid):
		fail(http.StatusUnauthorized, hub.ErrCodeInvalid.Error())
		return
	case errors.Is(err, hub.ErrSecondStepLocked):
		fail(http.StatusTooManyRequests, hub.ErrSecondStepLocked.Error())
		return
	case err != nil:
		s.serverError(w, err)
		return
	}
	setPendingCookie(w, r, "", -1)
	setCookie(w, r, sessionCookie, session, int(hub.SessionTTL.Seconds()))
	s.afterSession(w, r)
}

// enrolmentView is what showing a new secret needs: the secret in the three
// forms, once, and where the code that confirms it is posted.
type enrolmentView struct {
	Secret string
	// URI is the otpauth URI totp.URI built, a URL so html/template keeps its scheme in an href.
	URI    template.URL
	QR     template.HTML
	Action string
}

// newEnrolmentView draws the QR code for a started enrolment. A URI the
// encoder cannot take shows no QR code, and the text still works.
func newEnrolmentView(e hub.Enrolment, action string) *enrolmentView {
	view := &enrolmentView{Secret: e.Secret, URI: template.URL(e.URI), Action: action}
	if svg, ok := drawQR(e.URI); ok {
		view.QR = svg
	}
	return view
}

// enrolPage is what the enrolment a pending sign-in is held at renders: the
// explanation, the secret shown once, the confirm form, or the recovery codes.
type enrolPage struct {
	page
	Error      string
	Enrolment  *enrolmentView
	Confirming bool
	Codes      []string
	Next       string // the kept return address, for the link after the codes
}

// noStore marks a response that carries a secret or recovery codes as one no
// cache may keep.
func noStore(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

// enrolPending resolves a pending sign-in that is waiting on an enrolment. A
// pending sign-in that is asked for a code instead is sent to the code step.
func (s *server) enrolPending(w http.ResponseWriter, r *http.Request) bool {
	info, ok := s.pendingFor(w, r)
	if !ok {
		return false
	}
	if !info.Enrol {
		http.Redirect(w, r, "/login/two-factor", http.StatusSeeOther)
		return false
	}
	return true
}

// handleEnrolPage serves GET /login/two-factor/enrol.
func (s *server) handleEnrolPage(w http.ResponseWriter, r *http.Request) {
	if !s.enrolPending(w, r) {
		return
	}
	s.render(w, "enrol", enrolPage{page: page{Nav: "login", Version: s.version}})
}

// handleEnrolStart serves POST /login/two-factor/enrol: it makes the secret and
// shows it, once.
func (s *server) handleEnrolStart(w http.ResponseWriter, r *http.Request) {
	if !s.enrolPending(w, r) {
		return
	}
	noStore(w)
	base := enrolPage{page: page{Nav: "login", Version: s.version}}
	e, err := s.svc.StartPendingEnrolment(r.Context(), cookieValue(r, pendingCookie))
	if err != nil {
		s.enrolFailed(w, r, base, err)
		return
	}
	base.Enrolment = newEnrolmentView(e, "/login/two-factor/enrol/confirm")
	s.render(w, "enrol", base)
}

// handleEnrolConfirm serves POST /login/two-factor/enrol/confirm: a correct
// code enables the second factor, opens the session and shows the recovery
// codes, once. It is not counted against the limiter: the person was just shown
// the secret, so there is nothing to guess.
func (s *server) handleEnrolConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.enrolPending(w, r) {
		return
	}
	noStore(w)
	base := enrolPage{page: page{Nav: "login", Version: s.version}}
	if err := r.ParseForm(); err != nil {
		base.Error = "could not read the form"
		s.renderStatus(w, http.StatusBadRequest, "enrol", base)
		return
	}
	session, codes, err := s.svc.ConfirmPendingEnrolment(r.Context(), cookieValue(r, pendingCookie),
		r.PostFormValue("code"), clientAddr(r, s.trusted), r.UserAgent())
	if err != nil {
		base.Confirming = errors.Is(err, hub.ErrCodeInvalid)
		s.enrolFailed(w, r, base, err)
		return
	}
	setPendingCookie(w, r, "", -1)
	setCookie(w, r, sessionCookie, session, int(hub.SessionTTL.Seconds()))
	base.Codes = codes
	base.Next = "/"
	if raw, err := base64.RawURLEncoding.DecodeString(cookieValue(r, nextCookie)); err == nil && validNext(string(raw)) {
		base.Next = string(raw)
	}
	http.SetCookie(w, &http.Cookie{Name: nextCookie, Path: "/login", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: isTLS(r)})
	s.render(w, "enrol", base)
}

// enrolFailed answers a refused step of the enrolment a pending sign-in is
// held at.
func (s *server) enrolFailed(w http.ResponseWriter, r *http.Request, base enrolPage, err error) {
	if errors.Is(err, hub.ErrNoPendingSignIn) {
		setPendingCookie(w, r, "", -1)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	status, sentence, ok := twoFactorProblem(err)
	if !ok {
		s.serverError(w, err)
		return
	}
	base.Error = sentence
	s.renderStatus(w, status, "enrol", base)
}

// twoFactorProblem is how a refusal of a second-factor step is answered: the
// status and the sentence a person reads. It reports false for an error that
// is not one of them.
func twoFactorProblem(err error) (int, string, bool) {
	switch {
	case errors.Is(err, hub.ErrCodeInvalid), errors.Is(err, hub.ErrPasswordWrong):
		return http.StatusUnauthorized, err.Error(), true
	case errors.Is(err, hub.ErrSecondStepLocked):
		return http.StatusTooManyRequests, err.Error(), true
	case errors.Is(err, hub.ErrTwoFactorRequired):
		return http.StatusForbidden, err.Error(), true
	case errors.Is(err, hub.ErrEnrolmentExpired), errors.Is(err, hub.ErrAlreadyEnrolled),
		errors.Is(err, hub.ErrNotEnrolled), errors.Is(err, hub.ErrNoSecretsKey):
		return http.StatusConflict, err.Error(), true
	}
	return 0, "", false
}

// securityPage is what "/settings/security" renders.
type securityPage struct {
	page
	hub.SecurityView
	Error     string
	Enrolment *enrolmentView
	Codes     []string
}

// securityKey is what one person's every password or code check under
// /settings/security is counted under.
func securityKey(userID string) string { return "security:" + userID }

// renderSecurity draws the page for the viewer as it is now.
func (s *server) renderSecurity(w http.ResponseWriter, r *http.Request, status int, with func(*securityPage)) {
	viewer := viewerFrom(r.Context())
	view, err := s.svc.Security(r.Context(), viewer)
	if err != nil {
		s.serverError(w, err)
		return
	}
	p := securityPage{page: s.newPage(r.Context(), "security", viewer), SecurityView: view}
	if with != nil {
		with(&p)
	}
	s.renderStatus(w, status, "security", p)
}

// handleSecurity serves GET /settings/security.
func (s *server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	s.renderSecurity(w, r, http.StatusOK, nil)
}

// securityGuard is what every check under /settings/security starts with: the
// form is read and one attempt is counted against the person's one budget,
// whether or not it turns out right. Over the limit nothing is checked.
func (s *server) securityGuard(w http.ResponseWriter, r *http.Request) bool {
	noStore(w)
	if err := r.ParseForm(); err != nil {
		s.renderSecurity(w, r, http.StatusBadRequest, func(p *securityPage) { p.Error = "could not read the form" })
		return false
	}
	if !s.limiter.Allow(securityKey(viewerFrom(r.Context()).User.ID)) {
		s.renderSecurity(w, r, http.StatusTooManyRequests, func(p *securityPage) { p.Error = tooManyAttempts })
		return false
	}
	return true
}

// securityFailed answers a refused write on the security page.
func (s *server) securityFailed(w http.ResponseWriter, r *http.Request, err error) {
	status, sentence, ok := twoFactorProblem(err)
	if !ok {
		s.serverError(w, err)
		return
	}
	s.renderSecurity(w, r, status, func(p *securityPage) { p.Error = sentence })
}

// handleSecurityEnrol serves POST /settings/security/two-factor/enrol.
func (s *server) handleSecurityEnrol(w http.ResponseWriter, r *http.Request) {
	if !s.securityGuard(w, r) {
		return
	}
	e, err := s.svc.StartEnrolment(r.Context(), viewerFrom(r.Context()), r.PostFormValue("password"))
	if err != nil {
		s.securityFailed(w, r, err)
		return
	}
	s.renderSecurity(w, r, http.StatusOK, func(p *securityPage) {
		p.Enrolment = newEnrolmentView(e, "/settings/security/two-factor/confirm")
		p.Unconfirmed = false
	})
}

// handleSecurityConfirm serves POST /settings/security/two-factor/confirm.
func (s *server) handleSecurityConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.securityGuard(w, r) {
		return
	}
	codes, err := s.svc.ConfirmEnrolment(r.Context(), viewerFrom(r.Context()), cookieValue(r, sessionCookie),
		r.PostFormValue("code"))
	if err != nil {
		s.securityFailed(w, r, err)
		return
	}
	s.renderSecurity(w, r, http.StatusOK, func(p *securityPage) { p.Codes = codes })
}

// handleSecurityDisable serves POST /settings/security/two-factor/disable.
func (s *server) handleSecurityDisable(w http.ResponseWriter, r *http.Request) {
	if !s.securityGuard(w, r) {
		return
	}
	err := s.svc.DisableTwoFactor(r.Context(), viewerFrom(r.Context()), r.PostFormValue("password"), r.PostFormValue("code"))
	if err != nil {
		s.securityFailed(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/security", http.StatusSeeOther)
}

// handleSecurityReplace serves POST /settings/security/two-factor/replace: it
// ends every session, this one included, and the person signs in again.
func (s *server) handleSecurityReplace(w http.ResponseWriter, r *http.Request) {
	if !s.securityGuard(w, r) {
		return
	}
	err := s.svc.ReplaceTwoFactor(r.Context(), viewerFrom(r.Context()), r.PostFormValue("password"), r.PostFormValue("code"))
	if err != nil {
		s.securityFailed(w, r, err)
		return
	}
	clearCookie(w, r, sessionCookie)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// handleSecurityRecoveryCodes serves POST /settings/security/recovery-codes.
func (s *server) handleSecurityRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	if !s.securityGuard(w, r) {
		return
	}
	codes, err := s.svc.NewRecoveryCodes(r.Context(), viewerFrom(r.Context()), r.PostFormValue("password"),
		r.PostFormValue("code"))
	if err != nil {
		s.securityFailed(w, r, err)
		return
	}
	s.renderSecurity(w, r, http.StatusOK, func(p *securityPage) { p.Codes = codes })
}

// handleResetMember serves POST /settings/security/members/{user}/reset-two-factor.
// It checks no secret and is not counted. The two refusals that mean "the
// platform operator does this" share one body, so an owner learns nothing
// about a member's other organizations from which one they got.
func (s *server) handleResetMember(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	_, err := s.svc.ResetMemberTwoFactor(r.Context(), viewer.Principal(), r.PathValue("user"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "member")
	case errors.Is(err, hub.ErrForbidden):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, hub.ErrResetSelf):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, hub.ErrResetByOperator):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		s.serverError(w, err)
	default:
		http.Redirect(w, r, "/settings/security", http.StatusSeeOther)
	}
}
