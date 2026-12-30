// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// Link kinds.
const (
	LinkContent  = "content"  // the Document Server downloads a file's content
	LinkCallback = "callback" // the Document Server reports on an edit session
)

// Link lifetimes. A callback link must outlive a long editing session.
const (
	ContentTTL  = 15 * time.Minute
	CallbackTTL = 30 * 24 * time.Hour
)

// Link is what a link token is bound to.
type Link struct {
	Kind      string `json:"k"`
	NodeID    string `json:"n"`
	VersionNo int32  `json:"v,omitempty"`
	SHA256    string `json:"h,omitempty"`
	SessionID string `json:"s,omitempty"`
	Expires   int64  `json:"e"`
	Nonce     string `json:"j"`
}

// linkKey derives the link key from an app-only secret (session_key), never from
// the JWT secret shared with the Document Server: it must not be able to mint links.
func linkKey(secret []byte) []byte { return mac(secret, "easyftp-office-link-v1") }

// SignLink makes a URL-safe token for l, valid for ttl.
func SignLink(secret []byte, l Link, now time.Time, ttl time.Duration) string {
	l.Expires, l.Nonce = now.Add(ttl).Unix(), ids.String(ids.NewUUID())
	b, _ := json.Marshal(l) // a struct of strings and integers cannot fail
	s := b64.EncodeToString(b)
	return s + "." + b64.EncodeToString(mac(linkKey(secret), s))
}

// VerifyLink checks a token of the given kind.
func VerifyLink(secret []byte, token, kind string, now time.Time) (Link, error) {
	var l Link
	s, sig, ok := strings.Cut(token, ".")
	if !ok || len(secret) == 0 {
		return l, ErrToken
	}
	got, err := b64.DecodeString(sig)
	if err != nil || !hmac.Equal(got, mac(linkKey(secret), s)) {
		return l, ErrToken
	}
	b, err := b64.DecodeString(s)
	if err != nil || json.Unmarshal(b, &l) != nil || l.Kind != kind || now.Unix() > l.Expires {
		return Link{}, ErrToken
	}
	return l, nil
}

// DocKey is the Document Server's cache key for one content of one file. It
// changes whenever the current version changes. salt separates a new attempt
// from a session that ended in a save error.
func DocKey(nodeID string, versionNo int32, sha []byte, salt string) string {
	sum := sha256.Sum256([]byte(nodeID + "|" + strconv.Itoa(int(versionNo)) + "|" + hex.EncodeToString(sha) + "|" + salt))
	return hex.EncodeToString(sum[:20])
}
