// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"net/http"
	"time"
)

// Cookie names (security.md §4.2, §4.14).
const (
	CookieNameHTTPS = "__Host-ef_session"
	CookieNameHTTP  = "ef_session"
)

// CookieConfig builds session cookies. Secure is false only in http TLS mode.
type CookieConfig struct {
	Secure   bool
	SameSite http.SameSite // default Lax
}

// CookiesForTLSMode derives the config from EASYFTP_TLS_MODE: only "http" is
// cleartext; acme, selfsigned and external are served over HTTPS.
func CookiesForTLSMode(mode string) CookieConfig {
	return CookieConfig{Secure: mode != "http", SameSite: http.SameSiteLaxMode}
}

// Name is the cookie name for this mode: the __Host- prefix requires Secure,
// so it is used only over HTTPS.
func (c CookieConfig) Name() string {
	if c.Secure {
		return CookieNameHTTPS
	}
	return CookieNameHTTP
}

func (c CookieConfig) sameSite() http.SameSite {
	if c.SameSite == 0 {
		return http.SameSiteLaxMode
	}
	return c.SameSite
}

// New builds the session cookie: HttpOnly, Path=/, no Domain (required by
// __Host-), expiring with the session's absolute expiry.
func (c CookieConfig) New(token string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name: c.Name(), Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: c.Secure, SameSite: c.sameSite(),
	}
}

// Clear builds a cookie that deletes the session cookie.
func (c CookieConfig) Clear() *http.Cookie {
	return &http.Cookie{
		Name: c.Name(), Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0),
		HttpOnly: true, Secure: c.Secure, SameSite: c.sameSite(),
	}
}

// Token reads the session token from a request ("" if absent).
func (c CookieConfig) Token(r *http.Request) string {
	ck, err := r.Cookie(c.Name())
	if err != nil {
		return ""
	}
	return ck.Value
}
