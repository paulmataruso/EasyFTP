// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// CheckpointDomain prefixes every signed checkpoint message so a signature can
// never be replayed in another context. (database.md says the signature covers
// "seq || hash || created_at"; the prefix is our addition and is part of the
// format.)
const CheckpointDomain = "easyftp-audit-checkpoint-v1\x00"

// Checkpoint mirrors audit.checkpoints.
type Checkpoint struct {
	ChainSeq  int64
	ChainHash Hash
	CreatedAt time.Time
	KeyID     string
	Signature []byte

	AnchorKind string
	AnchorRef  string
	AnchoredAt time.Time
}

// SignedMessage is the exact byte string that is signed:
// domain || int64be(seq) || chain_hash || int64be(created_at us).
func (c Checkpoint) SignedMessage() []byte {
	m := make([]byte, 0, len(CheckpointDomain)+8+32+8)
	m = append(m, CheckpointDomain...)
	m = binary.BigEndian.AppendUint64(m, uint64(c.ChainSeq))
	m = append(m, c.ChainHash[:]...)
	m = binary.BigEndian.AppendUint64(m, uint64(micros(c.CreatedAt)))
	return m
}

// SignCheckpoint signs (seq, hash, createdAt) with key.
func SignCheckpoint(key ed25519.PrivateKey, seq int64, hash Hash, createdAt time.Time) (Checkpoint, error) {
	if len(key) != ed25519.PrivateKeySize {
		return Checkpoint{}, errors.New("audit: invalid ed25519 private key")
	}
	if seq < 1 {
		return Checkpoint{}, errors.New("audit: checkpoint sequence must be >= 1")
	}
	c := Checkpoint{ChainSeq: seq, ChainHash: hash, CreatedAt: createdAt.UTC().Truncate(time.Microsecond)}
	c.KeyID = KeyID(key.Public().(ed25519.PublicKey))
	c.Signature = ed25519.Sign(key, c.SignedMessage())
	return c, nil
}

// VerifySignature checks the Ed25519 signature (and KeyID, when set).
func (c Checkpoint) VerifySignature(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid ed25519 public key")
	}
	if c.KeyID != "" && c.KeyID != KeyID(pub) {
		return fmt.Errorf("checkpoint signed by key %s, verifying with %s", c.KeyID, KeyID(pub))
	}
	if len(c.Signature) != ed25519.SignatureSize || !ed25519.Verify(pub, c.SignedMessage(), c.Signature) {
		return errors.New("signature invalid")
	}
	return nil
}

// Fingerprint is the full SHA-256 of the raw public key, as lowercase hex
// grouped for display by FingerprintDisplay.
func Fingerprint(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:])
}

// KeyID is the short identifier stored in audit.checkpoints.key_id
// (first 16 hex characters of the fingerprint).
func KeyID(pub ed25519.PublicKey) string { return Fingerprint(pub)[:16] }

// FingerprintDisplay renders the fingerprint as "SHA256:ab12:cd34:..." for the UI.
func FingerprintDisplay(pub ed25519.PublicKey) string {
	f := Fingerprint(pub)
	out := "SHA256"
	for i := 0; i < len(f); i += 4 {
		out += ":" + f[i:i+4]
	}
	return out
}

// LoadPrivateKeyPEM parses an unencrypted PKCS#8 "PRIVATE KEY" PEM block
// holding an Ed25519 key.
func LoadPrivateKeyPEM(data []byte) (ed25519.PrivateKey, error) {
	blk, _ := pem.Decode(data)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, errors.New("audit: expected a PKCS#8 PEM block of type PRIVATE KEY")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("audit: parse PKCS#8: %w", err)
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("audit: key is %T, want Ed25519", k)
	}
	return priv, nil
}

// LoadPublicKeyPEM parses a PKIX "PUBLIC KEY" PEM block holding an Ed25519 key.
func LoadPublicKeyPEM(data []byte) (ed25519.PublicKey, error) {
	blk, _ := pem.Decode(data)
	if blk == nil || blk.Type != "PUBLIC KEY" {
		return nil, errors.New("audit: expected a PKIX PEM block of type PUBLIC KEY")
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("audit: parse PKIX: %w", err)
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("audit: key is %T, want Ed25519", k)
	}
	return pub, nil
}

// MarshalPrivateKeyPEM encodes key as PKCS#8 PEM (for key generation tooling).
func MarshalPrivateKeyPEM(key ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// MarshalPublicKeyPEM encodes pub as PKIX PEM.
func MarshalPublicKeyPEM(pub ed25519.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}
