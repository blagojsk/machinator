// Package oidc signs a person in through one OpenID Connect issuer: discovery, the authorization URL, the code
// exchange with PKCE and the verification of an RS256 ID token.
//
// It knows no user. No error it returns holds a secret, a code, a verifier, a nonce or a token.
package oidc

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnavailable means the issuer's discovery, keys or token endpoint did not answer usably.
	ErrUnavailable = errors.New("oidc: the issuer is unavailable")
	// ErrRemembered accompanies an ErrUnavailable whose cause an earlier call already returned: nothing was asked.
	ErrRemembered = errors.New("not asked again within a minute")
	// ErrCodeRefused means the token endpoint refused the code itself: it is stale, spent or another attempt's.
	ErrCodeRefused = errors.New("oidc: the issuer refused the code")
	// ErrInvalidToken means the ID token failed a check.
	ErrInvalidToken = errors.New("oidc: the ID token is not valid")
)

const (
	discoveryTTL = time.Hour
	keysTTL      = time.Hour
	retryAfter   = time.Minute
	timeout      = 10 * time.Second
	maxResponse  = 1 << 20
	maxSubject   = 255
	minKeyBits   = 2048
	iatLeeway    = time.Minute
	maxErrorCode = 64
	errorCodeSet = "abcdefghijklmnopqrstuvwxyz_"
)

// Config is one issuer and the client registered at it.
type Config struct {
	// Issuer is the issuer identifier, exactly as the issuer states it.
	Issuer string
	// ClientID and ClientSecret are the client registered there.
	ClientID, ClientSecret string
	// RedirectURL is where the issuer sends the browser back to.
	RedirectURL string
	// Client makes the requests; nil means the default transport. It is copied, not changed.
	Client *http.Client
	// Clock tells the time; nil means time.Now.
	Clock func() time.Time
}

// Identity is who the issuer says signed in. Email is the issuer's word and is not verified.
type Identity struct {
	Subject string
	Email   string
}

// Provider talks to one issuer and caches its discovery document and keys. It is safe for concurrent use.
type Provider struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	doc         document
	docAt       time.Time
	docFailed   time.Time
	docErr      error
	keys        map[string]*rsa.PublicKey
	keysAt      time.Time
	keysFailed  time.Time
	keysErr     error
	refetchedAt time.Time
}

type document struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// New returns a Provider for cfg. It makes no request.
func New(cfg Config) *Provider {
	client := &http.Client{}
	if cfg.Client != nil {
		*client = *cfg.Client
	}
	client.Timeout = timeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	now := cfg.Clock
	if now == nil {
		now = time.Now
	}
	return &Provider{cfg: cfg, client: client, now: now}
}

// AuthURL returns where to send the browser to start one attempt.
func (p *Provider) AuthURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	doc, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", unavailable("discovery", "the authorization endpoint is not a URL")
	}
	challenge := sha256.Sum256([]byte(verifier))
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("scope", "openid email")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", p.cfg.RedirectURL)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange trades an authorization code for the identity in its ID token, which must carry nonce.
func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (Identity, error) {
	doc, err := p.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Identity{}, unavailable("token", "the endpoint is not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// RFC 6749 section 2.3.1: both are form-encoded before they are joined.
	req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	var reply struct {
		IDToken string `json:"id_token"`
	}
	if err := p.fetch(req, "token", &reply); err != nil {
		return Identity{}, err
	}
	return p.verify(ctx, reply.IDToken, nonce)
}

// fetch sends req and decodes a 200 answer of at most maxResponse bytes into v.
func (p *Provider) fetch(req *http.Request, step string, v any) error {
	req.Header.Set("Accept", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return unavailable(step, "the issuer did not answer")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return refused(step, res)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return unavailable(step, "the answer could not be read")
	}
	if len(body) > maxResponse {
		return unavailable(step, "the answer is too large")
	}
	if err := json.Unmarshal(body, v); err != nil {
		return unavailable(step, "the answer is not the expected JSON")
	}
	return nil
}

// refused names an answer other than 200 by its status and, when the body has one, its OAuth error code.
func refused(step string, res *http.Response) error {
	var reply struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, maxResponse)).Decode(&reply)
	why := fmt.Sprintf("status %d", res.StatusCode)
	// The code is the issuer's text, so only the shape RFC 6749 gives one is repeated.
	if len(reply.Error) > 0 && len(reply.Error) <= maxErrorCode && strings.Trim(reply.Error, errorCodeSet) == "" {
		why += ", " + reply.Error
		if step == "token" && reply.Error == "invalid_grant" {
			return ErrCodeRefused
		}
	}
	return unavailable(step, why)
}

func (p *Provider) get(ctx context.Context, step, address string, v any) error {
	// What this fetches is cached for everybody, so one visitor giving up must not be remembered as a failure.
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, address, nil)
	if err != nil {
		return unavailable(step, "the address is not a URL")
	}
	return p.fetch(req, step, v)
}

func (p *Provider) discover(ctx context.Context) (document, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if !p.docAt.IsZero() && now.Sub(p.docAt) < discoveryTTL {
		return p.doc, nil
	}
	if p.docErr != nil && now.Sub(p.docFailed) < retryAfter {
		return document{}, fmt.Errorf("%w (%w)", p.docErr, ErrRemembered)
	}
	var doc document
	err := p.get(ctx, "discovery", strings.TrimSuffix(p.cfg.Issuer, "/")+"/.well-known/openid-configuration", &doc)
	switch {
	case err != nil:
	case doc.Issuer != p.cfg.Issuer:
		err = unavailable("discovery", "the document names another issuer")
	case !p.secureURL(doc.AuthorizationEndpoint) || !p.secureURL(doc.TokenEndpoint) || !p.secureURL(doc.JWKSURI):
		err = unavailable("discovery", "an endpoint is missing or is not https")
	}
	if err != nil {
		p.docErr, p.docFailed = err, now
		return document{}, err
	}
	p.doc, p.docAt, p.docErr = doc, now, nil
	return doc, nil
}

// secureURL accepts https, and http to a loopback host only when the issuer is itself http on one.
func (p *Provider) secureURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		issuer, err := url.Parse(p.cfg.Issuer)
		return err == nil && issuer.Scheme == "http" && loopback(issuer.Hostname()) && loopback(u.Hostname())
	}
	return false
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// key returns the public key a token's kid names, or nil when the issuer publishes none that fits. A cached key
// that is the failed one counts as missing.
func (p *Provider) key(ctx context.Context, kid string, failed *rsa.PublicKey) (*rsa.PublicKey, error) {
	doc, err := p.discover(ctx)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	fresh := !p.keysAt.IsZero() && now.Sub(p.keysAt) < keysTTL
	if fresh {
		if k := pick(p.keys, kid); k != nil && k != failed {
			return k, nil
		}
		if !p.refetchedAt.IsZero() && now.Sub(p.refetchedAt) < retryAfter {
			return nil, nil
		}
		p.refetchedAt = now
	} else if p.keysErr != nil && now.Sub(p.keysFailed) < retryAfter {
		return nil, fmt.Errorf("%w (%w)", p.keysErr, ErrRemembered)
	}
	keys, err := p.fetchKeys(ctx, doc.JWKSURI)
	if err != nil {
		p.keysErr, p.keysFailed = err, now
		return nil, err
	}
	p.keys, p.keysAt, p.keysErr = keys, now, nil
	return pick(keys, kid), nil
}

func pick(keys map[string]*rsa.PublicKey, kid string) *rsa.PublicKey {
	if kid == "" && len(keys) == 1 {
		for _, k := range keys {
			return k
		}
	}
	return keys[kid]
}

// fetchKeys reads the issuer's RSA signing keys of at least minKeyBits by kid.
func (p *Provider) fetchKeys(ctx context.Context, address string) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := p.get(ctx, "keys", address, &set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		exponent := new(big.Int).SetBytes(e)
		modulus := new(big.Int).SetBytes(n)
		if errN != nil || errE != nil || exponent.BitLen() > 31 || exponent.Int64() < 3 || modulus.BitLen() < minKeyBits {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}
	}
	return keys, nil
}

type claims struct {
	Issuer   string          `json:"iss"`
	Subject  string          `json:"sub"`
	Audience audience        `json:"aud"`
	Party    string          `json:"azp"`
	Expires  *float64        `json:"exp"`
	Issued   *float64        `json:"iat"`
	Nonce    string          `json:"nonce"`
	Email    json.RawMessage `json:"email"`
}

// audience is the aud claim, a string or a list of them.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}

func (p *Provider) verify(ctx context.Context, token, nonce string) (Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Identity{}, invalid("it is not a signed token")
	}
	var header struct {
		Alg  string          `json:"alg"`
		Kid  string          `json:"kid"`
		Crit json.RawMessage `json:"crit"`
	}
	if !decodePart(parts[0], &header) {
		return Identity{}, invalid("the header cannot be read")
	}
	if header.Alg != "RS256" || header.Crit != nil {
		return Identity{}, invalid("it is not signed as RS256")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Identity{}, invalid("the signature cannot be read")
	}
	key, err := p.key(ctx, header.Kid, nil)
	if err != nil {
		return Identity{}, err
	}
	if key == nil {
		return Identity{}, invalid("the issuer publishes no key for it")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	verified := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) == nil
	// A token that names no key gives no sign that the issuer's one key was replaced but a signature that fails.
	if !verified && header.Kid == "" {
		next, err := p.key(ctx, "", key)
		if err != nil {
			return Identity{}, err
		}
		verified = next != nil && rsa.VerifyPKCS1v15(next, crypto.SHA256, digest[:], sig) == nil
	}
	if !verified {
		return Identity{}, invalid("the signature does not verify")
	}
	var c claims
	if !decodePart(parts[1], &c) {
		return Identity{}, invalid("the claims cannot be read")
	}
	return p.check(c, nonce)
}

func (p *Provider) check(c claims, nonce string) (Identity, error) {
	now := float64(p.now().Unix())
	switch {
	case c.Issuer != p.cfg.Issuer:
		return Identity{}, invalid("it is from another issuer")
	case !slices.Contains(c.Audience, p.cfg.ClientID):
		return Identity{}, invalid("it is for another client")
	case len(c.Audience) > 1 && c.Party != p.cfg.ClientID:
		return Identity{}, invalid("its authorized party is not this client")
	case c.Expires == nil || *c.Expires <= now:
		return Identity{}, invalid("it has expired")
	case c.Issued == nil || *c.Issued > now+iatLeeway.Seconds():
		return Identity{}, invalid("it was issued in the future")
	case nonce == "" || subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1:
		return Identity{}, invalid("its nonce is not this attempt's")
	case c.Subject == "" || len(c.Subject) > maxSubject:
		return Identity{}, invalid("its subject is empty or too long")
	}
	id := Identity{Subject: c.Subject}
	// An email that is not a string is left empty: nothing is decided by it.
	_ = json.Unmarshal(c.Email, &id.Email)
	return id, nil
}

func decodePart(part string, v any) bool {
	b, err := base64.RawURLEncoding.DecodeString(part)
	return err == nil && json.Unmarshal(b, v) == nil
}

func unavailable(step, why string) error { return fmt.Errorf("%w: %s: %s", ErrUnavailable, step, why) }

func invalid(why string) error { return fmt.Errorf("%w: %s", ErrInvalidToken, why) }
