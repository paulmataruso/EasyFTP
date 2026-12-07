// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func TestCheckpointSignVerify(t *testing.T) {
	pub, priv := testKey(t)
	h := Genesis("g")
	c, err := SignCheckpoint(priv, 4812, h, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.VerifySignature(pub); err != nil {
		t.Fatal(err)
	}
	if c.KeyID != KeyID(pub) {
		t.Fatal("key id")
	}
	// message layout
	m := c.SignedMessage()
	if !bytes.HasPrefix(m, []byte(CheckpointDomain)) || len(m) != len(CheckpointDomain)+48 {
		t.Fatal("message layout")
	}
	mut := map[string]func(c *Checkpoint){
		"seq":   func(c *Checkpoint) { c.ChainSeq++ },
		"hash":  func(c *Checkpoint) { c.ChainHash[0] ^= 1 },
		"time":  func(c *Checkpoint) { c.CreatedAt = c.CreatedAt.Add(time.Microsecond) },
		"sig":   func(c *Checkpoint) { c.Signature = append([]byte(nil), c.Signature...); c.Signature[3] ^= 0x80 },
		"nosig": func(c *Checkpoint) { c.Signature = nil },
		"keyid": func(c *Checkpoint) { c.KeyID = "0000000000000000" },
	}
	for n, f := range mut {
		x := c
		f(&x)
		if x.VerifySignature(pub) == nil {
			t.Errorf("%s: forged checkpoint accepted", n)
		}
	}
	otherPub, _ := testKey(t)
	if c.VerifySignature(otherPub) == nil {
		t.Error("wrong key accepted")
	}
	if c.VerifySignature(nil) == nil {
		t.Error("nil key accepted")
	}
	// the domain prefix matters: a signature over the bare fields is not valid
	bare := c
	bare.Signature = ed25519.Sign(priv, m[len(CheckpointDomain):])
	if bare.VerifySignature(pub) == nil {
		t.Error("unprefixed signature accepted")
	}
	if _, err := SignCheckpoint(priv, 0, h, t0); err == nil {
		t.Error("seq 0 accepted")
	}
	if _, err := SignCheckpoint(nil, 1, h, t0); err == nil {
		t.Error("nil key signed")
	}
}

func TestKeyPEMRoundTripAndFingerprint(t *testing.T) {
	pub, priv := testKey(t)
	pp, err := MarshalPrivateKeyPEM(priv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pp), "BEGIN PRIVATE KEY") {
		t.Fatal("not PKCS#8")
	}
	priv2, err := LoadPrivateKeyPEM(pp)
	if err != nil || !priv.Equal(priv2) {
		t.Fatalf("private: %v", err)
	}
	bp, _ := MarshalPublicKeyPEM(pub)
	pub2, err := LoadPublicKeyPEM(bp)
	if err != nil || !pub.Equal(pub2) {
		t.Fatalf("public: %v", err)
	}
	if len(Fingerprint(pub)) != 64 || KeyID(pub) != Fingerprint(pub)[:16] || !strings.HasPrefix(FingerprintDisplay(pub), "SHA256:") {
		t.Fatal("fingerprint format")
	}
	if Fingerprint(pub) == Fingerprint(priv.Public().(ed25519.PublicKey)) == false {
		t.Fatal("fingerprint mismatch for same key")
	}
	otherPub, _ := testKey(t)
	if Fingerprint(pub) == Fingerprint(otherPub) {
		t.Fatal("fingerprints collide")
	}
	// rejects
	if _, err := LoadPrivateKeyPEM([]byte("garbage")); err == nil {
		t.Error("garbage")
	}
	if _, err := LoadPrivateKeyPEM(bp); err == nil {
		t.Error("public pem as private")
	}
	if _, err := LoadPublicKeyPEM(pp); err == nil {
		t.Error("private pem as public")
	}
	rsaLike := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1, 2, 3}})
	if _, err := LoadPrivateKeyPEM(rsaLike); err == nil {
		t.Error("bad der")
	}
	_ = x509.ErrUnsupportedAlgorithm
}
