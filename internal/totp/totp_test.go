package totp

import (
	"encoding/base32"
	"fmt"
	"strings"
	"testing"
	"time"
)

// rfcKey is the ASCII secret RFC 4226 Appendix D and RFC 6238 Appendix B use.
const rfcKey = "12345678901234567890"

func TestHOTPMatchesRFC4226(t *testing.T) {
	t.Parallel()
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for counter, code := range want {
		t.Run(fmt.Sprintf("counter %d", counter), func(t *testing.T) {
			t.Parallel()
			if got := HOTP([]byte(rfcKey), uint64(counter)); got != code {
				t.Errorf("HOTP(%d) = %s, want %s", counter, got, code)
			}
		})
	}
}

func TestCodeMatchesRFC6238(t *testing.T) {
	t.Parallel()
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(rfcKey))
	for _, tc := range []struct {
		unix int64
		want string // the six low digits of the RFC's eight-digit SHA-1 value
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	} {
		t.Run(fmt.Sprint(tc.unix), func(t *testing.T) {
			t.Parallel()
			got, err := Code(secret, Step(time.Unix(tc.unix, 0)))
			if err != nil {
				t.Fatalf("Code: %v", err)
			}
			if got != tc.want {
				t.Errorf("Code at %d = %s, want %s", tc.unix, got, tc.want)
			}
		})
	}
}

func TestVerify(t *testing.T) {
	t.Parallel()
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(rfcKey))
	now := time.Unix(1111111111, 0)
	step := Step(now)
	at := func(s int64) string {
		code, err := Code(secret, s)
		if err != nil {
			t.Fatalf("Code: %v", err)
		}
		return code
	}
	for _, tc := range []struct {
		name     string
		code     string
		wantOK   bool
		wantStep int64
	}{
		{"the current step", at(step), true, step},
		{"one step early", at(step - 1), true, step - 1},
		{"one step late", at(step + 1), true, step + 1},
		{"two steps early", at(step - 2), false, 0},
		{"two steps late", at(step + 2), false, 0},
		{"spaces inside", at(step)[:3] + " " + at(step)[3:], true, step},
		{"five digits", at(step)[1:], false, 0},
		{"seven digits", at(step) + "1", false, 0},
		{"not digits", "abcdef", false, 0},
		{"empty", "", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotStep, ok := Verify(secret, tc.code, now)
			if ok != tc.wantOK || (ok && gotStep != tc.wantStep) {
				t.Errorf("Verify = (%d, %t), want (%d, %t)", gotStep, ok, tc.wantStep, tc.wantOK)
			}
		})
	}
	t.Run("a secret that is not base32", func(t *testing.T) {
		t.Parallel()
		if _, ok := Verify("not base32!", "123456", now); ok {
			t.Error("Verify accepted a code against a malformed secret")
		}
	})
}

func TestNewSecret(t *testing.T) {
	t.Parallel()
	secret, err := NewSecret()
	if err != nil {
		t.Fatalf("NewSecret: %v", err)
	}
	if len(secret) != 32 || strings.Contains(secret, "=") {
		t.Errorf("secret %q is not 32 base32 characters without padding", secret)
	}
	raw, err := DecodeSecret(secret)
	if err != nil || len(raw) != 20 {
		t.Errorf("DecodeSecret = %d bytes, %v; want 20 bytes", len(raw), err)
	}
	other, err := NewSecret()
	if err != nil || other == secret {
		t.Errorf("two secrets are the same, or NewSecret failed: %v", err)
	}
}

func TestIssuer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, url, want string }{
		{"no public URL", "", "machinator"},
		{"a host", "https://hub.example.com", "hub.example.com"},
		{"a host with a port", "https://machinator-test.example.dev:8443/", "machinator-test.example.dev"},
		{"not a URL", "://", "machinator"},
		{"no host", "/just/a/path", "machinator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Issuer(tc.url); got != tc.want {
				t.Errorf("Issuer(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestURI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, issuer, email, want string }{
		{
			"a plain email", "machinator", "ann@example.com",
			"otpauth://totp/machinator:ann@example.com?secret=ABC234&issuer=machinator",
		},
		{
			"an email with a plus", "hub.example.com", "ann+ops@example.com",
			"otpauth://totp/hub.example.com:ann%2Bops@example.com?secret=ABC234&issuer=hub.example.com",
		},
		{
			"an issuer from a URL with a port", Issuer("https://hub.example.com:8443"), "bo@example.com",
			"otpauth://totp/hub.example.com:bo@example.com?secret=ABC234&issuer=hub.example.com",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := URI(tc.issuer, tc.email, "ABC234"); got != tc.want {
				t.Errorf("URI = %q, want %q", got, tc.want)
			}
		})
	}
}
