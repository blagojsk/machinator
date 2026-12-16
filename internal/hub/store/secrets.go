package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// ErrNoSecretsKey is what every variable read and write returns when no
// master key has been installed. It is a sentinel because the answer to it is
// a configuration change and never a retry: the hub refuses to start when the
// database holds variables and MACHINATOR_SECRETS_KEY does not.
var ErrNoSecretsKey = errors.New("store: no secrets key configured")

// ErrDecrypt is what every way of failing to open a stored value comes back
// as: the wrong key, a row belonging to another organization, a truncated or
// altered ciphertext. GCM cannot tell them apart and neither should a caller
// -- but the API can tell this from a caller's mistake, and answers 500,
// because a hub that cannot open its own rows is misconfigured rather than
// badly asked.
var ErrDecrypt = errors.New("store: could not decrypt")

// secretsKeyLen is AES-256's key length, which is also what HKDF is asked for
// and what a decoded MACHINATOR_SECRETS_KEY has to be.
const secretsKeyLen = 32

// secretsSalt is HKDF's salt: a constant that is neither secret nor random,
// which is exactly what RFC 5869 says a salt may be. Its job is to keep this
// derivation from ever colliding with another use of the same master key,
// and the version in it is what lets a later scheme derive different keys
// from the same environment variable.
const secretsSalt = "machinator/variables/v1"

// UseSecretsKey installs the master key every variable is encrypted under.
// encoded is standard base64 of exactly 32 bytes -- what
// `openssl rand -base64 32` prints and what MACHINATOR_SECRETS_KEY carries.
//
// It is called once, at startup, before the store is shared: like Clock, it
// is configuration and not something a request changes.
func (s *Store) UseSecretsKey(encoded string) error {
	key, err := decodeSecretsKey(encoded)
	if err != nil {
		return err
	}
	s.secretsKey = newDirectRing(key)
	return nil
}

// HasSecretsKey reports whether a master key has been installed. The hub asks
// before it decides whether a database holding variables may start.
func (s *Store) HasSecretsKey() bool {
	active, _ := s.secretsKey.keys()
	return len(active) == secretsKeyLen
}

// decodeSecretsKey turns the configured string into the master key, refusing
// anything that is not 32 bytes: a short key would silently weaken every
// derivation below it.
func decodeSecretsKey(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, ErrNoSecretsKey
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("store: secrets key is not base64: %w", err)
	}
	if len(key) != secretsKeyLen {
		return nil, fmt.Errorf("store: secrets key is %d bytes, want %d", len(key), secretsKeyLen)
	}
	return key, nil
}

// orgSecretsKey derives one organization's key from the master key. HKDF
// rather than the master key itself so that every organization's ciphertexts
// are under a key of their own: one organization's key, if it ever escaped,
// opens nothing belonging to another.
func orgSecretsKey(master []byte, orgID string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, master, []byte(secretsSalt), "organization "+orgID, secretsKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: derive organization key: %w", err)
	}
	return key, nil
}

// gcmFor builds the AEAD for one organization.
func gcmFor(master []byte, orgID string) (cipher.AEAD, error) {
	if len(master) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	key, err := orgSecretsKey(master, orgID)
	if err != nil {
		return nil, err
	}
	return newGCM(key)
}

// newGCM builds the AEAD for one derived key.
func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("store: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("store: gcm: %w", err)
	}
	return gcm, nil
}

// sealValue encrypts one value for one organization. The result is the nonce
// followed by the ciphertext and its tag: a fresh random nonce per write,
// which is what AES-GCM requires of a key used more than once, kept with the
// ciphertext because it is not a secret and has nowhere else to live.
//
// The organization id is the additional data. It is authenticated but not
// stored, so a row copied into another organization fails to open twice over:
// under the wrong key, and against the wrong additional data.
func sealValue(ring *keyRing, orgID, value string) ([]byte, error) {
	master, err := ring.sealKey()
	if err != nil {
		return nil, err
	}
	return sealUnder(master, orgID, value)
}

// sealUnder is sealValue under one named master key.
func sealUnder(master []byte, orgID, value string) ([]byte, error) {
	gcm, err := gcmFor(master, orgID)
	if err != nil {
		return nil, err
	}
	return sealWith(gcm, orgID, value)
}

// sealWith is the seal every kind of sealed value shares: a fresh nonce in
// front of the ciphertext, and aad authenticated and not stored.
func sealWith(gcm cipher.AEAD, aad, value string) ([]byte, error) {
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("store: read nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, []byte(value), []byte(aad)), nil
}

// openValue is sealValue's inverse. Every way of failing -- the wrong key,
// the wrong organization, a truncated or altered ciphertext -- comes back as
// the same error, because GCM cannot tell them apart and neither should a
// caller.
func openValue(ring *keyRing, orgID string, sealed []byte) (string, error) {
	return ring.open(func(master []byte) (string, error) { return openUnder(master, orgID, sealed) })
}

// openUnder is openValue under one named master key.
func openUnder(master []byte, orgID string, sealed []byte) (string, error) {
	gcm, err := gcmFor(master, orgID)
	if err != nil {
		return "", err
	}
	return openWith(gcm, orgID, sealed)
}

// openWith is sealWith's inverse.
func openWith(gcm cipher.AEAD, aad string, sealed []byte) (string, error) {
	if len(sealed) < gcm.NonceSize() {
		return "", fmt.Errorf("%w: ciphertext is too short to hold a nonce", ErrDecrypt)
	}
	nonce, body := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, []byte(aad))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	return string(plain), nil
}
