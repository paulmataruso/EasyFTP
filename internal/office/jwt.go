// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// ErrToken is any invalid, forged or expired token.
var ErrToken = errors.New("office: invalid token")

// clockLeeway tolerates clock differences with the Document Server.
const clockLeeway = time.Minute

var b64 = base64.RawURLEncoding

var jwtHeader = b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

// SignJWT returns an HS256 JWT over claims with iat and exp added.
func SignJWT(secret []byte, claims map[string]any, now time.Time, ttl time.Duration) (string, error) {
	c := make(map[string]any, len(claims)+2)
	for k, v := range claims {
		c[k] = v
	}
	c["iat"], c["exp"] = now.Unix(), now.Add(ttl).Unix()
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	s := jwtHeader + "." + b64.EncodeToString(body)
	return s + "." + b64.EncodeToString(mac(secret, s)), nil
}

// VerifyJWT checks an HS256 JWT (no other algorithm is accepted) and its
// expiry, which it must carry, and returns the claims JSON.
func VerifyJWT(secret []byte, token string, now time.Time) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(secret) == 0 || len(parts) != 3 {
		return nil, ErrToken
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac(secret, parts[0]+"."+parts[1])) {
		return nil, ErrToken
	}
	var head struct {
		Alg string `json:"alg"`
	}
	hb, err := b64.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &head) != nil || head.Alg != "HS256" {
		return nil, ErrToken
	}
	body, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, ErrToken
	}
	var times struct {
		Exp int64 `json:"exp"`
		Nbf int64 `json:"nbf"`
	}
	if json.Unmarshal(body, &times) != nil {
		return nil, ErrToken
	}
	if times.Exp == 0 || now.After(time.Unix(times.Exp, 0).Add(clockLeeway)) {
		return nil, ErrToken
	}
	if times.Nbf != 0 && now.Add(clockLeeway).Before(time.Unix(times.Nbf, 0)) {
		return nil, ErrToken
	}
	return body, nil
}

func bearer(authorization string) string {
	if t, ok := strings.CutPrefix(authorization, "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

// VerifyDownload checks the Document Server's signature on a GET of one of our
// links: the signed url must have exactly the path of linkURL.
func VerifyDownload(secret []byte, authorization, linkURL string, now time.Time) error {
	body, err := VerifyJWT(secret, bearer(authorization), now)
	if err != nil {
		return err
	}
	var c struct {
		Payload struct {
			URL string `json:"url"`
		} `json:"payload"`
	}
	if json.Unmarshal(body, &c) != nil {
		return ErrToken
	}
	got, err := url.Parse(c.Payload.URL)
	if err != nil {
		return ErrToken
	}
	want, err := url.Parse(linkURL)
	if err != nil || got.Path != want.Path {
		return ErrToken
	}
	return nil
}
