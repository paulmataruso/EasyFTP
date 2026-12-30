// SPDX-License-Identifier: AGPL-3.0-only

// Package encshare is "Email Encrypted": a file is encrypted with a random
// AES-256-GCM key that travels only in the emailed link's URL fragment, and the
// server keeps only the ciphertext. This file defines the container format,
// which the browser decrypts with Web Crypto; any change needs a new version
// byte and a matching change in the web decryptor.
//
// Layout (integers are big-endian):
//
//	header, 32 bytes
//	  0  magic "EFTPENC" (7 bytes)
//	  7  version, 1
//	  8  uint32 chunk size in plaintext bytes (1 MiB)
//	  12 4-byte random nonce prefix
//	  16 uint64 plaintext size
//	  24 uint32 metadata length M (ciphertext and tag)
//	  28 uint32 flags, 0
//	metadata, M bytes: AES-GCM of JSON {"name":...,"type":...}, space padded
//	  nonce = prefix || FF FF FF FF FF FF FF FF
//	  AAD   = header || "meta"
//	chunks i = 0 .. n-1, n = max(1, ceil(size / chunk size))
//	  plaintext length = min(chunk size, size - i*chunk size)
//	  stored as ciphertext || 16-byte tag
//	  nonce = prefix || uint64(i)
//	  AAD   = header || uint64(i) || one byte: 1 if i == n-1, else 0
//
// Every AAD starts with the whole header, so the chunk count and sizes are
// authenticated: a reordered, dropped, truncated or extended stream fails.
package encshare

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Sizes of the format.
const (
	Version    = 1
	KeyLen     = 32
	ChunkSize  = 1 << 20
	HeaderLen  = 32
	tagLen     = 16
	metaPad    = 256
	maxMetaLen = 64 << 10
	magic      = "EFTPENC"
)

// MaxPlaintext is the largest file that can be sent.
const MaxPlaintext = int64(2) << 30

var (
	// ErrSizeChanged means the source did not hold exactly the stated bytes.
	ErrSizeChanged = errors.New("encshare: source size changed while it was read")
	// ErrFormat means the container is damaged, truncated or the key is wrong.
	ErrFormat = errors.New("encshare: not a valid encrypted file")
)

// Meta is what only the holder of the key can read.
type Meta struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// NewKey returns a random AES-256 key.
func NewKey() ([]byte, error) {
	k := make([]byte, KeyLen)
	_, err := rand.Read(k)
	return k, err
}

// EncodeKey is the form of the key in the link fragment (#k=...).
func EncodeKey(k []byte) string { return base64.RawURLEncoding.EncodeToString(k) }

func metaJSON(m Meta) ([]byte, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	// Padded so the ciphertext length does not give away the name length.
	for len(b)%metaPad != 0 {
		b = append(b, ' ')
	}
	if len(b)+tagLen > maxMetaLen {
		return nil, errors.New("encshare: metadata too long")
	}
	return b, nil
}

// chunkCount is n in the layout above.
func chunkCount(size int64) int64 {
	if size <= 0 {
		return 1
	}
	return (size + ChunkSize - 1) / ChunkSize
}

// CipherSize is the exact size of the container Encrypt writes.
func CipherSize(size int64, m Meta) (int64, error) {
	b, err := metaJSON(m)
	if err != nil {
		return 0, err
	}
	return HeaderLen + int64(len(b)+tagLen) + size + chunkCount(size)*tagLen, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeyLen {
		return nil, errors.New("encshare: key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func nonce(prefix []byte, counter uint64) []byte {
	return binary.BigEndian.AppendUint64(append(make([]byte, 0, 12), prefix...), counter)
}

const metaCounter = ^uint64(0)

func metaAAD(header []byte) []byte {
	return append(append([]byte{}, header...), "meta"...)
}

func chunkAAD(dst, header []byte, i uint64, final bool) []byte {
	dst = binary.BigEndian.AppendUint64(append(dst[:0], header...), i)
	if final {
		return append(dst, 1)
	}
	return append(dst, 0)
}

// Encrypt writes the container for the size bytes of r to w, holding one chunk
// in memory. A key must be used for one container only.
func Encrypt(w io.Writer, r io.Reader, size int64, m Meta, key []byte) error {
	if size < 0 || size > MaxPlaintext {
		return errors.New("encshare: size out of range")
	}
	aead, err := newGCM(key)
	if err != nil {
		return err
	}
	mj, err := metaJSON(m)
	if err != nil {
		return err
	}
	header := make([]byte, HeaderLen)
	copy(header, magic)
	header[7] = Version
	binary.BigEndian.PutUint32(header[8:], ChunkSize)
	prefix := header[12:16]
	if _, err := rand.Read(prefix); err != nil {
		return err
	}
	binary.BigEndian.PutUint64(header[16:], uint64(size))
	binary.BigEndian.PutUint32(header[24:], uint32(len(mj)+tagLen))
	if _, err := w.Write(header); err != nil {
		return err
	}
	if _, err := w.Write(aead.Seal(nil, nonce(prefix, metaCounter), mj, metaAAD(header))); err != nil {
		return err
	}
	plain := make([]byte, ChunkSize)
	sealed := make([]byte, 0, ChunkSize+tagLen)
	var aad []byte
	n, left := chunkCount(size), size
	for i := range n {
		part := plain[:min(left, ChunkSize)]
		if _, err := io.ReadFull(r, part); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return ErrSizeChanged
			}
			return err
		}
		left -= int64(len(part))
		aad = chunkAAD(aad, header, uint64(i), i == n-1)
		sealed = aead.Seal(sealed[:0], nonce(prefix, uint64(i)), part, aad)
		if _, err := w.Write(sealed); err != nil {
			return err
		}
	}
	if extra, _ := io.ReadFull(r, plain[:1]); extra != 0 {
		return ErrSizeChanged
	}
	return nil
}

// Decrypt is the reference reader of the format (the product decrypts in the
// browser). Plaintext written to w is only trustworthy if the error is nil.
func Decrypt(w io.Writer, r io.Reader, key []byte) (Meta, error) {
	var m Meta
	aead, err := newGCM(key)
	if err != nil {
		return m, err
	}
	header := make([]byte, HeaderLen)
	if _, err := io.ReadFull(r, header); err != nil {
		return m, ErrFormat
	}
	chunk := binary.BigEndian.Uint32(header[8:])
	size := binary.BigEndian.Uint64(header[16:])
	metaLen := binary.BigEndian.Uint32(header[24:])
	flags := binary.BigEndian.Uint32(header[28:]) // none are defined; the browser rejects them too
	if string(header[:7]) != magic || header[7] != Version || chunk != ChunkSize || flags != 0 ||
		size > uint64(MaxPlaintext) || metaLen < tagLen || metaLen > maxMetaLen {
		return m, ErrFormat
	}
	prefix := header[12:16]
	enc := make([]byte, metaLen)
	if _, err := io.ReadFull(r, enc); err != nil {
		return m, ErrFormat
	}
	mj, err := aead.Open(nil, nonce(prefix, metaCounter), enc, metaAAD(header))
	if err != nil {
		return m, ErrFormat
	}
	if err := json.Unmarshal(mj, &m); err != nil {
		return m, ErrFormat
	}
	buf := make([]byte, ChunkSize+tagLen)
	var aad []byte
	n, left := chunkCount(int64(size)), int64(size)
	for i := range n {
		part := buf[:min(left, ChunkSize)+tagLen]
		if _, err := io.ReadFull(r, part); err != nil {
			return m, ErrFormat
		}
		aad = chunkAAD(aad, header, uint64(i), i == n-1)
		plain, err := aead.Open(part[:0], nonce(prefix, uint64(i)), part, aad)
		if err != nil {
			return m, ErrFormat
		}
		left -= int64(len(plain))
		if _, err := w.Write(plain); err != nil {
			return m, fmt.Errorf("encshare: write: %w", err)
		}
	}
	if extra, _ := io.ReadFull(r, buf[:1]); extra != 0 {
		return m, ErrFormat
	}
	return m, nil
}
