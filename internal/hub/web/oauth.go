package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/oauth"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// oauthFields are the parameters of an authorization request that travel from the consent page's form back to it.
var oauthFields = []string{"client_id", "redirect_uri", "response_type", "code_challenge", "code_challenge_method",
	"state", "scope", "resource"}

// consentPage is what GET /oauth/authorize renders.
type consentPage struct {
	page
	Heading    string
	ClientName string
	Consent    hub.OAuthConsent
	Fields     [][2]string
	Switch     bool
	Action     string
}

func oauthRequest(values url.Values) hub.OAuthRequest {
	return hub.OAuthRequest{
		ClientID: values.Get("client_id"), RedirectURI: values.Get("redirect_uri"), ResponseType: values.Get("response_type"),
		CodeChallenge: values.Get("code_challenge"), CodeChallengeMethod: values.Get("code_challenge_method"),
		State: values.Get("state"), Scope: values.Get("scope"), Resource: values.Get("resource"), OrgID: values.Get("org"),
	}
}

// consentHeading leads with where the grant would be sent, since the client's name is whatever a stranger registered.
func consentHeading(redirectURI, organization string) string {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "An application is asking for access to " + organization
	}
	if h := u.Hostname(); h == "127.0.0.1" || h == "::1" || h == "localhost" {
		return "an application on this computer (port " + u.Port() + ") is asking for access to " + organization
	}
	return u.Host + " is asking for access to " + organization
}

func (s *server) oauthRefusal(w http.ResponseWriter, viewer hub.Viewer, status int, heading, body string) {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	s.renderStatus(w, status, "message", messagePage{
		page: page{Version: s.version, Viewer: viewer}, Title: "Authorization", Heading: heading, Body: body,
	})
}

// handleAuthorize serves GET /oauth/authorize. It sits outside the session gate so that a visitor with no session is
// sent to /login with the whole request as the page to return to.
func (s *server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.RequestURI()) > MaxNextBytes {
		s.oauthRefusal(w, hub.Viewer{}, http.StatusBadRequest, "Request too long",
			"This request is too long to survive a sign-in. Ask the application to send a shorter one.")
		return
	}
	viewer, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), cookieValue(r, orgCookie))
	if err != nil {
		if !errors.Is(err, hub.ErrUnauthorized) {
			s.serverError(w, err)
			return
		}
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	values := r.URL.Query()
	consent, err := s.svc.OAuthConsent(r.Context(), viewer, oauthRequest(values))
	if err != nil {
		s.consentError(w, viewer, err)
		return
	}
	fields := make([][2]string, 0, len(oauthFields))
	for _, name := range oauthFields {
		fields = append(fields, [2]string{name, values.Get(name)})
	}
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "consent", consentPage{
		page: s.newPage(r.Context(), "consent", viewer), Consent: consent, Fields: fields,
		Heading:    consentHeading(values.Get("redirect_uri"), consent.Organization.Name),
		ClientName: consent.Client.Name, Switch: len(consent.Memberships) > 1, Action: oauth.AuthorizePath,
	})
}

func (s *server) consentError(w http.ResponseWriter, viewer hub.Viewer, err error) {
	switch {
	case errors.Is(err, hub.ErrNoOrganization):
		s.oauthRefusal(w, viewer, http.StatusForbidden, "No organization",
			"You belong to no organization, so there is nothing to give access to.")
	case errors.Is(err, hub.ErrOAuthRequest):
		s.oauthRefusal(w, viewer, http.StatusBadRequest, "This request cannot be shown",
			"The application sent a request this hub will not act on: "+strings.TrimPrefix(err.Error(),
				hub.ErrOAuthRequest.Error()+": "))
	default:
		s.serverError(w, err)
	}
}

// handleAuthorizeDecision serves POST /oauth/authorize: the person's yes or no. Every parameter is checked again, since
// a form is not a promise.
func (s *server) handleAuthorizeDecision(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	req := oauthRequest(r.PostForm)
	var target url.Values
	if r.PostFormValue("decision") != "approve" {
		if _, err := s.svc.CheckOAuthRequest(r.Context(), req); err != nil {
			s.consentError(w, viewer, err)
			return
		}
		target = url.Values{"error": {"access_denied"}}
	} else {
		code, _, err := s.svc.AuthorizeOAuth(r.Context(), viewer, req)
		if err != nil {
			s.consentError(w, viewer, err)
			return
		}
		target = url.Values{"code": {code}}
	}
	if req.State != "" {
		target.Set("state", req.State)
	}
	u, err := url.Parse(req.RedirectURI)
	if err != nil {
		s.serverError(w, err)
		return
	}
	q := u.Query()
	for k, v := range target {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// tokensPage is what /settings/tokens renders.
type tokensPage struct {
	page
	Tokens []model.Token
}

// handleTokens serves GET /settings/tokens.
func (s *server) handleTokens(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	tokens, err := s.svc.Tokens(r.Context(), viewer)
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "tokens", tokensPage{page: s.newPage(r.Context(), "tokens", viewer), Tokens: tokens})
}

// handleRevokeToken serves POST /settings/tokens/{id}/revoke.
func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "token")
		return
	}
	if err := s.svc.RevokeToken(r.Context(), viewerFrom(r.Context()), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "token")
			return
		}
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/tokens", http.StatusSeeOther)
}
