package totp

import (
	"crypto/rand"
	"fmt"
	"strings"
)

// RecoveryCodes is how many recovery codes an enrolment makes.
const RecoveryCodes = 10

// recoveryAlphabet is Crockford's base32 without upper case: no i, l, o or u.
const recoveryAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// recoveryLength is the characters in a code: 16 of 5 bits is 80 bits.
const recoveryLength = 16

// NewRecoveryCodes returns ten distinct codes, each 80 random bits, in the
// normalised form that is hashed and stored.
func NewRecoveryCodes() ([]string, error) {
	seen := make(map[string]bool, RecoveryCodes)
	codes := make([]string, 0, RecoveryCodes)
	for len(codes) < RecoveryCodes {
		raw := make([]byte, recoveryLength)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("totp: read random: %w", err)
		}
		var b strings.Builder
		for _, x := range raw {
			b.WriteByte(recoveryAlphabet[x&31])
		}
		code := b.String()
		if !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	return codes, nil
}

// FormatRecoveryCode shows a normalised code as xxxx-xxxx-xxxx-xxxx.
func FormatRecoveryCode(code string) string {
	if len(code) != recoveryLength {
		return code
	}
	return code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16]
}

// NormalizeRecoveryCode reads what a person typed: lower-cased, spaces and
// hyphens dropped, "o" read as 0 and "i" and "l" as 1. Anything that is not
// then sixteen characters of the alphabet is not a recovery code.
func NormalizeRecoveryCode(input string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToLower(input) {
		switch r {
		case ' ', '-':
			continue
		case 'o':
			r = '0'
		case 'i', 'l':
			r = '1'
		}
		if !strings.ContainsRune(recoveryAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	if b.Len() != recoveryLength {
		return "", false
	}
	return b.String(), true
}
