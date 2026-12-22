package backup

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
)

// Sums are the two digests of an object's bytes that its upload carries: the SHA-256 in hex, which the signature
// covers, and the MD5 in base64, the Content-MD5 a bucket with object lock asks for. MD5 and not one of the
// x-amz-checksum headers: every S3-compatible store knows Content-MD5, and some refuse the newer ones.
type Sums struct{ SHA256, MD5 string }

// Hasher takes both digests in one pass, as an object is written.
type Hasher struct{ sha, md5 hash.Hash }

// NewHasher returns a Hasher that has seen nothing.
func NewHasher() Hasher { return Hasher{sha: sha256.New(), md5: md5.New()} }

// Write never fails: neither hash does.
func (h Hasher) Write(p []byte) (int, error) {
	h.sha.Write(p)
	h.md5.Write(p)
	return len(p), nil
}

// Sums are the digests of everything written so far.
func (h Hasher) Sums() Sums {
	return Sums{
		SHA256: hex.EncodeToString(h.sha.Sum(nil)),
		MD5:    base64.StdEncoding.EncodeToString(h.md5.Sum(nil)),
	}
}
