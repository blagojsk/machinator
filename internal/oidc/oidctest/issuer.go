// Package oidctest runs an OpenID Connect issuer for tests and for driving the sign-in in a browser.
//
// It signs in whoever Subject and Email name, with no page of its own. The hooks bend what it answers; set them and
// the fields between requests, never during one.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// The paths the issuer serves.
const (
	// DiscoveryPath is where the discovery document is read.
	DiscoveryPath = "/.well-known/openid-configuration"
	// KeysPath is where the key set is read.
	KeysPath = "/keys"
	// AuthorizePath is where the browser is sent to sign in.
	AuthorizePath = "/authorize"
	// TokenPath is where a code is traded for a token.
	TokenPath = "/token"
	// SignInPath, asked with sub and email, changes who the next authorization signs in: for a browser drive.
	SignInPath = "/as"
)

// Issuer is one running OpenID Connect issuer.
type Issuer struct {
	// URL is the issuer identifier and the address it serves on.
	URL string
	// ClientID and ClientSecret are the one client the issuer knows.
	ClientID, ClientSecret string
	// Subject and Email are who the next authorization signs in.
	Subject, Email string
	// Clock stamps iat and exp.
	Clock func() time.Time
	// Discovery, Claims and Header edit the discovery document and the ID token's parts before they are sent.
	Discovery, Claims, Header func(map[string]any)
	// Keys edits each key of the published set.
	Keys func(map[string]any)
	// Token rewrites the signed ID token.
	Token func(string) string

	server *httptest.Server

	mu        sync.Mutex
	key       *rsa.PrivateKey
	down      bool
	hits      map[string]int
	answers   map[string]http.HandlerFunc
	codes     map[string]grant
	lastAuth  string
	lastToken string
}

type grant struct {
	challenge, nonce, redirectURI, subject, email string
}

var processKey = sync.OnceValue(newKey)

func newKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

func newIssuer() *Issuer {
	return &Issuer{
		ClientID: "machinator-hub", ClientSecret: "test client+secret:1",
		Subject: "subject-1", Email: "ada@example.com", Clock: time.Now,
		key: processKey(), hits: map[string]int{}, answers: map[string]http.HandlerFunc{}, codes: map[string]grant{},
	}
}

// New starts an issuer on a TLS test server that Client trusts, closed when the test ends.
func New(t testing.TB) *Issuer {
	t.Helper()
	i := newIssuer()
	i.server = httptest.NewTLSServer(i)
	i.URL = i.server.URL
	t.Cleanup(i.Close)
	return i
}

// Listen starts an issuer in clear on a loopback address, for a browser and a hub started by hand.
func Listen(addr string) (*Issuer, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("oidctest: listen address: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("oidctest: %q is not a loopback address", host)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("oidctest: listen: %w", err)
	}
	i := newIssuer()
	i.server = &httptest.Server{Listener: l, Config: &http.Server{Handler: i, ReadHeaderTimeout: 10 * time.Second}}
	i.server.Start()
	i.URL = i.server.URL
	return i, nil
}

// Close stops the server.
func (i *Issuer) Close() { i.server.Close() }

// Client returns an HTTP client that trusts the issuer's certificate.
func (i *Issuer) Client() *http.Client { return i.server.Client() }

// SignInAs sets Subject and Email while the issuer is serving.
func (i *Issuer) SignInAs(subject, email string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.Subject, i.Email = subject, email
}

// RotateKey replaces the signing key and the published set.
func (i *Issuer) RotateKey() { i.UseKey(newKey()) }

// UseKey signs with k and publishes it alone.
func (i *Issuer) UseKey(k *rsa.PrivateKey) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.key = k
}

// PublicKey returns the key the issuer publishes.
func (i *Issuer) PublicKey() *rsa.PublicKey {
	i.mu.Lock()
	defer i.mu.Unlock()
	return &i.key.PublicKey
}

// Down makes every path answer 503 until it is called with false.
func (i *Issuer) Down(down bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.down = down
}

// Respond answers path with h instead of the issuer's own answer; a nil h restores it.
func (i *Issuer) Respond(path string, h http.HandlerFunc) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.answers[path] = h
}

// Hits returns how many requests path has had.
func (i *Issuer) Hits(path string) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.hits[path]
}

// LastAuthorization returns the Authorization header of the last token request, as sent.
func (i *Issuer) LastAuthorization() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.lastAuth
}

// LastIDToken returns the last ID token issued.
func (i *Issuer) LastIDToken() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.lastToken
}

// Authorize does what a browser does at the authorization endpoint and returns where it is sent back to.
func (i *Issuer) Authorize(t testing.TB, client *http.Client, authURL string) string {
	t.Helper()
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Get(authURL)
	if err != nil {
		t.Fatalf("oidctest: authorize: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("oidctest: authorize: status %d", res.StatusCode)
	}
	return res.Header.Get("Location")
}

// ServeHTTP serves the issuer's paths.
func (i *Issuer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	i.hits[r.URL.Path]++
	down, answer := i.down, i.answers[r.URL.Path]
	i.mu.Unlock()
	switch {
	case down:
		w.WriteHeader(http.StatusServiceUnavailable)
	case answer != nil:
		answer(w, r)
	case r.URL.Path == SignInPath:
		i.SignInAs(r.URL.Query().Get("sub"), r.URL.Query().Get("email"))
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == DiscoveryPath:
		i.discovery(w)
	case r.URL.Path == KeysPath:
		i.keys(w)
	case r.URL.Path == AuthorizePath:
		i.authorize(w, r)
	case r.URL.Path == TokenPath && r.Method == http.MethodPost:
		i.token(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (i *Issuer) discovery(w http.ResponseWriter) {
	doc := map[string]any{
		"issuer":                 i.URL,
		"authorization_endpoint": i.URL + AuthorizePath,
		"token_endpoint":         i.URL + TokenPath,
		"jwks_uri":               i.URL + KeysPath,
	}
	if i.Discovery != nil {
		i.Discovery(doc)
	}
	writeJSON(w, http.StatusOK, doc)
}

func (i *Issuer) keys(w http.ResponseWriter) {
	k := i.PublicKey()
	key := map[string]any{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": keyID(k),
		"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
	}
	if i.Keys != nil {
		i.Keys(key)
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]any{key}})
}

func (i *Issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || back.Host == "" || q.Get("client_id") != i.ClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	code := randomHex()
	i.mu.Lock()
	i.codes[code] = grant{
		challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirectURI: q.Get("redirect_uri"),
		subject: i.Subject, email: i.Email,
	}
	i.mu.Unlock()
	v := back.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	i.lastAuth = r.Header.Get("Authorization")
	i.mu.Unlock()
	user, pass, ok := r.BasicAuth()
	id, errID := url.QueryUnescape(user)
	secret, errSecret := url.QueryUnescape(pass)
	if !ok || errID != nil || errSecret != nil || id != i.ClientID || secret != i.ClientSecret {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	}
	code := r.PostFormValue("code")
	i.mu.Lock()
	g, found := i.codes[code]
	delete(i.codes, code)
	i.mu.Unlock()
	challenge := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !found || r.PostFormValue("grant_type") != "authorization_code" ||
		r.PostFormValue("redirect_uri") != g.redirectURI ||
		base64.RawURLEncoding.EncodeToString(challenge[:]) != g.challenge {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	token, err := i.sign(g)
	if err != nil {
		http.Error(w, "could not sign", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "access_token": randomHex(), "id_token": token})
}

func (i *Issuer) sign(g grant) (string, error) {
	i.mu.Lock()
	key := i.key
	i.mu.Unlock()
	now := i.Clock()
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": keyID(&key.PublicKey)}
	claims := map[string]any{
		"iss": i.URL, "aud": i.ClientID, "sub": g.subject, "email": g.email, "nonce": g.nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	if i.Header != nil {
		i.Header(header)
	}
	if i.Claims != nil {
		i.Claims(claims)
	}
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	token := input + "." + base64.RawURLEncoding.EncodeToString(sig)
	if i.Token != nil {
		token = i.Token(token)
	}
	i.mu.Lock()
	i.lastToken = token
	i.mu.Unlock()
	return token, nil
}

func keyID(k *rsa.PublicKey) string {
	sum := sha256.Sum256(k.N.Bytes())
	return hex.EncodeToString(sum[:8])
}

func randomHex() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
