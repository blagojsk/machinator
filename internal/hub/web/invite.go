package web

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// MaxNextBytes is the longest return address /login keeps, in bytes. An OAuth authorize request carries a long
// query, so the limit is what the consent page that follows a sign-in is built around.
const MaxNextBytes = 2800

// nextCookie holds the page a sign-in returns to, base64url, for the length of one sign-in.
const nextCookie = "machinator_next"

// nextMaxAge is how long a return address survives: one sign-in, a second step and an enrolment.
const nextMaxAge = 600

// validNext reports whether a return address is one this hub sends a person back to: its own invitation or
// authorize page, a path and never another site.
func validNext(v string) bool {
	if v == "" || len(v) > MaxNextBytes || strings.ContainsAny(v, "\r\n\\") || strings.HasPrefix(v, "//") {
		return false
	}
	return strings.HasPrefix(v, hub.InvitationPath) || strings.HasPrefix(v, oauth.AuthorizePath)
}

// keepNext stores a valid ?next= for the sign-in that follows, and drops any other.
func (s *server) keepNext(w http.ResponseWriter, r *http.Request) {
	next := r.URL.Query().Get("next")
	if !validNext(next) {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: nextCookie, Value: base64.RawURLEncoding.EncodeToString([]byte(next)), Path: "/login",
		MaxAge: nextMaxAge, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isTLS(r),
	})
}

// afterSession redirects to the kept return address, once, or to the fleet, and clears the cookie.
func (s *server) afterSession(w http.ResponseWriter, r *http.Request) {
	target := "/"
	if raw, err := base64.RawURLEncoding.DecodeString(cookieValue(r, nextCookie)); err == nil && validNext(string(raw)) {
		target = string(raw)
	}
	http.SetCookie(w, &http.Cookie{Name: nextCookie, Path: "/login", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: isTLS(r)})
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// invitePage is what /invite/{token} renders.
type invitePage struct {
	page
	Token  string
	Offer  hub.InvitationOffer
	Error  string
	Mode   string // "new", "signin", "accept" or "wrong"
	Signed string // the address of the signed-in person, for "wrong"
}

// inviteHeaders keeps the link out of caches and out of a Referer.
func inviteHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

// inviteGone answers every dead link the same way: unknown, expired, used, revoked or an address with no live user.
func inviteGone(w http.ResponseWriter) {
	inviteHeaders(w)
	http.Error(w, "this invitation link does not work", http.StatusNotFound)
}

// handleInviteForm serves GET /invite/{token}.
func (s *server) handleInviteForm(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	offer, err := s.svc.Invitation(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		inviteGone(w)
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	inviteHeaders(w)
	p := invitePage{page: page{Nav: "login", Version: s.version}, Token: token, Offer: offer, Mode: "new"}
	if offer.HasAccount {
		p.Mode = "signin"
		if v, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), ""); err == nil {
			if strings.EqualFold(v.User.Email, offer.Email) {
				p.Mode = "accept"
			} else {
				p.Mode, p.Signed = "wrong", v.User.Email
			}
		}
	}
	s.render(w, "invite", p)
}

// handleInvite serves POST /invite/{token}.
func (s *server) handleInvite(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	addr := clientAddr(r, s.trusted)
	if !s.limiter.Allow("ip:" + addr) {
		inviteHeaders(w)
		http.Error(w, "too many attempts; wait a while and try again", http.StatusTooManyRequests)
		return
	}
	offer, err := s.svc.Invitation(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		inviteGone(w)
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	inviteHeaders(w)
	var signedIn *hub.Viewer
	if v, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), ""); err == nil {
		signedIn = &v
	}
	var user *model.User
	if signedIn != nil {
		user = &signedIn.User
	}
	result, err := s.svc.AcceptInvitation(r.Context(), token, strings.TrimSpace(r.PostFormValue("name")),
		r.PostFormValue("password"), user, addr, r.UserAgent())
	switch {
	case errors.Is(err, store.ErrNotFound):
		inviteGone(w)
		return
	case errors.Is(err, hub.ErrPasswordTooShort):
		s.renderStatus(w, http.StatusBadRequest, "invite", invitePage{page: page{Nav: "login", Version: s.version},
			Token: token, Offer: offer, Mode: "new", Error: err.Error()})
		return
	case errors.Is(err, hub.ErrForbidden):
		http.Error(w, "this invitation is for "+offer.Email+"; sign in as that address", http.StatusForbidden)
		return
	case err != nil:
		s.serverError(w, err)
		return
	}
	if signedIn != nil {
		setCookie(w, r, orgCookie, offer.OrgID, int(hub.SessionTTL.Seconds()))
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	setCookie(w, r, orgCookie, offer.OrgID, int(hub.SessionTTL.Seconds()))
	s.finishPassword(w, r, result)
}
