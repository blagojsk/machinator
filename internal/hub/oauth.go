package hub

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The refusals of the authorization server. Each is a typed answer the handlers turn into the OAuth error they owe.
var (
	// ErrInvalidRedirectURI is a registration naming a redirect URI that is not acceptable, or none.
	ErrInvalidRedirectURI = errors.New("invalid redirect uri")
	// ErrInvalidClientMetadata is a registration that breaks one of the limits.
	ErrInvalidClientMetadata = errors.New("invalid client metadata")
	// ErrRegistrationFull is a registration refused because the hub holds as many clients as it will.
	ErrRegistrationFull = errors.New("too many registered clients")
	// ErrOAuthRequest is an authorization request that is shown to the person and never redirected: its client or
	// redirect URI cannot be trusted with an answer, or it asks for what this server does not do.
	ErrOAuthRequest = errors.New("invalid authorization request")
	// ErrNoOrganization is a consent by a person who belongs to no organization.
	ErrNoOrganization = errors.New("no organization to consent in")
	// ErrInvalidGrant is every refusal at the token endpoint, which never says which check failed.
	ErrInvalidGrant = errors.New("invalid grant")
)

const (
	defaultMaxClients   = 10000
	maxRedirectURIs     = 10
	maxRedirectURILen   = 512
	maxClientNameLen    = 64
	unnamedClient       = "unnamed"
	minCodeVerifierLen  = 43
	maxCodeVerifierLen  = 128
	oauthMethodS256     = "S256"
	oauthResponseTypeOK = "code"
)

// Issuer is the authorization server's identifier: the public URL with no trailing slash, or "" where none is set.
func (s *Service) Issuer() string { return strings.TrimRight(s.publicURL, "/") }

// OAuthResource is the protected resource a consent names, or "" where the authorization server is off.
func (s *Service) OAuthResource() string { return s.oauthResource }

// RegisterOAuthClient registers a public client. The redirect URIs are judged by their parts, never by how their text
// begins, and the name is whatever a stranger typed, so it is cut to 64 characters of letters, digits, space and
// . - _.
func (s *Service) RegisterOAuthClient(ctx context.Context, name string, redirectURIs []string) (model.OAuthClient, error) {
	if len(redirectURIs) == 0 {
		return model.OAuthClient{}, fmt.Errorf("%w: redirect_uris is required", ErrInvalidRedirectURI)
	}
	if len(redirectURIs) > maxRedirectURIs {
		return model.OAuthClient{}, fmt.Errorf("%w: at most %d redirect uris", ErrInvalidClientMetadata, maxRedirectURIs)
	}
	for _, raw := range redirectURIs {
		if err := checkRedirectURI(raw); err != nil {
			return model.OAuthClient{}, err
		}
	}
	n, err := s.st.OAuthClientCount(ctx)
	if err != nil {
		return model.OAuthClient{}, err
	}
	limit := s.maxOAuthClients
	if limit <= 0 {
		limit = defaultMaxClients
	}
	if n >= limit {
		return model.OAuthClient{}, ErrRegistrationFull
	}
	return s.st.CreateOAuthClient(ctx, cleanClientName(name), redirectURIs)
}

// checkRedirectURI accepts an absolute https URL with a host, or an http one whose host is exactly a loopback name,
// with no fragment and no userinfo, of at most 512 characters.
func checkRedirectURI(raw string) error {
	if utf8.RuneCountInString(raw) > maxRedirectURILen || strings.Contains(raw, "#") {
		return fmt.Errorf("%w: %.40q", ErrInvalidRedirectURI, raw)
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.User != nil || u.Host == "" || u.Opaque != "" {
		return fmt.Errorf("%w: %.40q", ErrInvalidRedirectURI, raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if slices.Contains([]string{"127.0.0.1", "::1", "localhost"}, u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("%w: %.40q", ErrInvalidRedirectURI, raw)
}

func cleanClientName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	cleaned := b.String()
	if utf8.RuneCountInString(cleaned) > maxClientNameLen {
		cleaned = string([]rune(cleaned)[:maxClientNameLen])
	}
	if cleaned = strings.TrimSpace(cleaned); cleaned == "" {
		return unnamedClient
	}
	return cleaned
}

// OAuthRequest is what an authorization request carries, with the organization the person chose.
type OAuthRequest struct {
	ClientID            string
	RedirectURI         string
	ResponseType        string
	CodeChallenge       string
	CodeChallengeMethod string
	State               string
	Scope               string
	Resource            string
	OrgID               string
}

// OAuthConsent is what the consent page shows and what approving would grant.
type OAuthConsent struct {
	Client model.OAuthClient
	// Memberships are the organizations the person may choose among, with the role they hold in each.
	Memberships  []store.OrganizationMembership
	Organization model.Organization
	Role         model.Role
	// Scopes are the scopes the grant would carry, and ActDropped says act was asked for and is not theirs to give.
	Scopes     []model.Scope
	ActDropped bool
}

// CheckOAuthRequest judges a request before anything is shown: an unknown client, a redirect URI the client did not
// register, a response type that is not code, a method that is not S256, a missing challenge or a resource that is not
// this hub's are all [ErrOAuthRequest]. The redirect URI is compared by exact string.
func (s *Service) CheckOAuthRequest(ctx context.Context, req OAuthRequest) (model.OAuthClient, error) {
	if s.oauthResource == "" {
		return model.OAuthClient{}, fmt.Errorf("%w: not enabled", ErrOAuthRequest)
	}
	client, err := s.st.OAuthClient(ctx, req.ClientID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.OAuthClient{}, fmt.Errorf("%w: unknown client", ErrOAuthRequest)
		}
		return model.OAuthClient{}, err
	}
	if !slices.Contains(client.RedirectURIs, req.RedirectURI) {
		return model.OAuthClient{}, fmt.Errorf("%w: unregistered redirect uri", ErrOAuthRequest)
	}
	switch {
	case req.ResponseType != oauthResponseTypeOK:
		return model.OAuthClient{}, fmt.Errorf("%w: response_type must be code", ErrOAuthRequest)
	case req.CodeChallengeMethod != oauthMethodS256:
		return model.OAuthClient{}, fmt.Errorf("%w: code_challenge_method must be S256", ErrOAuthRequest)
	case len(req.CodeChallenge) < minCodeVerifierLen || len(req.CodeChallenge) > maxCodeVerifierLen:
		return model.OAuthClient{}, fmt.Errorf("%w: code_challenge is missing", ErrOAuthRequest)
	case req.Resource != s.oauthResource:
		return model.OAuthClient{}, fmt.Errorf("%w: resource is not this hub's", ErrOAuthRequest)
	}
	return client, nil
}

// OAuthConsent resolves a checked request for a signed-in person: the organization they chose among their
// memberships (their current one by default), and the scopes their role in it lets them give. A scope that is not
// theirs is dropped and said so, never the whole request.
func (s *Service) OAuthConsent(ctx context.Context, v Viewer, req OAuthRequest) (OAuthConsent, error) {
	client, err := s.CheckOAuthRequest(ctx, req)
	if err != nil {
		return OAuthConsent{}, err
	}
	memberships, err := s.st.MembershipsForUser(ctx, v.User.ID)
	if err != nil {
		return OAuthConsent{}, err
	}
	if len(memberships) == 0 {
		return OAuthConsent{}, ErrNoOrganization
	}
	chosen := memberships[0]
	want := req.OrgID
	if want == "" {
		want = v.Current.ID
	}
	if want != "" {
		found := false
		for _, m := range memberships {
			if m.Organization.ID == want {
				chosen, found = m, true
			}
		}
		if !found && req.OrgID != "" {
			return OAuthConsent{}, fmt.Errorf("%w: not a member of that organization", ErrOAuthRequest)
		}
	}
	asked := askedScopes(req.Scope)
	granted := make([]model.Scope, 0, len(asked))
	dropped := false
	for _, sc := range asked {
		if sc == model.ScopeAct && !chosen.Role.MayAct() {
			dropped = true
			continue
		}
		granted = append(granted, sc)
	}
	if len(granted) == 0 {
		granted = []model.Scope{model.ScopeRead}
	}
	return OAuthConsent{Client: client, Memberships: memberships, Organization: chosen.Organization, Role: chosen.Role,
		Scopes: granted, ActDropped: dropped}, nil
}

// askedScopes is the scopes a request names that this server knows, read first; none asked is read alone.
func askedScopes(scope string) []model.Scope {
	var out []model.Scope
	for _, name := range []model.Scope{model.ScopeRead, model.ScopeAct} {
		if slices.Contains(strings.Fields(scope), string(name)) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		out = []model.Scope{model.ScopeRead}
	}
	return out
}

// AuthorizeOAuth is a person's yes: it writes the code and the action event that names them. It takes the viewer,
// never a principal, so a token cannot consent. The code is returned once.
func (s *Service) AuthorizeOAuth(ctx context.Context, v Viewer, req OAuthRequest) (string, OAuthConsent, error) {
	consent, err := s.OAuthConsent(ctx, v, req)
	if err != nil {
		return "", OAuthConsent{}, err
	}
	code, err := s.st.Org(consent.Organization.ID).CreateOAuthCode(ctx, model.OAuthCode{
		ClientID: consent.Client.ID, UserID: v.User.ID, Scopes: consent.Scopes, RedirectURI: req.RedirectURI,
		CodeChallenge: req.CodeChallenge, Resource: req.Resource,
	})
	if err != nil {
		return "", OAuthConsent{}, err
	}
	user := v.User
	actor := model.Principal{OrgID: consent.Organization.ID, User: &user}
	s.action(ctx, actor, grantName(consent.Client, v.User.Email), fmt.Sprintf("%s granted %s to %s (%s)",
		v.User.Email, joinScopes(consent.Scopes), consent.Client.Name, clientID8(consent.Client)))
	return code, consent, nil
}

func joinScopes(scopes []model.Scope) string {
	names := make([]string, len(scopes))
	for i, sc := range scopes {
		names[i] = string(sc)
	}
	return strings.Join(names, " ")
}

// OAuthTokenRequest is what the token endpoint takes for the code grant.
type OAuthTokenRequest struct {
	Code         string
	CodeVerifier string
	ClientID     string
	RedirectURI  string
	Resource     string
}

// OAuthTokens is what the token endpoint answers with.
type OAuthTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
	Scope        string
}

func oauthTokens(g store.IssuedGrant) OAuthTokens {
	return OAuthTokens{AccessToken: g.AccessSecret, RefreshToken: g.RefreshSecret,
		ExpiresIn: int(model.OAuthAccessLife.Seconds()), Scope: joinScopes(g.Token.Scopes)}
}

// ExchangeOAuthCode spends a code for a grant. The client, redirect URI and resource must be the ones the code was
// written for and the verifier must hash to its challenge, the last compared in constant time; any failure is
// [ErrInvalidGrant] and leaves the code to be tried again with the right values inside its 60 seconds.
func (s *Service) ExchangeOAuthCode(ctx context.Context, req OAuthTokenRequest) (OAuthTokens, error) {
	check := func(c model.OAuthCode) error {
		sum := sha256.Sum256([]byte(req.CodeVerifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])
		ok := len(req.CodeVerifier) >= minCodeVerifierLen && len(req.CodeVerifier) <= maxCodeVerifierLen
		ok = subtle.ConstantTimeCompare([]byte(challenge), []byte(c.CodeChallenge)) == 1 && ok
		ok = c.ClientID == req.ClientID && c.RedirectURI == req.RedirectURI && c.Resource == req.Resource && ok
		if !ok {
			return ErrInvalidGrant
		}
		return nil
	}
	g, err := s.st.Across().ExchangeOAuthCodeAcrossOrganizations(ctx, req.Code, check, grantName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return OAuthTokens{}, ErrInvalidGrant
		}
		return OAuthTokens{}, err
	}
	return oauthTokens(g), nil
}

// grantName is the name a grant's token carries, and so the actor of every event the grant causes.
func grantName(client model.OAuthClient, email string) string {
	return fmt.Sprintf("oauth:%s:%s:%s", client.Name, email, clientID8(client))
}

// clientID8 is the short form of a client's id that a grant's name ends with.
func clientID8(client model.OAuthClient) string {
	return client.ID[:min(8, len(client.ID))]
}

// RefreshOAuthToken replaces a grant's two secrets. A refresh secret that has already been replaced revokes its grant
// and writes the event that says so; every refusal is [ErrInvalidGrant].
func (s *Service) RefreshOAuthToken(ctx context.Context, refresh, clientID string) (OAuthTokens, error) {
	g, err := s.st.Across().RefreshTokenAcrossOrganizations(ctx, refresh, clientID)
	if err == nil {
		return oauthTokens(g), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return OAuthTokens{}, err
	}
	revoked, err := s.st.Across().RevokeByRefreshFamilyAcrossOrganizations(ctx, refresh)
	if err == nil {
		actor := model.Principal{OrgID: revoked.OrgID, Token: &revoked}
		s.action(ctx, actor, revoked.Name, "grant revoked: a replaced refresh token was presented")
	} else if !errors.Is(err, store.ErrNotFound) {
		return OAuthTokens{}, err
	}
	return OAuthTokens{}, ErrInvalidGrant
}

// Tokens lists the tokens the viewer may see: every token of the organization for an owner or an admin, and the
// grants they consented to themselves for anyone below.
func (s *Service) Tokens(ctx context.Context, v Viewer) ([]model.Token, error) {
	if v.Current.ID == "" {
		return []model.Token{}, nil
	}
	org := s.st.Org(v.Current.ID)
	if v.Role == model.RoleOwner || v.Role == model.RoleAdmin {
		return org.ListTokens(ctx)
	}
	return org.TokensConsentedBy(ctx, v.User.ID)
}

// RevokeToken revokes a token the viewer may see and records who did. A token that is not theirs to see, or of another
// organization, is [store.ErrNotFound].
func (s *Service) RevokeToken(ctx context.Context, v Viewer, id int64) error {
	tokens, err := s.Tokens(ctx, v)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tokens, func(t model.Token) bool { return t.ID == id })
	if i < 0 {
		return fmt.Errorf("token %d: %w", id, store.ErrNotFound)
	}
	if err := s.st.Org(v.Current.ID).RevokeToken(ctx, id); err != nil {
		return err
	}
	s.action(ctx, v.Principal(), tokens[i].Name, fmt.Sprintf("token %s revoked", tokens[i].Name))
	return nil
}

// CreateTokenAs is the command line's door to minting a token in any organization, and actor names the operator in the
// event. The token and its event are one write, so one that fails leaves no token and the same call made again
// succeeds. The secret is returned once and is never in the event.
func (s *Service) CreateTokenAs(ctx context.Context, orgID, actor, name string, scopes []model.Scope,
	expiresAt time.Time, projectID string) (model.Token, string, error) {
	token, secret, e, err := s.st.Org(orgID).CreateTokenRecording(ctx, name, scopes, expiresAt, projectID,
		func(t model.Token) model.Event { return s.tokenEvent(t, actor, "created") })
	if err != nil {
		return model.Token{}, "", err
	}
	s.afterEvent(ctx, orgID, e)
	return token, secret, nil
}

// RevokeTokenAs is the command line's door to revoking a token: the operator who runs it owns the hub, so the token
// may be of any organization, and actor names them in the event. The revoke and its event are one write, so one that
// fails leaves the token live and a second run completes it. A token that is not there, or already revoked, is
// [store.ErrNotFound].
func (s *Service) RevokeTokenAs(ctx context.Context, id int64, actor string) error {
	token, err := s.st.Across().TokenAcrossOrganizations(ctx, id)
	if err != nil {
		return err
	}
	e, err := s.st.Org(token.OrgID).RevokeTokenRecording(ctx, id, s.tokenEvent(token, actor, "revoked"))
	if err != nil {
		return err
	}
	s.afterEvent(ctx, token.OrgID, e)
	return nil
}

// RotateTokenAs is the command line's door to rotating a token, on the same terms as [Service.RevokeTokenAs]: the
// rotation and its event are one write, so a failed event leaves the original token as it was and no secret exists.
// It returns the new token and its secret, shown once.
func (s *Service) RotateTokenAs(ctx context.Context, id int64, actor string) (model.Token, string, error) {
	old, err := s.st.Across().TokenAcrossOrganizations(ctx, id)
	if err != nil {
		return model.Token{}, "", err
	}
	token, secret, e, err := s.st.Org(old.OrgID).RotateTokenRecording(ctx, id, func(t model.Token) model.Event {
		return s.tokenEvent(t, actor, "rotated")
	})
	if err != nil {
		return model.Token{}, "", err
	}
	s.afterEvent(ctx, old.OrgID, e)
	return token, secret, nil
}

// tokenEvent is the action event of something an operator did to a token.
func (s *Service) tokenEvent(token model.Token, actor, verb string) model.Event {
	return model.Event{
		At:       s.now(),
		Kind:     model.EventAction,
		Subject:  token.Name,
		Message:  fmt.Sprintf("token %s %s", token.Name, verb),
		Severity: model.Info,
		Actor:    actor,
	}
}
