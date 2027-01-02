package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The two cookies the dashboard sets. The session is the credential; the
// organization is only a preference, and it is checked against the viewer's
// memberships on every request, so a visitor who edits it in their browser
// selects nothing they could not have selected from the switcher.
const (
	sessionCookie = "machinator_session"
	orgCookie     = "machinator_org"
)

// viewerContextKey carries the signed-in viewer from requireViewer to the
// page. It is an unexported type so nothing outside this package can set it.
type viewerContextKey struct{}

// requireViewer resolves the session cookie and puts the viewer on the
// request. A visitor with no session, or one that has expired, is sent to the
// sign-in page — except under /ui/, which a script fetches: a redirect there
// would look like a successful response full of HTML, so it answers 401 and
// lets the page decide.
func (s *server) requireViewer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		viewer, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), cookieValue(r, orgCookie))
		if err != nil {
			if !errors.Is(err, hub.ErrUnauthorized) {
				s.serverError(w, err)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/ui/") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			clearCookie(w, r, sessionCookie)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), viewerContextKey{}, viewer)))
	})
}

// viewerFrom returns the viewer requireViewer attached to the request.
func viewerFrom(ctx context.Context) hub.Viewer {
	viewer, _ := ctx.Value(viewerContextKey{}).(hub.Viewer)
	return viewer
}

// canOperate reports whether role may create, edit or delete tenant data
// through the dashboard. Status pages are the first thing the dashboard
// changes (the organizations spec), and this is what a role means to
// it: owner, admin and operator may write, and viewer may only read.
func canOperate(role model.Role) bool {
	switch role {
	case model.RoleOwner, model.RoleAdmin, model.RoleOperator:
		return true
	default:
		return false
	}
}

// requireOperator wraps a handler that changes tenant data. It runs inside
// requireViewer, so the viewer is already on the request; a viewer role is
// refused with the same plain 403 notFound and serverError already answer
// in, never by hiding the page that led here. Reusable by any later write.
func (s *server) requireOperator(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !canOperate(viewerFrom(r.Context()).Role) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// loginPage is what "/login" renders. Error is a sentence a visitor may read;
// what actually went wrong is in the hub's log.
type loginPage struct {
	page
	Email string
	Error string
}

// handleLoginForm serves GET /login. A visitor who is already signed in is
// sent to the fleet rather than shown a form they do not need.
func (s *server) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	if _, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), ""); err == nil {
		if next := r.URL.Query().Get("next"); validNext(next) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.keepNext(w, r)
	s.render(w, "login", loginPage{page: page{Nav: "login", Version: s.version}})
}

// handleLogin serves POST /login. Every failure but the rate limit is the
// same sentence: which half of the credential was wrong is not a visitor's
// to learn. The rate limit is checked first and named honestly -- it is not a
// property of the credential at all, so there is nothing it would leak.
func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.render(w, "login", loginPage{page: page{Nav: "login", Version: s.version}, Error: "could not read the form"})
		return
	}
	email := strings.TrimSpace(strings.ToLower(r.PostFormValue("email")))
	addr := clientAddr(r, s.trusted)

	// Both dimensions are checked, and counted, on every attempt: a guessed
	// password against one account from many addresses is stopped by the
	// email key, and one address trying many accounts is stopped by the
	// address key.
	if !s.limiter.Allow("email:"+email) || !s.limiter.Allow("ip:"+addr) {
		s.renderStatus(w, http.StatusTooManyRequests, "login", loginPage{
			page:  page{Nav: "login", Version: s.version},
			Email: email,
			Error: "too many attempts; wait a while and try again",
		})
		return
	}

	result, err := s.svc.SignIn(r.Context(), email, r.PostFormValue("password"), addr, r.UserAgent())
	if err != nil {
		if !errors.Is(err, hub.ErrUnauthorized) {
			s.serverError(w, err)
			return
		}
		s.renderStatus(w, http.StatusUnauthorized, "login", loginPage{
			page:  page{Nav: "login", Version: s.version},
			Email: email,
			Error: "that email and password do not match an account",
		})
		return
	}
	s.finishPassword(w, r, result)
}

// clientAddr is the address handleLogin records on a new session and counts
// the rate limit against, as a string: netaccess.ClientIP's decision, or ""
// when even the connection's own peer address could not be parsed.
func clientAddr(r *http.Request, trusted netaccess.CIDRList) string {
	ip := netaccess.ClientIP(r, trusted)
	if ip == nil {
		return ""
	}
	return ip.String()
}

// handleLogout serves POST /logout: the session row goes, and so does the
// cookie that named it.
func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if secret := cookieValue(r, sessionCookie); secret != "" {
		if err := s.svc.SignOut(r.Context(), secret); err != nil {
			s.log.Error("web: sign out", "error", err)
		}
	}
	clearCookie(w, r, sessionCookie)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// handleSwitchOrganization serves POST /organization: it remembers which of
// the viewer's organizations they are looking at. The choice is only a
// preference -- Viewer checks it against the memberships on every request --
// so an id that names an organization they do not belong to changes nothing.
func (s *server) handleSwitchOrganization(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	setCookie(w, r, orgCookie, r.PostFormValue("org"), int(hub.SessionTTL.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// cookieValue reads one cookie, or "" when the request carries none.
func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// setCookie writes one of the dashboard's cookies. HttpOnly keeps a script
// from reading the session; SameSite=Lax keeps another site from posting to
// the dashboard with it while still letting an ordinary link work.
func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isTLS(r),
	})
}

// clearCookie expires one of them.
func clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	setCookie(w, r, name, "", -1)
}

// isTLS reports whether the visitor's connection is encrypted. The hub itself
// listens on plain HTTP and TLS is the reverse proxy's job, so the proxy's own
// X-Forwarded-Proto is the only thing that knows -- which is why it is
// trusted here and nowhere else.
func isTLS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}
