// Package hubbackup backs up a self-hosted hub's own database from its host: a dump taken by PostgreSQL's own
// tools, encrypted in the format openssl reads, checked, uploaded to S3-compatible storage and pruned, a restore that
// hands a dump back on a stream, and a drill that proves the newest dump restores.
//
// Nothing here opens the hub's store. Every program is started through a backup.Runner with its arguments as
// values of their own, and the streams, the clock and the configuration are parameters.
package hubbackup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
)

// The format is the one `openssl enc -aes-256-cbc -pbkdf2 -iter 200000 -salt` writes: the magic, an eight-byte
// salt, then AES-256-CBC with PKCS#7 padding under a key and a vector taken from PBKDF2-HMAC-SHA-256.
const (
	magic      = "Salted__"
	saltLen    = 8
	headerLen  = len(magic) + saltLen
	pbkdf2Iter = 200000
	keyLen     = 32
)

// ErrNotEncrypted is returned by a Decrypter whose input does not begin with the openssl salt header.
var ErrNotEncrypted = errors.New("hub backup: the data is not in the openssl salted format")

// ErrCorrupt is returned by a Decrypter whose input is cut short, or whose padding is wrong, which is what a wrong
// passphrase looks like in nine cases of ten, and a damaged object the rest.
var ErrCorrupt = errors.New("hub backup: the data is truncated, damaged or not encrypted under this passphrase")

// derive returns the cipher.Block and the vector for one passphrase and salt.
func derive(passphrase, salt []byte) (cipher.Block, []byte, error) {
	k, err := pbkdf2.Key(sha256.New, string(passphrase), salt, pbkdf2Iter, keyLen+aes.BlockSize)
	if err != nil {
		return nil, nil, fmt.Errorf("hub backup: derive the key: %w", err)
	}
	block, err := aes.NewCipher(k[:keyLen])
	if err != nil {
		return nil, nil, fmt.Errorf("hub backup: derive the key: %w", err)
	}
	return block, k[keyLen:], nil
}

// Encrypter encrypts what is written to it into the underlying writer. Close writes the final padded block; it does
// not close the underlying writer.
type Encrypter struct {
	w       io.Writer
	cbc     cipher.BlockMode
	pending []byte
	closed  bool
}

// NewEncrypter writes the header, with a salt read from random, and returns an Encrypter over w. The passphrase is
// the exact bytes openssl reads from a -pass file: the first line without its line break.
func NewEncrypter(w io.Writer, passphrase []byte, random io.Reader) (*Encrypter, error) {
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(random, salt); err != nil {
		return nil, fmt.Errorf("hub backup: read a salt: %w", err)
	}
	block, iv, err := derive(passphrase, salt)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(append([]byte(magic), salt...)); err != nil {
		return nil, fmt.Errorf("hub backup: write the header: %w", err)
	}
	return &Encrypter{w: w, cbc: cipher.NewCBCEncrypter(block, iv)}, nil
}

// Write encrypts p. Whole blocks go to the underlying writer at once; a partial block waits for the next call or for
// Close.
func (e *Encrypter) Write(p []byte) (int, error) {
	if e.closed {
		return 0, errors.New("hub backup: write after close")
	}
	e.pending = append(e.pending, p...)
	full := len(e.pending) / aes.BlockSize * aes.BlockSize
	if full > 0 {
		out := make([]byte, full)
		e.cbc.CryptBlocks(out, e.pending[:full])
		if _, err := e.w.Write(out); err != nil {
			return 0, err
		}
		e.pending = append(e.pending[:0], e.pending[full:]...)
	}
	return len(p), nil
}

// Close pads and writes the last block. Calling it twice is harmless.
func (e *Encrypter) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	pad := aes.BlockSize - len(e.pending)
	last := append(e.pending, bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(last))
	e.cbc.CryptBlocks(out, last)
	_, err := e.w.Write(out)
	return err
}

// Decrypter decrypts what it reads from the underlying reader. The last block is held back until the end of the
// input so that the padding can be checked and removed; an error in it is returned in place of io.EOF.
type Decrypter struct {
	r       io.Reader
	pass    []byte
	cbc     cipher.BlockMode
	raw     []byte // ciphertext read but not yet a whole block
	held    []byte // the last decrypted block, withheld until another follows or the input ends
	out     []byte // plaintext ready to be read
	err     error
	started bool
}

// NewDecrypter returns a Decrypter over r for one passphrase. Nothing is read until the first Read.
func NewDecrypter(r io.Reader, passphrase []byte) *Decrypter {
	return &Decrypter{r: r, pass: passphrase}
}

// Read implements io.Reader.
func (d *Decrypter) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(d.out) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		d.fill()
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

// fill reads and decrypts one chunk, or records why it cannot.
func (d *Decrypter) fill() {
	if !d.started {
		d.started = true
		header := make([]byte, headerLen)
		if _, err := io.ReadFull(d.r, header); err != nil || string(header[:len(magic)]) != magic {
			d.err = ErrNotEncrypted
			return
		}
		block, iv, err := derive(d.pass, header[len(magic):])
		if err != nil {
			d.err = err
			return
		}
		d.cbc = cipher.NewCBCDecrypter(block, iv)
		return
	}
	chunk := make([]byte, 32<<10)
	n, err := d.r.Read(chunk)
	data := append(d.raw, chunk[:n]...)
	full := len(data) / aes.BlockSize * aes.BlockSize
	if full > 0 {
		plain := make([]byte, full)
		d.cbc.CryptBlocks(plain, data[:full])
		all := append(d.held, plain...)
		d.out = append(d.out, all[:len(all)-aes.BlockSize]...)
		d.held = append([]byte(nil), all[len(all)-aes.BlockSize:]...)
	}
	d.raw = append([]byte(nil), data[full:]...)
	switch {
	case errors.Is(err, io.EOF):
		d.err = d.finish()
	case err != nil:
		d.err = fmt.Errorf("hub backup: read the encrypted data: %w", err)
	}
}

// finish checks the last block's padding at the end of the input and releases what is left of the plaintext.
func (d *Decrypter) finish() error {
	if len(d.raw) != 0 || len(d.held) != aes.BlockSize {
		return ErrCorrupt
	}
	pad := int(d.held[aes.BlockSize-1])
	if pad < 1 || pad > aes.BlockSize {
		return ErrCorrupt
	}
	for _, b := range d.held[aes.BlockSize-pad:] {
		if int(b) != pad {
			return ErrCorrupt
		}
	}
	d.out = append(d.out, d.held[:aes.BlockSize-pad]...)
	d.held = nil
	return io.EOF
}
