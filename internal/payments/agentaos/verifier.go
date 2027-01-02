package agentaos

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// SignatureHeader is the header the signature travels in.
//
// Lower case because HTTP header names are case-insensitive and [payments.InboundWebhook] looks them
// up that way.
//
// Provisional: packages/pay/src never reads this header — verify() takes the signature as a string
// parameter — so the name comes from examples/pay-express-shop/server.ts
// (req.headers['x-agentaos-signature']) and the same line in packages/pay/README.md.
const SignatureHeader = "x-agentaos-signature"

const (
	timestampKey = "t"
	signatureKey = "v1"
)

// WebhookVerifier checks that an inbound webhook really came from AgentaOS, before anything reads it.
//
// The scheme, in full: a header x-agentaos-signature carries t=<unix seconds>,v1=<hex>, and v1 is the
// HMAC-SHA256, keyed with the webhook secret, of the string formed by the timestamp digits, a literal
// ".", and the RAW request body. Raw means the exact octets received — a body that has been parsed and
// re-serialised is not the same string and will not verify, however identical it looks, which is the
// single most common way a working integration is reported as broken.
//
// A timestamp in the FUTURE is refused as well as a stale one. That is not symmetry for its own sake:
// a far-future timestamp is how a captured request is made to keep verifying indefinitely.
//
// Every refusal is a [payments.WebhookVerificationError] whose Reason names the component that failed.
// Nothing here ever returns a payload it could not authenticate.
type WebhookVerifier struct {
	secret    []byte
	tolerance time.Duration
	now       func() time.Time
}

// NewWebhookVerifier is a verifier with the SDK's own 300-second tolerance and the system clock.
func NewWebhookVerifier(secret string) (*WebhookVerifier, error) {
	return NewWebhookVerifierWithClock(secret, DefaultWebhookTolerance, nil)
}

// NewWebhookVerifierWithClock is a verifier with an explicit tolerance and clock.
//
// The clock is a func() time.Time rather than an interface because that is what a Go test needs to
// pin "now" — the Java constructor takes a java.time.Clock for exactly the same reason. A nil clock is
// [time.Now].
func NewWebhookVerifierWithClock(secret string, tolerance time.Duration, now func() time.Time) (*WebhookVerifier, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("%w: the webhook secret must not be blank", ErrInvalidConfig)
	}
	if tolerance < 0 {
		return nil, fmt.Errorf("%w: tolerance must not be negative", ErrInvalidConfig)
	}
	if now == nil {
		now = time.Now
	}
	return &WebhookVerifier{secret: []byte(secret), tolerance: tolerance, now: now}, nil
}

// Verify verifies webhook, answering the timestamp it was signed at, in seconds since the epoch.
//
// That timestamp is the only time AgentaOS states about the delivery — the payloads carry no event
// time of their own — so it becomes the event's OccurredAt and part of its synthesised identifier.
//
// Every failure is a [payments.WebhookVerificationError] naming the component that failed.
func (v *WebhookVerifier) Verify(webhook payments.InboundWebhook) (int64, error) {
	header, present := webhook.Header(SignatureHeader)
	if !present {
		return 0, refuse("no "+SignatureHeader+" header was present", "signature_header_absent")
	}

	timestampText, hasTimestamp := signatureElement(header, timestampKey)
	received, hasSignature := signatureElement(header, signatureKey)
	if !hasTimestamp || !hasSignature || received == "" {
		return 0, refuse(
			"the "+SignatureHeader+" header is not of the form t=<seconds>,v1=<hex>",
			"signature_header_malformed")
	}

	timestamp, err := strconv.ParseInt(strings.TrimSpace(timestampText), 10, 64)
	if err != nil {
		return 0, refuse(
			"the signature's t= element is not a number of seconds: \""+timestampText+"\"",
			"timestamp_unparseable")
	}

	age := v.now().Unix() - timestamp
	if age > int64(v.tolerance.Seconds()) || age < 0 {
		return 0, refuse(
			fmt.Sprintf("the signature's timestamp is %ds from now, outside the %ds tolerance",
				age, int64(v.tolerance.Seconds())),
			"timestamp_outside_tolerance")
	}

	mac := hmac.New(sha256.New, v.secret)
	mac.Write([]byte(strconv.FormatInt(timestamp, 10) + "."))
	mac.Write(webhook.Body())
	expected := hex.EncodeToString(mac.Sum(nil))
	// A constant-time comparison of the hex TEXT. Comparing the text rather than the decoded bytes
	// means a v1 that is not valid hex simply fails to match, instead of failing out of a decoder
	// before the comparison happens; lower-casing keeps upper-case hex accepted, which decoding to
	// bytes would have done implicitly. hmac.Equal is length-safe, so no length check precedes it.
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(received))) {
		return 0, refuse("the signature does not match the body", "signature_mismatch")
	}
	return timestamp, nil
}

// signatureElement reads one key=value element out of the header.
func signatureElement(header, key string) (string, bool) {
	for _, part := range strings.Split(header, ",") {
		name, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		if strings.TrimSpace(name) == key {
			// Cut splits on the FIRST '=', so a base64-ish tail carrying '=' survives.
			return value, true
		}
	}
	return "", false
}

func refuse(message, reason string) error {
	return &payments.WebhookVerificationError{
		Message:    "AgentaOS webhook rejected: " + message + ".",
		Provider:   ProviderID,
		ReasonCode: reason,
	}
}
