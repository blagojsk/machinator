package hubbackup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strconv"
	"testing"
	"testing/iotest"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func encrypt(t *testing.T, pass string, salt io.Reader, plain []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	e, err := NewEncrypter(&out, []byte(pass), salt)
	if err != nil {
		t.Fatal(err)
	}
	// Written in odd pieces so a partial block is carried between calls.
	for rest := plain; len(rest) > 0; {
		n := min(7, len(rest))
		if _, err := e.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestDecryptsWhatOpensslWrote(t *testing.T) {
	t.Parallel()
	enc, plain := readFixture(t, "openssl.enc"), readFixture(t, "plain")
	got, err := io.ReadAll(NewDecrypter(bytes.NewReader(enc), []byte("test-passphrase-not-a-secret")))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("decrypted %q, want %q", got, plain)
	}
}

func TestEncryptsByteForByteLikeOpenssl(t *testing.T) {
	t.Parallel()
	enc := readFixture(t, "openssl.enc")
	got := encrypt(t, "test-passphrase-not-a-secret", bytes.NewReader(enc[8:16]), readFixture(t, "plain"))
	if !bytes.Equal(got, enc) {
		t.Error("the encrypted file differs from openssl's for the same salt")
	}
}

func TestRoundTripLengths(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 15, 16, 17, 1 << 20} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			plain := make([]byte, n)
			_, _ = rand.Read(plain)
			enc := encrypt(t, "pw", rand.Reader, plain)
			// OneByteReader makes every chunk boundary fall in a different place.
			got, err := io.ReadAll(iotest.OneByteReader(NewDecrypter(bytes.NewReader(enc), []byte("pw"))))
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("round trip of %d bytes: err %v, equal %v", n, err, bytes.Equal(got, plain))
			}
		})
	}
}

func TestDecryptRefusals(t *testing.T) {
	t.Parallel()
	enc := readFixture(t, "openssl.enc")
	pass := "test-passphrase-not-a-secret"
	tests := []struct {
		name string
		data []byte
		pass string
		want error
	}{
		{"wrong passphrase", enc, "another", ErrCorrupt},
		{"no magic", append([]byte("Salted_X"), enc[8:]...), pass, ErrNotEncrypted},
		{"empty", nil, pass, ErrNotEncrypted},
		{"truncated last block", enc[:len(enc)-5], pass, ErrCorrupt},
		{"a whole block missing and bad padding", enc[:len(enc)-16], pass, ErrCorrupt},
		{"header only", enc[:16], pass, ErrCorrupt},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := io.ReadAll(NewDecrypter(bytes.NewReader(tc.data), []byte(tc.pass)))
			if !errors.Is(err, tc.want) {
				t.Errorf("error = %v, want %v", err, tc.want)
			}
		})
	}
}
