package agentaos

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// The signature scheme, pinned by vectors this test computes for itself.
//
// hmacHex is a second, deliberately plain implementation, and publishedVector was derived outside this
// codebase entirely — it is the same constant the Java module's WebhookVerifierTest carries. Verifying
// the code under test against its own arithmetic would prove only that it is self-consistent, which is
// exactly what a signature check must not be.
const (
	testSecret    = "whsec_test_secret"
	testTimestamp = int64(1_788_434_542)
	testBody      = `{"type":"ping"}`

	// publishedVector is HMAC-SHA256 of 1788434542.{"type":"ping"} keyed with testSecret.
	publishedVector = "eb3957e6f48f6554726129ffa08d05a13ae8220cca7cbcd3abb0ec93f3283f80"
)

// fixedClock is a clock pinned five seconds after the signed timestamp, so a signature is fresh and a
// test never races the wall.
func fixedClock(at int64) func() time.Time {
	return func() time.Time { return time.Unix(at, 0).UTC() }
}

func testVerifier(t *testing.T) *WebhookVerifier {
	t.Helper()
	verifier, err := NewWebhookVerifierWithClock(testSecret, 300*time.Second, fixedClock(testTimestamp+5))
	if err != nil {
		t.Fatalf("NewWebhookVerifierWithClock: %v", err)
	}
	return verifier
}

// signatureHeader is the header value for one timestamp and signature.
func signatureHeader(timestamp int64, signature string) string {
	return "t=" + strconv.FormatInt(timestamp, 10) + ",v1=" + signature
}

// signedWebhook is a POST webhook carrying header, or none at all when header is empty.
func signedWebhook(header, body string) payments.InboundWebhook {
	headers := map[string]string{}
	if header != "" {
		headers[SignatureHeader] = header
	}
	return payments.PostWebhook([]byte(body), "/hooks/agentaos", headers)
}

// hmacHex is a second HMAC implementation, written plainly so that agreeing with it means something.
func hmacHex(secret, message string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

// refusalReason is the reason a verification refused, or "" when it did not refuse.
func refusalReason(t *testing.T, verifier *WebhookVerifier, webhook payments.InboundWebhook) string {
	t.Helper()
	if _, err := verifier.Verify(webhook); err != nil {
		var refusal *payments.WebhookVerificationError
		if !errors.As(err, &refusal) {
			t.Fatalf("want a *payments.WebhookVerificationError, got %T: %v", err, err)
		}
		if refusal.ProviderID() != ProviderID {
			t.Errorf("provider = %q, want %q", refusal.ProviderID(), ProviderID)
		}
		return refusal.Reason()
	}
	return ""
}

func TestVerifierAcceptsASignatureOverTheTimestampADotAndTheRawBody(t *testing.T) {
	if got := hmacHex(testSecret, strconv.FormatInt(testTimestamp, 10)+"."+testBody); got != publishedVector {
		t.Fatalf("the published vector no longer matches a plain HMAC: got %s", got)
	}

	tests := []struct {
		name      string
		signature string
		body      string
	}{
		{"the published vector", publishedVector, testBody},
		{
			// Upper-case hex is accepted, which decoding to bytes would have done implicitly.
			name:      "upper-case hex, the way decoding to bytes would",
			signature: strings.ToUpper(publishedVector),
			body:      testBody,
		},
		{"an empty body", hmacHex(testSecret, strconv.FormatInt(testTimestamp, 10)+"."), ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			signedAt, err := testVerifier(t).Verify(
				signedWebhook(signatureHeader(testTimestamp, test.signature), test.body))
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if signedAt != testTimestamp {
				t.Errorf("signedAt = %d, want %d", signedAt, testTimestamp)
			}
		})
	}
}

func TestVerifierRefusesEveryComponentByName(t *testing.T) {
	tests := []struct {
		name   string
		header string
		body   string
		reason string
	}{
		{"no header at all", "", testBody, "signature_header_absent"},
		{"no t= element", "v1=" + publishedVector, testBody, "signature_header_malformed"},
		{"no v1= element", "t=" + strconv.FormatInt(testTimestamp, 10), testBody, "signature_header_malformed"},
		{"an empty v1=", signatureHeader(testTimestamp, ""), testBody, "signature_header_malformed"},
		{"nothing of the form key=value", "garbage", testBody, "signature_header_malformed"},
		{"a t= that is not a number", "t=lastweek,v1=" + publishedVector, testBody, "timestamp_unparseable"},
		{"a signature of the right length that is wrong", signatureHeader(testTimestamp, strings.Repeat("0", 64)), testBody, "signature_mismatch"},
		{"a signature of the wrong length", signatureHeader(testTimestamp, "abc"), testBody, "signature_mismatch"},
		{"a signature that is not hex", signatureHeader(testTimestamp, "zz"+publishedVector[2:]), testBody, "signature_mismatch"},
		{
			// The same document, re-spaced. Every signature scheme here covers the exact octets
			// transmitted, and a JSON body parser running before the handler is how a working
			// integration is reported broken.
			name:   "a body that was parsed and re-serialised",
			header: signatureHeader(testTimestamp, publishedVector),
			body:   `{ "type": "ping" }`,
			reason: "signature_mismatch",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := refusalReason(t, testVerifier(t), signedWebhook(test.header, test.body)); got != test.reason {
				t.Errorf("reason = %q, want %q", got, test.reason)
			}
		})
	}
}

func TestVerifierRefusesATimestampOutsideItsWindow(t *testing.T) {
	tests := []struct {
		name      string
		signedAt  int64
		tolerance time.Duration
		reason    string
		message   string
	}{
		{"stale by one second past the window", testTimestamp - 301, 300 * time.Second, "timestamp_outside_tolerance", ""},
		{"on the near edge of the window", testTimestamp - 295, 300 * time.Second, "", ""},
		{
			// Not symmetry for its own sake: a far-future timestamp is how a captured request is made to
			// keep verifying indefinitely.
			name:      "in the future",
			signedAt:  testTimestamp + 6,
			tolerance: 300 * time.Second,
			reason:    "timestamp_outside_tolerance",
			message:   "-1s from now",
		},
		{"inside the default window but outside a narrowed one", testTimestamp - 4, 2 * time.Second, "timestamp_outside_tolerance", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			verifier, err := NewWebhookVerifierWithClock(testSecret, test.tolerance, fixedClock(testTimestamp+5))
			if err != nil {
				t.Fatalf("NewWebhookVerifierWithClock: %v", err)
			}
			signature := hmacHex(testSecret, strconv.FormatInt(test.signedAt, 10)+"."+testBody)
			webhook := signedWebhook(signatureHeader(test.signedAt, signature), testBody)

			signedAt, err := verifier.Verify(webhook)
			if test.reason == "" {
				if err != nil {
					t.Fatalf("Verify: %v", err)
				}
				if signedAt != test.signedAt {
					t.Errorf("signedAt = %d, want %d", signedAt, test.signedAt)
				}
				return
			}
			var refusal *payments.WebhookVerificationError
			if !errors.As(err, &refusal) {
				t.Fatalf("want a refusal, got %v", err)
			}
			if refusal.Reason() != test.reason {
				t.Errorf("reason = %q, want %q", refusal.Reason(), test.reason)
			}
			if test.message != "" && !strings.Contains(refusal.Error(), test.message) {
				t.Errorf("message %q does not contain %q", refusal.Error(), test.message)
			}
		})
	}
}

func TestVerifierFindsTheHeaderWhateverCaseAProxyLeftItIn(t *testing.T) {
	tests := []struct{ name, header string }{
		{"as AgentaOS sends it", "x-agentaos-signature"},
		{"title-cased by a proxy", "X-AgentaOS-Signature"},
		{"shouted", "X-AGENTAOS-SIGNATURE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			webhook := payments.PostWebhook([]byte(testBody), "/hooks/agentaos",
				map[string]string{test.header: signatureHeader(testTimestamp, publishedVector)})

			if _, err := testVerifier(t).Verify(webhook); err != nil {
				t.Errorf("Verify: %v", err)
			}
		})
	}
}

func TestNewWebhookVerifierRefusesWhatItCannotVerifyWith(t *testing.T) {
	tests := []struct {
		name      string
		secret    string
		tolerance time.Duration
		wantErr   bool
	}{
		{"a blank secret", " ", time.Second, true},
		{"an empty secret", "", time.Second, true},
		{"a negative tolerance", testSecret, -time.Second, true},
		{"a zero tolerance, which refuses everything but an exactly-now timestamp", testSecret, 0, false},
		{"a usable pair", testSecret, time.Second, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			verifier, err := NewWebhookVerifierWithClock(test.secret, test.tolerance, nil)
			if test.wantErr {
				if err == nil {
					t.Fatal("want an error, got none")
				}
				if !errors.Is(err, ErrInvalidConfig) {
					t.Errorf("error %v is not an ErrInvalidConfig", err)
				}
				if verifier != nil {
					t.Error("want no verifier alongside the error")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewWebhookVerifierWithClock: %v", err)
			}
			if verifier == nil {
				t.Fatal("want a verifier")
			}
		})
	}
}

func TestNewWebhookVerifierDefaultsToTheSdksOwnTolerance(t *testing.T) {
	verifier, err := NewWebhookVerifier(testSecret)
	if err != nil {
		t.Fatalf("NewWebhookVerifier: %v", err)
	}
	if verifier.tolerance != DefaultWebhookTolerance {
		t.Errorf("tolerance = %v, want %v", verifier.tolerance, DefaultWebhookTolerance)
	}
	if verifier.now == nil {
		t.Error("want the system clock, got none")
	}
}

func TestSignatureHeaderIsTheNameTheExampleIntegrationReads(t *testing.T) {
	if SignatureHeader != "x-agentaos-signature" {
		t.Errorf("SignatureHeader = %q, want %q", SignatureHeader, "x-agentaos-signature")
	}
}
