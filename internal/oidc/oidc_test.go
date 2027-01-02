package oidc_test

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/oidc"
	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

const (
	redirectURL = "https://hub.example.com/login/oidc/callback"
	state       = "state-value-5f1c"
	nonce       = "nonce-value-9ab2"
	verifier    = "verifier-value-0123456789012345678901234567890123456789"
)

// clock is moved by hand and read by the issuer and the provider alike.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

type fixture struct {
	iss   *oidctest.Issuer
	p     *oidc.Provider
	clock *clock
	code  string
}

func newFixture(t *testing.T, bend func(*oidctest.Issuer)) *fixture {
	t.Helper()
	f := &fixture{iss: oidctest.New(t), clock: &clock{time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}}
	f.iss.Clock = f.clock.now
	if bend != nil {
		bend(f.iss)
	}
	f.p = oidc.New(oidc.Config{
		Issuer: f.iss.URL, ClientID: f.iss.ClientID, ClientSecret: f.iss.ClientSecret, RedirectURL: redirectURL,
		Client: f.iss.Client(), Clock: f.clock.now,
	})
	return f
}

func (f *fixture) authorize(t *testing.T) error {
	t.Helper()
	authURL, err := f.p.AuthURL(t.Context(), state, nonce, verifier)
	if err != nil {
		return err
	}
	back, err := url.Parse(f.iss.Authorize(t, f.iss.Client(), authURL))
	if err != nil {
		t.Fatal(err)
	}
	f.code = back.Query().Get("code")
	return nil
}

func (f *fixture) signIn(t *testing.T) (oidc.Identity, error) {
	t.Helper()
	if err := f.authorize(t); err != nil {
		return oidc.Identity{}, err
	}
	return f.p.Exchange(t.Context(), f.code, verifier, nonce)
}

// noSecrets fails the test when err's text holds anything that must not be logged.
func (f *fixture) noSecrets(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	secrets := []string{f.iss.ClientSecret, url.QueryEscape(f.iss.ClientSecret), f.code, verifier, nonce, state}
	if token := f.iss.LastIDToken(); token != "" {
		secrets = append(secrets, strings.Split(token, ".")...)
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("error holds a secret: %v", err)
		}
	}
}

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func claim(name string, value any) func(*oidctest.Issuer) {
	return func(i *oidctest.Issuer) { i.Claims = func(c map[string]any) { c[name] = value } }
}

func TestExchangeVerifiesTheToken(t *testing.T) {
	short, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	header := func(name string, value any) func(*oidctest.Issuer) {
		return func(i *oidctest.Issuer) { i.Header = func(h map[string]any) { h[name] = value } }
	}
	tests := []struct {
		name string
		bend func(*oidctest.Issuer)
		ok   bool
	}{
		{name: "a good token", ok: true},
		{name: "no kid with one key", ok: true, bend: header("kid", "")},
		{name: "an audience list of one", ok: true, bend: claim("aud", []string{"machinator-hub"})},
		{name: "two audiences with azp", ok: true, bend: func(i *oidctest.Issuer) {
			i.Claims = func(c map[string]any) {
				c["aud"], c["azp"] = []string{"machinator-hub", "other"}, "machinator-hub"
			}
		}},
		{name: "iat within a minute ahead", ok: true, bend: claim("iat", now.Add(30*time.Second).Unix())},
		{name: "alg none, unsigned", bend: func(i *oidctest.Issuer) {
			i.Token = func(token string) string {
				return encode(map[string]any{"alg": "none"}) + "." + strings.Split(token, ".")[1] + "."
			}
		}},
		{name: "HS256 signed with the public key", bend: func(i *oidctest.Issuer) {
			i.Token = func(token string) string {
				pub, err := x509.MarshalPKIXPublicKey(i.PublicKey())
				if err != nil {
					t.Error(err)
				}
				input := encode(map[string]any{"alg": "HS256"}) + "." + strings.Split(token, ".")[1]
				mac := hmac.New(sha256.New, pub)
				mac.Write([]byte(input))
				return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
			}
		}},
		{name: "ES256 named in the header", bend: header("alg", "ES256")},
		{name: "a critical header", bend: header("crit", []string{"exp"})},
		{name: "a tampered payload", bend: func(i *oidctest.Issuer) {
			i.Token = func(token string) string {
				parts := strings.Split(token, ".")
				payload, err := base64.RawURLEncoding.DecodeString(parts[1])
				if err != nil {
					t.Error(err)
				}
				parts[1] = base64.RawURLEncoding.EncodeToString(
					[]byte(strings.Replace(string(payload), "subject-1", "subject-2", 1)))
				return strings.Join(parts, ".")
			}
		}},
		{name: "signed by a key that is not published", bend: func(i *oidctest.Issuer) {
			i.Token = func(token string) string {
				input := token[:strings.LastIndex(token, ".")]
				digest := sha256.Sum256([]byte(input))
				other, err := rsa.GenerateKey(rand.Reader, 2048)
				if err != nil {
					t.Error(err)
				}
				sig, err := rsa.SignPKCS1v15(rand.Reader, other, crypto.SHA256, digest[:])
				if err != nil {
					t.Error(err)
				}
				return input + "." + base64.RawURLEncoding.EncodeToString(sig)
			}
		}},
		{name: "two segments", bend: func(i *oidctest.Issuer) {
			i.Token = func(token string) string { return token[:strings.LastIndex(token, ".")] }
		}},
		{name: "another iss", bend: claim("iss", "https://elsewhere.example.com")},
		{name: "aud without the client", bend: claim("aud", "other")},
		{name: "two audiences without azp", bend: claim("aud", []string{"machinator-hub", "other"})},
		{name: "expired", bend: claim("exp", now.Unix())},
		{name: "no exp", bend: claim("exp", nil)},
		{name: "iat five minutes ahead", bend: claim("iat", now.Add(5*time.Minute).Unix())},
		{name: "no iat", bend: claim("iat", nil)},
		{name: "another nonce", bend: claim("nonce", "another")},
		{name: "empty sub", bend: claim("sub", "")},
		{name: "a sub of 256 bytes", bend: claim("sub", strings.Repeat("s", 256))},
		{name: "a 1024-bit key", bend: func(i *oidctest.Issuer) { i.UseKey(short) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.bend)
			id, err := f.signIn(t)
			f.noSecrets(t, err)
			if !tt.ok {
				if !errors.Is(err, oidc.ErrInvalidToken) {
					t.Fatalf("err = %v, want ErrInvalidToken", err)
				}
				if id != (oidc.Identity{}) {
					t.Fatalf("identity = %+v, want none", id)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := (oidc.Identity{Subject: "subject-1", Email: "ada@example.com"}); id != want {
				t.Fatalf("identity = %+v, want %+v", id, want)
			}
		})
	}
}

func TestIssuerThatDoesNotAnswerUsably(t *testing.T) {
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	body := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) }
	}
	refuse := func(code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": "nonce-value-9ab2"})
		}
	}
	respond := func(path string, h http.HandlerFunc) func(*oidctest.Issuer) {
		return func(i *oidctest.Issuer) { i.Respond(path, h) }
	}
	document := func(name string, value any) func(*oidctest.Issuer) {
		return func(i *oidctest.Issuer) { i.Discovery = func(d map[string]any) { d[name] = value } }
	}
	tests := []struct {
		name string
		bend func(*oidctest.Issuer)
		want error
	}{
		{"a discovery document past 1 MiB", func(i *oidctest.Issuer) {
			i.Discovery = func(d map[string]any) { d["padding"] = strings.Repeat("x", 1<<20) }
		}, oidc.ErrUnavailable},
		{"discovery names another issuer", document("issuer", "https://elsewhere.example.com"), oidc.ErrUnavailable},
		{"an authorization endpoint in clear", document("authorization_endpoint", "http://id.example.com/a"),
			oidc.ErrUnavailable},
		{"a token endpoint in clear", document("token_endpoint", "http://id.example.com/t"), oidc.ErrUnavailable},
		{"a loopback token endpoint in clear of an https issuer",
			document("token_endpoint", "http://127.0.0.1:1/t"), oidc.ErrUnavailable},
		{"no key set address", document("jwks_uri", ""), oidc.ErrUnavailable},
		{"discovery 404", respond(oidctest.DiscoveryPath, status(404)), oidc.ErrUnavailable},
		{"discovery 302", respond(oidctest.DiscoveryPath, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}), oidc.ErrUnavailable},
		{"discovery not JSON", respond(oidctest.DiscoveryPath, body("<html>")), oidc.ErrUnavailable},
		{"keys 500", respond(oidctest.KeysPath, status(500)), oidc.ErrUnavailable},
		{"token 400", respond(oidctest.TokenPath, status(400)), oidc.ErrUnavailable},
		{"token 500", respond(oidctest.TokenPath, status(500)), oidc.ErrUnavailable},
		{"token refuses the code", respond(oidctest.TokenPath, refuse("invalid_grant")), oidc.ErrCodeRefused},
		{"token refuses the client", respond(oidctest.TokenPath, refuse("invalid_client")), oidc.ErrUnavailable},
		{"keys refuse with a grant error", respond(oidctest.KeysPath, refuse("invalid_grant")), oidc.ErrUnavailable},
		{"token 302", respond(oidctest.TokenPath, status(302)), oidc.ErrUnavailable},
		{"token not JSON", respond(oidctest.TokenPath, body("nonce-value-9ab2")), oidc.ErrUnavailable},
		{"no id_token", respond(oidctest.TokenPath, body("{}")), oidc.ErrInvalidToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.bend)
			_, err := f.signIn(t)
			f.noSecrets(t, err)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			// A refused discovery sends the browser nowhere, and so no code or secret after it.
			if strings.Contains(tt.name, "discovery") || strings.Contains(tt.name, "endpoint in clear") ||
				strings.Contains(tt.name, "key set address") {
				if hits := f.iss.Hits(oidctest.AuthorizePath); hits != 0 {
					t.Fatalf("the authorization endpoint was reached %d times", hits)
				}
			}
			if hits := f.iss.Hits("/elsewhere"); hits != 0 {
				t.Fatalf("a redirect was followed %d times", hits)
			}
		})
	}
}

func TestAnUnknownCodeAndAWrongVerifierAreRefused(t *testing.T) {
	for _, tt := range []struct{ name, code, verifier string }{
		{name: "another code", code: "not-issued", verifier: verifier},
		{name: "another verifier", verifier: "another-verifier-01234567890123456789012345678"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, nil)
			if err := f.authorize(t); err != nil {
				t.Fatal(err)
			}
			if tt.code != "" {
				f.code = tt.code
			}
			_, err := f.p.Exchange(t.Context(), f.code, tt.verifier, nonce)
			f.noSecrets(t, err)
			if !errors.Is(err, oidc.ErrCodeRefused) {
				t.Fatalf("err = %v, want ErrCodeRefused", err)
			}
		})
	}
}

func TestDownIssuerIsAskedOnceAMinute(t *testing.T) {
	f := newFixture(t, nil)
	f.iss.Down(true)
	steps := []struct {
		name  string
		after time.Duration
		down  bool
		hits  int
		ok    bool
	}{
		{name: "the first click fetches", down: true, hits: 1},
		{name: "the next does not", after: 59 * time.Second, down: true, hits: 1},
		{name: "a minute on it fetches again", after: time.Second, down: true, hits: 2},
		{name: "back up but still remembered", after: time.Second, hits: 2},
		{name: "back up", after: time.Minute, hits: 3, ok: true},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			f.clock.t = f.clock.t.Add(s.after)
			f.iss.Down(s.down)
			_, err := f.p.AuthURL(t.Context(), state, nonce, verifier)
			if s.ok != (err == nil) || (!s.ok && !errors.Is(err, oidc.ErrUnavailable)) {
				t.Fatalf("err = %v, ok wanted %v", err, s.ok)
			}
			if got := f.iss.Hits(oidctest.DiscoveryPath); got != s.hits {
				t.Fatalf("discovery hits = %d, want %d", got, s.hits)
			}
		})
	}
}

func TestACancelledCallerIsNotRememberedAsAFailure(t *testing.T) {
	f := newFixture(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.p.AuthURL(ctx, state, nonce, verifier); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryAndKeysAreCachedForAnHour(t *testing.T) {
	f := newFixture(t, nil)
	steps := []struct {
		name  string
		after time.Duration
		hits  int
	}{
		{name: "the first sign-in", hits: 1},
		{name: "inside the hour", after: 59 * time.Minute, hits: 1},
		{name: "past the hour", after: time.Minute, hits: 2},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			f.clock.t = f.clock.t.Add(s.after)
			if _, err := f.signIn(t); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{oidctest.DiscoveryPath, oidctest.KeysPath} {
				if got := f.iss.Hits(path); got != s.hits {
					t.Errorf("%s hits = %d, want %d", path, got, s.hits)
				}
			}
		})
	}
}

func TestAnUnknownKidRefetchesTheKeysOnceAMinute(t *testing.T) {
	f := newFixture(t, nil)
	unknown := func(h map[string]any) { h["kid"] = "unknown" }
	steps := []struct {
		name  string
		bend  func()
		after time.Duration
		hits  int
		ok    bool
	}{
		{name: "the first sign-in", hits: 1, ok: true},
		{name: "a rotated key is fetched", bend: f.iss.RotateKey, hits: 2, ok: true},
		{name: "an unknown kid within the minute", bend: func() { f.iss.Header = unknown }, hits: 2},
		{name: "and a minute on", after: time.Minute, hits: 3},
		{name: "not twice", hits: 3},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			f.clock.t = f.clock.t.Add(s.after)
			if s.bend != nil {
				s.bend()
			}
			_, err := f.signIn(t)
			f.noSecrets(t, err)
			if s.ok != (err == nil) || (!s.ok && !errors.Is(err, oidc.ErrInvalidToken)) {
				t.Fatalf("err = %v, ok wanted %v", err, s.ok)
			}
			if got := f.iss.Hits(oidctest.KeysPath); got != s.hits {
				t.Fatalf("key set hits = %d, want %d", got, s.hits)
			}
		})
	}
}

func TestAuthURLAndTheTokenRequestOnTheWire(t *testing.T) {
	f := newFixture(t, func(i *oidctest.Issuer) {
		i.ClientID, i.ClientSecret = "hub one", "a:b+c d"
		i.Discovery = func(d map[string]any) { d["authorization_endpoint"] = i.URL + "/authorize?tenant=x" }
	})
	raw, err := f.p.AuthURL(t.Context(), state, nonce, verifier)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(verifier))
	for name, want := range map[string]string{
		"tenant": "x", "response_type": "code", "scope": "openid email", "client_id": "hub one",
		"redirect_uri": redirectURL, "state": state, "nonce": nonce, "code_challenge_method": "S256",
		"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]),
	} {
		t.Run(name, func(t *testing.T) {
			if got := u.Query().Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		})
	}
	if strings.Contains(raw, verifier) {
		t.Error("the authorization URL holds the verifier")
	}
	if _, err := f.signIn(t); err != nil {
		t.Fatal(err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("hub+one:a%3Ab%2Bc+d"))
	if got := f.iss.LastAuthorization(); got != want {
		t.Errorf("Authorization = %q, want %q", got, want)
	}
}

// The browser drive's shape: an issuer in clear on loopback, and a provider given no client and no clock.
func TestALoopbackIssuerInClear(t *testing.T) {
	iss, err := oidctest.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(iss.Close)
	p := oidc.New(oidc.Config{
		Issuer: iss.URL, ClientID: iss.ClientID, ClientSecret: iss.ClientSecret, RedirectURL: redirectURL,
	})
	authURL, err := p.AuthURL(t.Context(), state, nonce, verifier)
	if err != nil {
		t.Fatal(err)
	}
	back, err := url.Parse(iss.Authorize(t, iss.Client(), authURL))
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Exchange(t.Context(), back.Query().Get("code"), verifier, nonce)
	if err != nil || id.Subject != iss.Subject {
		t.Fatalf("identity = %+v, err = %v", id, err)
	}
}

func TestALoopbackIssuerInClearNamesNoOtherHostInClear(t *testing.T) {
	for _, name := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		t.Run(name, func(t *testing.T) {
			iss, err := oidctest.Listen("127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(iss.Close)
			iss.Discovery = func(d map[string]any) { d[name] = "http://id.example.com/x" }
			p := oidc.New(oidc.Config{
				Issuer: iss.URL, ClientID: iss.ClientID, ClientSecret: iss.ClientSecret, RedirectURL: redirectURL,
			})
			if got, err := p.AuthURL(t.Context(), state, nonce, verifier); !errors.Is(err, oidc.ErrUnavailable) {
				t.Fatalf("AuthURL() = %q, %v, want ErrUnavailable", got, err)
			}
		})
	}
}

func TestListenRefusesAnAddressThatIsNotLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.0.2.1:0", "example.com:80", "127.0.0.1"} {
		t.Run(addr, func(t *testing.T) {
			if iss, err := oidctest.Listen(addr); err == nil {
				iss.Close()
				t.Fatal("it listened")
			}
		})
	}
}

func TestNewLeavesTheCallersClientAlone(t *testing.T) {
	client := &http.Client{}
	oidc.New(oidc.Config{Client: client})
	if client.Timeout != 0 || client.CheckRedirect != nil {
		t.Errorf("client was changed: %+v", client)
	}
}

func TestRefusalNamesOnlyAWellFormedErrorCode(t *testing.T) {
	tests := []struct {
		name, code string
		shown      bool
	}{
		{"a code", "invalid_client", true},
		{"text", "Secret was nonce-value-9ab2", false},
		{"too long", strings.Repeat("a", 65), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(i *oidctest.Issuer) {
				i.Respond(oidctest.TokenPath, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": tt.code})
				})
			})
			_, err := f.signIn(t)
			if !errors.Is(err, oidc.ErrUnavailable) || !strings.Contains(err.Error(), "status 401") {
				t.Fatalf("signIn() error = %v, want ErrUnavailable naming the status", err)
			}
			if got := strings.Contains(err.Error(), tt.code); got != tt.shown {
				t.Errorf("signIn() error = %q, names the code: %v, want %v", err, got, tt.shown)
			}
		})
	}
}

func TestAKidlessTokenAfterTheKeyWasReplaced(t *testing.T) {
	short, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, func(i *oidctest.Issuer) { i.Header = func(h map[string]any) { delete(h, "kid") } })
	foreign := func(token string) string { return token[:strings.LastIndex(token, ".")+1] + "c2ln" }
	steps := []struct {
		name  string
		bend  func()
		after time.Duration
		hits  int
		ok    bool
	}{
		{name: "the first sign-in", hits: 1, ok: true},
		{name: "a replaced key is fetched", bend: f.iss.RotateKey, hits: 2, ok: true},
		{name: "a bad signature within the minute", bend: func() { f.iss.Token = foreign }, hits: 2},
		{name: "and a minute on", after: time.Minute, hits: 3},
		{name: "not twice", hits: 3},
		{name: "a 1024-bit key in its place", bend: func() { f.iss.Token = nil; f.iss.UseKey(short) },
			after: time.Minute, hits: 4},
		{name: "a whole key again", bend: f.iss.RotateKey, after: time.Minute, hits: 5, ok: true},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			f.clock.t = f.clock.t.Add(s.after)
			if s.bend != nil {
				s.bend()
			}
			_, err := f.signIn(t)
			f.noSecrets(t, err)
			if s.ok != (err == nil) || (!s.ok && !errors.Is(err, oidc.ErrInvalidToken)) {
				t.Fatalf("err = %v, ok wanted %v", err, s.ok)
			}
			if got := f.iss.Hits(oidctest.KeysPath); got != s.hits {
				t.Fatalf("key set hits = %d, want %d", got, s.hits)
			}
		})
	}
}

func TestAnEmptyNonceMatchesNothing(t *testing.T) {
	f := newFixture(t, claim("nonce", ""))
	if err := f.authorize(t); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.Exchange(t.Context(), f.code, verifier, ""); !errors.Is(err, oidc.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestKeysThatMayNotSignAreNotUsed(t *testing.T) {
	// 65537 plus 2^64 reads as 65537 once cut to 64 bits, and so would verify.
	wide := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(65537))
	for _, tt := range []struct{ name, field, value string }{
		{"not an RSA key", "kty", "EC"},
		{"a key for encryption", "use", "enc"},
		{"a key for another algorithm", "alg", "RS512"},
		{"an exponent of one", "e", "AQ"},
		{"an exponent past 31 bits", "e", base64.RawURLEncoding.EncodeToString(wide.Bytes())},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(i *oidctest.Issuer) {
				i.Keys = func(k map[string]any) { k[tt.field] = tt.value }
			})
			_, err := f.signIn(t)
			if !errors.Is(err, oidc.ErrInvalidToken) || !strings.Contains(err.Error(), "publishes no key") {
				t.Fatalf("err = %v, want no key for the token", err)
			}
		})
	}
}

func TestAFailedKeySetIsRememberedAMinute(t *testing.T) {
	f := newFixture(t, nil)
	f.iss.Respond(oidctest.KeysPath, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	steps := []struct {
		name  string
		after time.Duration
		hits  int
	}{
		{name: "the first sign-in fetches", hits: 1},
		{name: "the next does not", after: 59 * time.Second, hits: 1},
		{name: "a minute on it fetches again", after: time.Second, hits: 2},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			f.clock.t = f.clock.t.Add(s.after)
			if _, err := f.signIn(t); !errors.Is(err, oidc.ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
			if got := f.iss.Hits(oidctest.KeysPath); got != s.hits {
				t.Fatalf("key set hits = %d, want %d", got, s.hits)
			}
		})
	}
}
