package store_test

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

// TestPasswordCost pins the split the test suite rests on: production hashes at
// OWASP's floor, this binary hashes cheaply because storetest.Main said so, and
// a hash made at either count verifies, because each carries its own.
func TestPasswordCost(t *testing.T) {
	t.Parallel()

	if store.ProductionPasswordIterations != 600000 {
		t.Errorf("production PBKDF2 count = %d, want 600000", store.ProductionPasswordIterations)
	}
	if got := store.PasswordIterations(); got != store.TestPasswordIterations {
		t.Fatalf("this test binary hashes at %d, want %d: storetest.Main did not lower the cost",
			got, store.TestPasswordIterations)
	}

	// Built by hand at the production count rather than by raising the shared
	// count, which the parallel tests in this package are reading.
	salt := []byte("0123456789abcdef")
	key, err := pbkdf2.Key(sha256.New, "correct horse", salt, store.ProductionPasswordIterations, 32)
	if err != nil {
		t.Fatalf("pbkdf2.Key: %v", err)
	}
	production := fmt.Sprintf("%s$%d$%s$%s", store.PasswordScheme, store.ProductionPasswordIterations,
		hex.EncodeToString(salt), hex.EncodeToString(key))

	cheap, err := store.HashPassword("correct horse")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if want := fmt.Sprintf("%s$%d$", store.PasswordScheme, store.TestPasswordIterations); !strings.HasPrefix(cheap, want) {
		t.Errorf("HashPassword = %q, want it to start %q", cheap, want)
	}

	tests := []struct {
		name     string
		encoded  string
		password string
		want     bool
	}{
		{"a production-cost hash verifies", production, "correct horse", true},
		{"a production-cost hash refuses a wrong password", production, "battery staple", false},
		{"a test-cost hash verifies", cheap, "correct horse", true},
		{"a test-cost hash refuses a wrong password", cheap, "battery staple", false},
		{"the decoy refuses the password that hashes to it", store.DecoyHash(), "", false},
		{"the decoy refuses any other", store.DecoyHash(), "correct horse", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := store.VerifyPassword(tt.encoded, tt.password); got != tt.want {
				t.Errorf("VerifyPassword = %v, want %v", got, tt.want)
			}
		})
	}

	if want := fmt.Sprintf("%s$%d$", store.PasswordScheme, store.TestPasswordIterations); !strings.HasPrefix(store.DecoyHash(), want) {
		t.Errorf("DecoyHash = %q, want it to cost what a real sign-in costs, starting %q", store.DecoyHash(), want)
	}
}
