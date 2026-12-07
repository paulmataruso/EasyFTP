// SPDX-License-Identifier: AGPL-3.0-only

// Package authn is EasyFTP's authentication core: argon2id password hashing
// and policy, login with throttling and lockout, server-side sessions, CSRF
// tokens, single-use invitation/reset tokens and net/http middleware helpers.
//
// All persistence sits behind small interfaces (UserStore, SessionStore,
// ThrottleStore, TokenStore) that mirror docs/architecture/database.md §4.1;
// the SQL implementations live elsewhere. See docs/architecture/security.md
// §4.1-4.4, §4.9 and threats T5-T8, T26.
//
// There is no MFA in v1 (owner decision D3): the same username and password
// serve web, SFTP, FTPS and WebDAV, so every channel goes through
// Authenticator.Verify and the same throttle.
package authn

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// Clock returns the current time; tests inject a fake.
type Clock func() time.Time

func (c Clock) now() time.Time {
	if c == nil {
		return time.Now()
	}
	return c()
}

// Channel is the access channel a credential check is made for.
type Channel string

const (
	ChannelWeb    Channel = "web"
	ChannelSFTP   Channel = "sftp"
	ChannelFTP    Channel = "ftp" // FTP and FTPS both map to the "ftps"/"ftp" protocol names
	ChannelFTPS   Channel = "ftps"
	ChannelWebDAV Channel = "webdav"
)

// Valid reports whether c is a known channel.
func (c Channel) Valid() bool {
	switch c {
	case ChannelWeb, ChannelSFTP, ChannelFTP, ChannelFTPS, ChannelWebDAV:
		return true
	}
	return false
}

// ErrNotFound is returned by stores when a row does not exist.
var ErrNotFound = errors.New("authn: not found")

var b64 = base64.RawURLEncoding

// randomBytes returns n cryptographically random bytes.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("authn: crypto/rand failed: %v", err))
	}
	return b
}

// newID returns a random UUIDv4 string.
func newID() string {
	b := randomBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
