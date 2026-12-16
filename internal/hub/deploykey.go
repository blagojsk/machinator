package hub

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"strings"
)

// The OpenSSH key encoding, written out by hand.
//
// A deploy key has to be readable by `ssh -i`, which means OpenSSH's own
// private key container and its own public key line -- neither of which the
// standard library writes. Both are short, fully specified formats built out
// of length-prefixed strings, and writing the two of them here is a great deal
// less than the dependency that would otherwise be the alternative.
//
// The formats are PROTOCOL.key (the private container) and RFC 4253 section
// 6.6 (the public blob): every field is a uint32 length followed by that many
// bytes, and the container is padded to the cipher's block size, which for the
// unencrypted "none" cipher is 8.

// keyAlgorithm is the one algorithm machinator generates. ed25519 rather than
// RSA: every forge that takes a deploy key takes this, the key is 32 bytes,
// and there is no key size to get wrong.
const keyAlgorithm = "ssh-ed25519"

// openSSHMagic opens the private key container, NUL included.
const openSSHMagic = "openssh-key-v1\x00"

// openSSHBlockSize is the "none" cipher's block size, which the private
// section is padded up to.
const openSSHBlockSize = 8

// pemTypeOpenSSH is the PEM label the container is armoured with. OpenSSH
// refuses a key under any other.
const pemTypeOpenSSH = "OPENSSH PRIVATE KEY"

// deployKey is one generated keypair as the hub stores it: the private half
// in OpenSSH's container, and the public half as the single line that goes
// into a repository's deploy keys.
type deployKey struct {
	private string
	public  string
}

// NewDeployKey generates an ed25519 keypair and returns both halves as
// OpenSSH writes them: the private key in its own container, which is what
// `ssh -i` reads, and the public line that goes into a repository's deploy
// keys. comment is what that line ends with -- the name of the source, so an
// operator reading a repository's deploy keys can tell which one this is.
//
// It is exported for the management CLI, which writes to the database with no
// Service to go through and still has to generate exactly the same key.
func NewDeployKey(comment string) (private, public string, err error) {
	key, err := newDeployKey(comment)
	if err != nil {
		return "", "", err
	}
	return key.private, key.public, nil
}

// newDeployKey generates an ed25519 keypair and encodes both halves.
func newDeployKey(comment string) (deployKey, error) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return deployKey{}, fmt.Errorf("hub: generate deploy key: %w", err)
	}
	return encodeDeployKey(public, private, comment), nil
}

// encodeDeployKey is newDeployKey without the randomness, so a test can check
// the encoding against a known vector rather than against itself.
func encodeDeployKey(public ed25519.PublicKey, private ed25519.PrivateKey, comment string) deployKey {
	comment = strings.TrimSpace(comment)
	blob := publicKeyBlob(public)
	return deployKey{
		private: string(privateKeyPEM(blob, public, private, comment)),
		public:  publicKeyLine(blob, comment),
	}
}

// publicKeyBlob is the wire encoding of an ed25519 public key: the algorithm
// name and the 32 key bytes, each length-prefixed. It appears three times in
// one key file -- in the public line, in the container's public section, and
// again inside its private section -- which is why it is built once.
func publicKeyBlob(public ed25519.PublicKey) []byte {
	var b []byte
	b = appendSSHString(b, []byte(keyAlgorithm))
	b = appendSSHString(b, public)
	return b
}

// publicKeyLine is what goes into a repository's deploy keys: the algorithm,
// the base64 blob, and a comment.
func publicKeyLine(blob []byte, comment string) string {
	line := keyAlgorithm + " " + base64.StdEncoding.EncodeToString(blob)
	if comment != "" {
		line += " " + comment
	}
	return line
}

// privateKeyPEM writes the OpenSSH private key container: no cipher, no key
// derivation, one key, and the private section padded to the block size.
//
// The two check integers are OpenSSH's own way of telling a wrong passphrase
// from a right one; with no cipher there is nothing to get wrong, but they
// still have to match each other or ssh refuses the file. They are a constant
// here rather than random for exactly that reason -- nothing reads them, and a
// fixed pair makes this function's output a function of its input.
func privateKeyPEM(blob []byte, public ed25519.PublicKey, private ed25519.PrivateKey, comment string) []byte {
	const checkInt uint32 = 0x6d616368 // "mach"

	var section []byte
	section = binary.BigEndian.AppendUint32(section, checkInt)
	section = binary.BigEndian.AppendUint32(section, checkInt)
	section = appendSSHString(section, []byte(keyAlgorithm))
	section = appendSSHString(section, public)
	// OpenSSH stores the ed25519 private key as the 64 bytes crypto/ed25519
	// calls a PrivateKey: the 32-byte seed followed by the public key.
	section = appendSSHString(section, private)
	section = appendSSHString(section, []byte(comment))
	// 1, 2, 3, ... up to the block size, which is what OpenSSH pads with and
	// what it checks for when it reads one back.
	for i := byte(1); len(section)%openSSHBlockSize != 0; i++ {
		section = append(section, i)
	}

	var body []byte
	body = append(body, openSSHMagic...)
	body = appendSSHString(body, []byte("none")) // cipher
	body = appendSSHString(body, []byte("none")) // kdf
	body = appendSSHString(body, nil)            // kdf options
	body = binary.BigEndian.AppendUint32(body, 1)
	body = appendSSHString(body, blob)
	body = appendSSHString(body, section)

	return pem.EncodeToMemory(&pem.Block{Type: pemTypeOpenSSH, Bytes: body})
}

// appendSSHString appends one length-prefixed field, which is the whole of
// the encoding both formats are built out of.
func appendSSHString(dst, s []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(s)))
	return append(dst, s...)
}
