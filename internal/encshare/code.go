// SPDX-License-Identifier: AGPL-3.0-only

package encshare

import (
	"crypto/rand"
	"strings"
	"time"
)

// The one-time code gates the download of the ciphertext. It is not the key.
const (
	// codeAlphabet is Crockford base32: no I, L, O or U.
	codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	codeLen      = 8 // 40 bits
)

// NewCode returns a random code in its displayed form, XXXX-XXXX.
func NewCode() (string, error) {
	b := make([]byte, codeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = codeAlphabet[b[i]%32] // 32 divides 256: no bias
	}
	return string(b[:4]) + "-" + string(b[4:]), nil
}

var codeFixer = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1")

// NormalizeCode turns what a person typed into the form that is hashed: upper
// case, without separators, look-alike letters mapped. False if it cannot be a
// code at all.
func NormalizeCode(in string) (string, bool) {
	if len(in) > 64 {
		return "", false
	}
	s := codeFixer.Replace(strings.ToUpper(strings.TrimSpace(in)))
	if len(s) != codeLen || strings.Trim(s, codeAlphabet) != "" {
		return "", false
	}
	return s, true
}

// Share statuses (app.encrypted_shares.status).
const (
	StatusSent    = "sent"
	StatusOpened  = "opened"
	StatusExpired = "expired"
	StatusRevoked = "revoked"
)

// Effective is the status at now.
func Effective(status string, expiresAt, now time.Time) string {
	if status != StatusRevoked && !expiresAt.After(now) {
		return StatusExpired
	}
	return status
}
