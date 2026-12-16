package totp

import (
	"strings"
	"testing"
)

func TestNewRecoveryCodes(t *testing.T) {
	t.Parallel()
	codes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatalf("NewRecoveryCodes: %v", err)
	}
	if len(codes) != RecoveryCodes {
		t.Fatalf("got %d codes, want %d", len(codes), RecoveryCodes)
	}
	seen := map[string]bool{}
	for _, code := range codes {
		if seen[code] {
			t.Errorf("code %q appears twice", code)
		}
		seen[code] = true
		if got, ok := NormalizeRecoveryCode(FormatRecoveryCode(code)); !ok || got != code {
			t.Errorf("code %q does not survive being shown and typed back: %q, %t", code, got, ok)
		}
	}
}

func TestFormatRecoveryCode(t *testing.T) {
	t.Parallel()
	if got := FormatRecoveryCode("abcdefghjkmnpqrs"); got != "abcd-efgh-jkmn-pqrs" {
		t.Errorf("FormatRecoveryCode = %q", got)
	}
}

func TestNormalizeRecoveryCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, input, want string
		ok                bool
	}{
		{"as shown", "abcd-efgh-jkmn-pqrs", "abcdefghjkmnpqrs", true},
		{"upper case with spaces", "ABCD EFGH JKMN PQRS", "abcdefghjkmnpqrs", true},
		{"o read as zero", "0000-0000-0000-000o", "0000000000000000", true},
		{"i and l read as one", "iiii-llll-1111-0000", "1111111111110000", true},
		{"fifteen characters", "abcd-efgh-jkmn-pqr", "", false},
		{"seventeen characters", "abcd-efgh-jkmn-pqrst", "", false},
		{"a character outside the alphabet", "abcd-efgh-jkmn-pqru", "", false},
		{"empty", "", "", false},
		{"a six digit code", "123456", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := NormalizeRecoveryCode(tc.input)
			if ok != tc.ok || got != tc.want {
				t.Errorf("NormalizeRecoveryCode(%q) = (%q, %t), want (%q, %t)", tc.input, got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := NormalizeRecoveryCode(strings.Repeat("a", 16)); !ok {
		t.Error("sixteen a's refused")
	}
}
