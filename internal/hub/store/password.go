package store

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// A password is the one secret in machinator a person chose, so it is the one
// that gets a slow hash. Everything else -- a host token, an API token, a
// session, an invitation -- is randomness this package generated, where plain
// SHA-256 is right and a slow hash would only cost latency; see hashSecret.
const (
	// passwordScheme prefixes the stored string, so a future scheme can be
	// told apart from this one without guessing at the field count.
	passwordScheme = "pbkdf2-sha256"
	// productionPasswordIterations is OWASP's 2023 floor for PBKDF2-HMAC-SHA256.
	// The count is written into every hash rather than only read from here, so
	// raising it leaves the passwords hashed under the old count verifiable.
	productionPasswordIterations = 600000
	// testPasswordIterations is what UseTestPasswordCost lowers the count to.
	// Under -race one production-cost hash takes seconds, and every account a
	// test creates or signs in with pays it.
	testPasswordIterations = 1000
	passwordSaltBytes      = 16
	passwordKeyBytes       = 32
	// generatedPasswordBytes is what `user add` and `admin add` print once.
	// Sixteen random bytes, hex: long enough that it is a credential and not
	// a guess, short enough to read down a phone.
	generatedPasswordBytes = 16
)

// errBadPassword is what every failed sign-in is, whatever the reason: an
// email nobody holds, a wrong password, a deactivated user. One error, so no
// caller can turn the difference into an answer about who has an account.
var errBadPassword = errors.New("store: email or password is wrong")

// passwordIterations is the count new hashes are made with. It is only ever
// productionPasswordIterations outside a test binary; see UseTestPasswordCost.
var passwordIterations = productionPasswordIterations

// UseTestPasswordCost lowers the PBKDF2 count new password hashes are made
// with to testPasswordIterations, for the rest of the process. It is for
// storetest.Main, before any test runs, and panics outside a test binary, so a
// hub cannot be built that hashes passwords cheaply. Hashes already stored keep
// verifying, since each carries its own count.
func UseTestPasswordCost() {
	if !testing.Testing() {
		panic("store: UseTestPasswordCost called outside a test binary")
	}
	passwordIterations = testPasswordIterations
}

// hashPassword derives the string stored in users.password_hash:
// "pbkdf2-sha256$<iterations>$<salt hex>$<key hex>". The salt and the count
// travel with the key because verification needs both and nothing else does.
func hashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("store: password is required")
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("store: read random bytes: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, passwordIterations, passwordKeyBytes)
	if err != nil {
		return "", fmt.Errorf("store: hash password: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", passwordScheme, passwordIterations,
		hex.EncodeToString(salt), hex.EncodeToString(key)), nil
}

// verifyPassword reports whether password produces encoded. The comparison is
// constant-time: a password checked byte by byte tells whoever is guessing how
// much of it was right.
func verifyPassword(encoded, password string) bool {
	scheme, rest, ok := strings.Cut(encoded, "$")
	if !ok || scheme != passwordScheme {
		return false
	}
	iterations, rest, ok := strings.Cut(rest, "$")
	if !ok {
		return false
	}
	iter, err := strconv.Atoi(iterations)
	if err != nil || iter <= 0 {
		return false
	}
	saltHex, keyHex, ok := strings.Cut(rest, "$")
	if !ok {
		return false
	}
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(keyHex)
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// generatePassword returns the password `user add` prints once. There is no
// second copy: the database keeps only the hash above.
func generatePassword() (string, error) {
	return randomHex(generatedPasswordBytes)
}
