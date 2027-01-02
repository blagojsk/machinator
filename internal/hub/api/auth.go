package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// contextKey keeps this package's context values out of collision with
// anything else that might set one on the same request.
type contextKey int

const (
	hostContextKey contextKey = iota
	principalContextKey
)

// bearerToken extracts the secret from an Authorization: Bearer header. Its
// absence or malformed shape is the caller presenting no credential at all,
// which every endpoint answers with the same 401.
func bearerToken(r *http.Request) (string, bool) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return "", false
	}
	secret := strings.TrimSpace(h[len(prefix):])
	if secret == "" {
		return "", false
	}
	return secret, true
}

// requireHost is the /api/agent/* middleware: it resolves the bearer token
// through AuthenticateHost and never through AuthenticateToken, so a client's
// API token can never be presented as a host's. The host it attaches carries
// the organization every row the request writes will belong to.
func (a *api) requireHost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		host, err := a.svc.AuthenticateHost(r.Context(), secret)
		if err != nil {
			writeCredentialError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), hostContextKey, host)))
	}
}

// requireToken is every other endpoint's middleware: it resolves the bearer
// token through AuthenticateToken and never through AuthenticateHost, and
// attaches the principal it resolved to. That principal is where every
// handler below gets its organization -- never from the path, the query or
// the body.
func (a *api) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		principal, err := a.svc.AuthenticateToken(r.Context(), secret)
		if err != nil {
			writeCredentialError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), principalContextKey, principal)))
	}
}

// writeCredentialError answers a credential that did not get through. Every
// refusal is the same 401 -- which half of it was wrong is not a caller's to
// learn -- except the one that is not about the credential at all: a token or
// a host token of an organization whose subscription has lapsed authenticated
// perfectly well, and what is missing is a payment.
func writeCredentialError(w http.ResponseWriter, err error) {
	if errors.Is(err, hub.ErrOrganizationDisabled) {
		writeError(w, http.StatusPaymentRequired, "subscription lapsed")
		return
	}
	writeError(w, http.StatusUnauthorized, "unauthorized")
}

// requireScope gates an action endpoint on scope. It runs after requireToken,
// which is what puts a principal in the context for it to check.
func requireScope(scope model.Scope, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !principalFrom(r.Context()).Has(scope) {
			writeError(w, http.StatusForbidden, "forbidden: "+string(scope)+" scope required")
			return
		}
		next(w, r)
	}
}

// hostFrom returns the host requireHost attached to the request.
func hostFrom(ctx context.Context) model.Host {
	host, _ := ctx.Value(hostContextKey).(model.Host)
	return host
}

// principalFrom returns the principal requireToken attached to the request.
func principalFrom(ctx context.Context) model.Principal {
	principal, _ := ctx.Value(principalContextKey).(model.Principal)
	return principal
}
