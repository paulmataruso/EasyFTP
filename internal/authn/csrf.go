// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/url"
)

// CSRFHeader carries the synchronizer token on state-changing requests.
const CSRFHeader = "X-CSRF-Token"

// ErrCSRF is returned on a missing or wrong CSRF token or Origin.
var ErrCSRF = errors.New("authn: CSRF check failed")

// CSRF derives per-session tokens: HMAC-SHA256(csrf_key, sessionID | secret).
type CSRF struct {
	Key []byte
	// PublicOrigin ("https://host[:port]"), if set, is enforced against the
	// Origin header on state-changing requests (security.md §4.3).
	PublicOrigin string
}

// NewCSRF requires a key of at least 32 bytes.
func NewCSRF(key []byte, publicURL string) (*CSRF, error) {
	if len(key) < 32 {
		return nil, errors.New("authn: csrf_key must be at least 32 bytes")
	}
	c := &CSRF{Key: key}
	if publicURL != "" {
		u, err := url.Parse(publicURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, errors.New("authn: invalid public URL for CSRF origin check")
		}
		c.PublicOrigin = u.Scheme + "://" + u.Host
	}
	return c, nil
}

// Token returns the CSRF token for a session.
func (c *CSRF) Token(s *Session) string {
	m := hmac.New(sha256.New, c.Key)
	m.Write([]byte("easyftp-csrf-v1\x00"))
	m.Write([]byte(s.ID))
	m.Write([]byte{0})
	m.Write(s.CSRFSecret)
	return b64.EncodeToString(m.Sum(nil))
}

// Verify compares a presented token in constant time.
func (c *CSRF) Verify(s *Session, presented string) bool {
	if presented == "" {
		return false
	}
	return hmac.Equal([]byte(c.Token(s)), []byte(presented))
}

// SafeMethod reports methods that must not change state.
func SafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// Check validates a request against a session: safe methods pass; others
// need the header token and, when PublicOrigin is set, a matching Origin
// (a missing Origin is rejected).
func (c *CSRF) Check(s *Session, r *http.Request) error {
	if SafeMethod(r.Method) {
		return nil
	}
	if c.PublicOrigin != "" && r.Header.Get("Origin") != c.PublicOrigin {
		return ErrCSRF
	}
	if !c.Verify(s, r.Header.Get(CSRFHeader)) {
		return ErrCSRF
	}
	return nil
}
