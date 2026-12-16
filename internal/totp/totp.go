// Package totp is RFC 6238 over RFC 4226 on the standard library: HMAC-SHA1, a
// 30-second step and six digits, the parameters every authenticator
// implements and an otpauth:// URI means when it names none. It takes the
// secret, the code and the time as parameters and knows nothing about users.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// StepSeconds is the length of one time step.
const StepSeconds = 30

// secretBytes is the secret's length: 160 bits, the size of the HMAC's own key.
const secretBytes = 20

// encoding is the secret's text form: base32 without padding, 32 characters.
var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// Step is the number of the 30-second step t falls in.
func Step(t time.Time) int64 { return t.Unix() / StepSeconds }

// HOTP is RFC 4226's code for a key and a counter: six digits.
func HOTP(key []byte, counter uint64) string {
	mac := hmac.New(sha1.New, key)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

// NewSecret returns a fresh secret: 20 random bytes as 32 base32 characters.
func NewSecret() (string, error) {
	raw := make([]byte, secretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("totp: read random: %w", err)
	}
	return encoding.EncodeToString(raw), nil
}

// DecodeSecret turns the base32 text of a secret back into its bytes.
func DecodeSecret(secret string) ([]byte, error) {
	raw, err := encoding.DecodeString(strings.ToUpper(secret))
	if err != nil {
		return nil, fmt.Errorf("totp: secret is not base32: %w", err)
	}
	return raw, nil
}

// Code is the code a secret gives for one step.
func Code(secret string, step int64) (string, error) {
	raw, err := DecodeSecret(secret)
	if err != nil {
		return "", err
	}
	return HOTP(raw, uint64(step)), nil
}

// Normalize reads what a person typed as a TOTP code: spaces removed, and
// exactly six digits or it is not one.
func Normalize(input string) (string, bool) {
	code := strings.ReplaceAll(input, " ", "")
	if len(code) != 6 {
		return "", false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return "", false
		}
	}
	return code, true
}

// Verify reports the step whose code is candidate, for the step now falls in
// and one either side. Every step is compared, in constant time, whether or
// not an earlier one matched. Of two matching steps the later is returned.
func Verify(secret, candidate string, now time.Time) (int64, bool) {
	raw, err := DecodeSecret(secret)
	if err != nil {
		return 0, false
	}
	code, ok := Normalize(candidate)
	if !ok {
		return 0, false
	}
	current := Step(now)
	var matched int64
	found := false
	for step := current - 1; step <= current+1; step++ {
		want := HOTP(raw, uint64(step))
		if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			matched, found = step, true
		}
	}
	return matched, found
}

// DefaultIssuer is what the issuer is when the hub has no public URL.
const DefaultIssuer = "machinator"

// Issuer is the name an authenticator shows for this hub: the host name of
// the public URL, so entries for different hubs read differently, and
// "machinator" when there is none.
func Issuer(publicURL string) string {
	if publicURL == "" {
		return DefaultIssuer
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" {
		return DefaultIssuer
	}
	return u.Hostname()
}

// URI is the otpauth:// URI that enrols secret for email. The algorithm,
// digits and period are left out because they are the defaults, and a shorter
// URI is a smaller QR code.
func URI(issuer, email, secret string) string {
	label := escapeLabel(issuer) + ":" + escapeLabel(email)
	return "otpauth://totp/" + label + "?secret=" + url.QueryEscape(secret) + "&issuer=" + url.QueryEscape(issuer)
}

// escapeLabel escapes one half of the label. A path escape leaves "+" bare,
// and some authenticators read it as a space.
func escapeLabel(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), "+", "%2B")
}
