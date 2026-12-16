package hub

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// appKeyPEM is the RSA key testdata/github-app.pem holds. It is a fixture and
// not a secret: it authenticates nothing, and it is fixed so that the JWT
// below has one right answer -- RSASSA-PKCS1-v1_5 is deterministic, so the
// same key, the same claims and the same clock produce the same bytes every
// time.
func appKeyPEM(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("testdata/github-app.pem")
	if err != nil {
		t.Fatalf("read the app key: %v", err)
	}
	return string(body)
}

// vectorIssuedAt is the instant the known JWT was signed at.
var vectorIssuedAt = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// vectorJWT is what appJWT produces for testdata/github-app.pem, app 123456
// and vectorIssuedAt.
const vectorJWT = "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9." +
	"eyJpYXQiOjE3NzIzNjYzNDAsImV4cCI6MTc3MjM2Njk0MCwiaXNzIjoiMTIzNDU2In0." +
	"Q5NCTuXmW2-e_azXdvMrAtKHqwdODku-lmIz1j8k7F6ofZfR-BnkCKZ1CmQAFkMnMOd7nWFISKkYm9zQQcCBw0y-4TBp7IcXMGsJ" +
	"idgwWlmI0fWkJf1gylBEKLvTfUN-19eUzjsuqovH3-5aGlIZb68r32YOwwcaF7L2dk_PXsLCgv90ZZq9bwLE7Seb5XgKZT2bdVbx" +
	"VwSXE3-GtTI13OWwzRhl9QmknznLS_A0M1K2feGamkPNpOvlKoK24w8rNMQ_tXEg5qGDiS71XQkReR1sQ1KANPx3Zl8mESeUaGpG" +
	"sEGBvy9jrS0gGV_vFiPSZJwbed7EeXNbchTl-22ovA"

func TestAppJWTMatchesKnownVector(t *testing.T) {
	t.Parallel()
	got, err := appJWT("123456", appKeyPEM(t), vectorIssuedAt)
	if err != nil {
		t.Fatalf("appJWT: %v", err)
	}
	if got != vectorJWT {
		t.Errorf("appJWT =\n%s\nwant\n%s", got, vectorJWT)
	}
}

func TestAppJWTIsWellFormed(t *testing.T) {
	t.Parallel()
	token, err := appJWT("42", appKeyPEM(t), vectorIssuedAt)
	if err != nil {
		t.Fatalf("appJWT: %v", err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d segments, want 3", len(parts))
	}

	t.Run("header", func(t *testing.T) {
		var header struct{ Alg, Typ string }
		decodeSegment(t, parts[0], &header)
		if header.Alg != "RS256" || header.Typ != "JWT" {
			t.Errorf("header = %+v, want RS256/JWT", header)
		}
	})
	t.Run("claims", func(t *testing.T) {
		var claims struct {
			Iat, Exp int64
			Iss      string
		}
		decodeSegment(t, parts[1], &claims)
		if claims.Iss != "42" {
			t.Errorf("iss = %q, want 42", claims.Iss)
		}
		// Backdated by a minute so a hub whose clock runs fast is not
		// refused, and inside the ten minutes GitHub allows.
		if want := vectorIssuedAt.Add(-time.Minute).Unix(); claims.Iat != want {
			t.Errorf("iat = %d, want %d", claims.Iat, want)
		}
		if claims.Exp-claims.Iat > 600 {
			t.Errorf("the token lives %d seconds, which is more than GitHub allows", claims.Exp-claims.Iat)
		}
	})
	t.Run("signature", func(t *testing.T) {
		block, _ := pem.Decode([]byte(appKeyPEM(t)))
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			t.Fatalf("parse the app key: %v", err)
		}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		signature, err := base64.RawURLEncoding.DecodeString(parts[2])
		if err != nil {
			t.Fatalf("decode the signature: %v", err)
		}
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], signature); err != nil {
			t.Errorf("the signature does not verify: %v", err)
		}
	})
}

func TestAppJWTRefusesAKeyItCannotRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		key  string
	}{
		{name: "empty", key: ""},
		{name: "not pem", key: "hunter2"},
		{name: "pem of nothing", key: "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := appJWT("1", tc.key, vectorIssuedAt); !errors.Is(err, ErrGitHubApp) {
				t.Errorf("err = %v, want ErrGitHubApp", err)
			}
		})
	}
}

func TestInstallationTokenExchange(t *testing.T) {
	t.Parallel()
	key := appKeyPEM(t)

	for _, tc := range []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr bool
	}{
		{name: "created", status: http.StatusCreated, body: `{"token":"ghs_abc123","expires_at":"2026-03-01T13:00:00Z"}`, want: "ghs_abc123"},
		{name: "ok", status: http.StatusOK, body: `{"token":"ghs_def456"}`, want: "ghs_def456"},
		{name: "refused", status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`, wantErr: true},
		{name: "no token in the body", status: http.StatusCreated, body: `{}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotAuth string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)

			svc := &Service{
				now:           func() time.Time { return vectorIssuedAt },
				githubAPIBase: server.URL,
				github:        server.Client(),
			}
			got, err := svc.installationToken(context.Background(), "123456", "789", key)
			switch {
			case tc.wantErr && !errors.Is(err, ErrGitHubApp):
				t.Fatalf("err = %v, want ErrGitHubApp", err)
			case tc.wantErr:
				return
			case err != nil:
				t.Fatalf("installationToken: %v", err)
			}
			if got != tc.want {
				t.Errorf("token = %q, want %q", got, tc.want)
			}
			if want := "/app/installations/789/access_tokens"; gotPath != want {
				t.Errorf("path = %q, want %q", gotPath, want)
			}
			if want := "Bearer " + vectorJWT; gotAuth != want {
				t.Errorf("authorization = %q, want the app JWT", gotAuth)
			}
		})
	}
}

// decodeSegment reads one base64url JWT segment into v.
func decodeSegment(t *testing.T, segment string, v any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		t.Fatalf("decode segment: %v", err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode segment: %v", err)
	}
}
