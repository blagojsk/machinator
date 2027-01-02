// Package oauth is the hub as an OAuth 2.1 authorization server for the MCP clients that cannot carry a static
// bearer token: the three metadata documents, dynamic client registration and the token endpoint. The consent page and
// the tokens page are the dashboard's, in internal/hub/web; every rule is [hub.Service]'s, and a handler here parses,
// calls and encodes.
package oauth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/blagojsk/machinator/v2/internal/hub"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
)

// The paths this package serves, which the hub mounts, and the consent page's, which the dashboard mounts and the
// metadata names.
const (
	// ProtectedResourcePath is the protected resource metadata document; the same document is also served under
	// ProtectedResourcePath + mcpserver.Path.
	ProtectedResourcePath = "/.well-known/oauth-protected-resource"
	// AuthorizationServerPath is the authorization server metadata document.
	AuthorizationServerPath = "/.well-known/oauth-authorization-server"
	// RegisterPath is dynamic client registration.
	RegisterPath = "/oauth/register"
	// TokenPath is the token endpoint.
	TokenPath = "/oauth/token"
	// AuthorizePath is the consent page, served by the dashboard.
	AuthorizePath = "/oauth/authorize"
)

// Paths lists what the hub mounts [Handler] at.
var Paths = []string{ProtectedResourcePath, ProtectedResourcePath + mcpserver.Path, AuthorizationServerPath,
	RegisterPath, TokenPath}

const (
	maxRegistrationBody = 16 << 10
	maxTokenBody        = 64 << 10
	registrationLimit   = 10
)

// ResourceMetadataURL is where the protected resource metadata of /mcp is, which a 401 there names.
func ResourceMetadataURL(issuer string) string {
	return strings.TrimRight(issuer, "/") + ProtectedResourcePath + mcpserver.Path
}

// Handler serves the five paths of [Paths] for the issuer, which is the hub's public URL; a trailing slash on it is cut.
// trusted is the list of proxies whose forwarded address is believed and limiter counts registrations per address.
func Handler(svc *hub.Service, issuer string, trusted netaccess.CIDRList, limiter *netaccess.RateLimiter,
	logger *slog.Logger) http.Handler {
	issuer = strings.TrimRight(issuer, "/")
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	h := &handler{svc: svc, trusted: trusted, limiter: limiter, log: logger}
	h.resource = mustJSON(oauthex.ProtectedResourceMetadata{
		Resource:             issuer + mcpserver.Path,
		AuthorizationServers: []string{issuer},
		ScopesSupported:      []string{"read", "act"},
	})
	h.server = mustJSON(oauthex.AuthServerMeta{
		Issuer:                            issuer,
		AuthorizationEndpoint:             issuer + AuthorizePath,
		TokenEndpoint:                     issuer + TokenPath,
		RegistrationEndpoint:              issuer + RegisterPath,
		ScopesSupported:                   []string{"read", "act"},
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethodsSupported: []string{"none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ProtectedResourcePath, h.document(h.resource))
	mux.HandleFunc("GET "+ProtectedResourcePath+mcpserver.Path, h.document(h.resource))
	mux.HandleFunc("GET "+AuthorizationServerPath, h.document(h.server))
	mux.HandleFunc("POST "+RegisterPath, h.register)
	mux.HandleFunc("POST "+TokenPath, h.token)
	return mux
}

type handler struct {
	svc      *hub.Service
	trusted  netaccess.CIDRList
	limiter  *netaccess.RateLimiter
	log      *slog.Logger
	resource []byte
	server   []byte
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func (h *handler) document(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}

// register is POST /oauth/register.
func (h *handler) register(w http.ResponseWriter, r *http.Request) {
	if !h.limiter.Allow("ip:" + netaccess.ClientIP(r, h.trusted).String()) {
		writeError(w, http.StatusTooManyRequests, "temporarily_unavailable")
		return
	}
	var meta oauthex.ClientRegistrationMetadata
	r.Body = http.MaxBytesReader(w, r.Body, maxRegistrationBody)
	if err := json.NewDecoder(r.Body).Decode(&meta); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_client_metadata")
		return
	}
	client, err := h.svc.RegisterOAuthClient(r.Context(), meta.ClientName, meta.RedirectURIs)
	switch {
	case errors.Is(err, hub.ErrInvalidRedirectURI):
		writeError(w, http.StatusBadRequest, "invalid_redirect_uri")
	case errors.Is(err, hub.ErrInvalidClientMetadata):
		writeError(w, http.StatusBadRequest, "invalid_client_metadata")
	case errors.Is(err, hub.ErrRegistrationFull):
		writeError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	case err != nil:
		h.log.Error("oauth: register client", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error")
	default:
		resp := oauthex.ClientRegistrationResponse{
			ClientRegistrationMetadata: oauthex.ClientRegistrationMetadata{
				RedirectURIs: client.RedirectURIs, TokenEndpointAuthMethod: "none",
				GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
				ClientName: client.Name,
			},
			ClientID: client.ID, ClientIDIssuedAt: client.CreatedAt,
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(&resp)
	}
}

// token is POST /oauth/token.
func (h *handler) token(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil ||
		mt != "application/x-www-form-urlencoded" {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBody)
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	form := r.PostForm
	var tokens hub.OAuthTokens
	var err error
	switch form.Get("grant_type") {
	case "authorization_code":
		tokens, err = h.svc.ExchangeOAuthCode(r.Context(), hub.OAuthTokenRequest{
			Code: form.Get("code"), CodeVerifier: form.Get("code_verifier"), ClientID: form.Get("client_id"),
			RedirectURI: form.Get("redirect_uri"), Resource: form.Get("resource"),
		})
	case "refresh_token":
		tokens, err = h.svc.RefreshOAuthToken(r.Context(), form.Get("refresh_token"), form.Get("client_id"))
	default:
		writeError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	if errors.Is(err, hub.ErrInvalidGrant) {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if err != nil {
		h.log.Error("oauth: token", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": tokens.AccessToken, "token_type": "Bearer", "expires_in": tokens.ExpiresIn,
		"refresh_token": tokens.RefreshToken, "scope": tokens.Scope,
	})
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
