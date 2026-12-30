// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"time"
)

// Request statuses (app.signature_requests.status).
const (
	StatusSent     = "sent"
	StatusViewed   = "viewed"
	StatusSigned   = "signed"
	StatusDeclined = "declined"
	StatusExpired  = "expired"
	StatusCanceled = "canceled"
)

const tokenBytes = 32 // 256 bits

// NewToken returns a link token and the hash that is stored for it.
func NewToken() (token string, hash []byte, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token), nil
}

// HashToken is the stored form of a token.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte("easyftp-sign\x00" + token))
	return h[:]
}

// TokenMatches compares a presented token with a stored hash in constant time.
func TokenMatches(token string, hash []byte) bool {
	return subtle.ConstantTimeCompare(HashToken(token), hash) == 1
}

// WellFormed reports whether s can be a token at all.
func WellFormed(s string) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == tokenBytes
}

// Effective is the status at now: an open request past its expiry is expired.
func Effective(status string, expiresAt, now time.Time) string {
	if Open(status) && !expiresAt.After(now) {
		return StatusExpired
	}
	return status
}

// Open reports whether the stored status still awaits the signer.
func Open(status string) bool { return status == StatusSent || status == StatusViewed }
