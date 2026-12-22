package hub

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// A GitHub App is two credentials in a row: the app's own RSA key signs a
// short JWT that says which app is asking, and GitHub exchanges that for an
// installation token that clones the repositories the installation covers.
// The token lasts an hour, which is why one is minted per deploy and none is
// ever stored.
//
// Both steps are stdlib -- crypto/rsa and crypto/sha256 for the JWT,
// net/http for the exchange. A JWT library would be a dependency for eighty
// bytes of base64 and one signature.

// DefaultGitHubAPIBase is where installation tokens are minted. Config
// overrides it, which is how a test points the exchange at an httptest
// server without a network.
const DefaultGitHubAPIBase = "https://api.github.com"

// The window an App JWT is valid for. GitHub refuses one issued in the
// future and one that lives longer than ten minutes; the minute of backdating
// is what keeps a hub whose clock runs a little fast from being refused.
const (
	appJWTBackdate = time.Minute
	appJWTLife     = 9 * time.Minute
)

// ErrGitHubApp is what every failure to reach GitHub for an installation
// token wraps: a key that will not parse, a refusal, a body that is not what
// the API documents. A caller distinguishes it from a store failure and from
// a caller's mistake, and no message it carries ever holds the key or the
// token.
var ErrGitHubApp = errors.New("github app")

// installationToken mints an App JWT from the source's own key and exchanges
// it for an installation token.
func (s *Service) installationToken(ctx context.Context, appID, installationID, privateKeyPEM string) (string, error) {
	jwt, err := appJWT(appID, privateKeyPEM, s.now())
	if err != nil {
		return "", err
	}
	url := strings.TrimSuffix(s.githubAPIBase, "/") + "/app/installations/" + installationID + "/access_tokens"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", fmt.Errorf("%w: build request: %v", ErrGitHubApp, err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	res, err := s.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: the request failed: %w", ErrGitHubApp, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		// The body is deliberately not quoted: a refusal from GitHub is
		// about the app and the installation, and a response this hub did
		// not write is not something to copy into its own log.
		return "", githubAnswered(res.StatusCode,
			fmt.Errorf("%w: installation %s: %s", ErrGitHubApp, installationID, res.Status))
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("%w: read access token: %w", ErrGitHubApp, undecoded{err})
	}
	if body.Token == "" {
		return "", fmt.Errorf("%w: installation %s returned no token", ErrGitHubApp, installationID)
	}
	return body.Token, nil
}

// githubAnswered sorts a status GitHub refused a call with: a 4xx is about what the git source names and is the
// caller's to fix, a rate limit or a server failure is an outage, and anything else is left unmarked.
func githubAnswered(status int, err error) error {
	switch {
	case outageStatus(status):
		return githubOutage{err}
	case status >= http.StatusBadRequest:
		return model.Refused(err)
	}
	return err
}

// githubOutage marks GitHub's own rate limit or server failure.
type githubOutage struct{ error }

func (o githubOutage) Unwrap() error { return o.error }

// undecoded is why an answer of GitHub's could not be read, told without quoting any of it: a decode error carries
// the value it stopped at, and that value may be a token.
type undecoded struct{ cause error }

func (u undecoded) Error() string {
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	switch {
	case errors.As(u.cause, &syntax):
		return fmt.Sprintf("invalid JSON at byte %d", syntax.Offset)
	case errors.As(u.cause, &typed):
		return fmt.Sprintf("unexpected type for %q", typed.Field)
	case errors.Is(u.cause, io.EOF), errors.Is(u.cause, io.ErrUnexpectedEOF):
		return "the answer is cut short"
	}
	return fmt.Sprintf("%T", u.cause)
}

func (u undecoded) Unwrap() error { return u.cause }

// httpClient is what the token exchange goes out over. One client rather than
// http.DefaultClient so the timeout is this hub's own and a request cannot
// hang a deploy for longer than the deploy itself is allowed.
func (s *Service) httpClient() *http.Client {
	if s.github != nil {
		return s.github
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// appJWT builds the RS256 token that authenticates as the app itself: two
// base64url segments, a signature over them, and nothing a library would add.
// now is the service's clock, so a test's frozen time makes the whole token a
// function of its input.
func appJWT(appID, privateKeyPEM string, now time.Time) (string, error) {
	key, err := parseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return "", err
	}
	header := `{"alg":"RS256","typ":"JWT"}`
	claims := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":%q}`,
		now.Add(-appJWTBackdate).Unix(), now.Add(appJWTLife).Unix(), appID)
	signing := base64URL([]byte(header)) + "." + base64URL([]byte(claims))
	sum := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("%w: sign: %v", ErrGitHubApp, err)
	}
	return signing + "." + base64URL(signature), nil
}

// ValidGitHubAppPrivateKey reports whether privateKeyPEM parses as the key
// GitHub hands out when an app is created. `source add` calls it before
// storing one: like CreateGitHubAppSource, which calls parseRSAPrivateKey
// for the same reason, a key that will not parse is a mistake worth hearing
// about now rather than at the first deploy's JWT signature.
func ValidGitHubAppPrivateKey(privateKeyPEM string) error {
	_, err := parseRSAPrivateKey(privateKeyPEM)
	return err
}

// parseRSAPrivateKey reads the key GitHub hands out when an app is created.
// It is PKCS#1 today; PKCS#8 is read as well, because a key round-tripped
// through another tool often comes back in it and refusing that would be a
// puzzle rather than an answer.
func parseRSAPrivateKey(privateKeyPEM string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return nil, model.Refused(fmt.Errorf("%w: the private key is not PEM", ErrGitHubApp))
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, model.Refused(fmt.Errorf("%w: the private key is neither PKCS#1 nor PKCS#8", ErrGitHubApp))
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, model.Refused(fmt.Errorf("%w: the private key is not RSA", ErrGitHubApp))
	}
	return key, nil
}

// base64URL is JWT's encoding: base64url with no padding.
func base64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
