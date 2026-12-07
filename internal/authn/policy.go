// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

//go:embed data/common-passwords-10k.txt.gz
var commonGz []byte

var (
	commonOnce sync.Once
	commonSet  map[string]struct{}
)

func commonPasswords() map[string]struct{} {
	commonOnce.Do(func() {
		commonSet = make(map[string]struct{}, 10500)
		zr, err := gzip.NewReader(bytes.NewReader(commonGz))
		if err != nil {
			panic("authn: corrupt embedded common-password list: " + err.Error())
		}
		sc := bufio.NewScanner(zr)
		for sc.Scan() {
			if w := strings.ToLower(strings.TrimSpace(sc.Text())); w != "" {
				commonSet[w] = struct{}{}
			}
		}
	})
	return commonSet
}

// IsCommonPassword reports whether pw (case-insensitive, NFKC) is in the
// embedded top-10k list, optionally after stripping trailing digits/symbols
// ("password123!" is rejected because "password" is common).
func IsCommonPassword(pw string) bool {
	s := strings.ToLower(NormalizePassword(pw))
	set := commonPasswords()
	if _, ok := set[s]; ok {
		return true
	}
	t := strings.TrimRightFunc(s, func(r rune) bool { return unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) })
	if len(t) >= 4 && t != s {
		if _, ok := set[t]; ok {
			return true
		}
	}
	return false
}

// Violation is one failed policy rule.
type Violation struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Violation codes.
const (
	ViolationTooShort      = "too_short"
	ViolationTooLong       = "too_long"
	ViolationCommon        = "common"
	ViolationContainsUser  = "contains_username"
	ViolationContainsEmail = "contains_email"
	ViolationInvalidChars  = "invalid_characters"
)

// PolicyContext carries account data a password must not contain.
type PolicyContext struct {
	Username string
	Email    string
}

// Policy is the password policy (security.md §4.1): length >= 12, <= 128,
// no composition rules, any Unicode (NFKC), common-password list.
type Policy struct {
	MinLength int
	MaxLength int
}

// DefaultPolicy returns the documented policy.
func DefaultPolicy() Policy { return Policy{MinLength: 12, MaxLength: 128} }

// Validate returns all violations; an empty slice means acceptable. It never
// applies the bootstrap override.
func (p Policy) Validate(pw string, ctx PolicyContext) []Violation {
	var v []Violation
	if !utf8.ValidString(pw) || strings.ContainsRune(pw, 0) {
		return []Violation{{ViolationInvalidChars, "Only valid text characters"}}
	}
	n := NormalizePassword(pw)
	l := utf8.RuneCountInString(n)
	if l < p.MinLength {
		v = append(v, Violation{ViolationTooShort, "At least 12 characters"})
	}
	if l > p.MaxLength {
		v = append(v, Violation{ViolationTooLong, "At most 128 characters"})
	}
	if IsCommonPassword(n) {
		v = append(v, Violation{ViolationCommon, "Not a commonly used password"})
	}
	low := strings.ToLower(n)
	if u := strings.ToLower(NormalizePassword(strings.TrimSpace(ctx.Username))); len(u) >= 3 && strings.Contains(low, u) {
		v = append(v, Violation{ViolationContainsUser, "Doesn't contain your username"})
	}
	if e := emailLocal(ctx.Email); len(e) >= 3 && strings.Contains(low, e) {
		v = append(v, Violation{ViolationContainsEmail, "Doesn't contain your email address"})
	}
	return v
}

func emailLocal(email string) string {
	email = strings.TrimSpace(email)
	if i := strings.LastIndexByte(email, '@'); i > 0 {
		email = email[:i]
	}
	return strings.ToLower(NormalizePassword(email))
}

// EventWeakPasswordBootstrap is the audit event for the bootstrap override.
const EventWeakPasswordBootstrap = "security.weak_password_bootstrap"

// ErrOverrideRefused means the insecure bootstrap override is not permitted.
var ErrOverrideRefused = errors.New("authn: insecure bootstrap override refused")

// BootstrapRequest describes the facts the override is gated on. The caller
// must fill them from real state (config and DB), never from user input.
type BootstrapRequest struct {
	TLSMode           string // config.TLSMode; must be "http"
	AllowInsecureHTTP bool   // EASYFTP_ALLOW_INSECURE_HTTP=true
	UserKind          string // must be "admin" (the portal admin)
	// HasExistingPassword is true if the account already has a password hash.
	// Any later password change therefore cannot use the override.
	HasExistingPassword bool
	Username            string
	Email               string
}

func (b BootstrapRequest) eligible() error {
	switch {
	case b.TLSMode != "http":
		return ErrOverrideRefused
	case !b.AllowInsecureHTTP:
		return ErrOverrideRefused
	case b.UserKind != "admin":
		return ErrOverrideRefused
	case b.HasExistingPassword:
		return ErrOverrideRefused
	}
	return nil
}

// InsecureBootstrapOverride lets the initial portal-admin bootstrap use a
// password that fails the policy (owner request: admin/admin on a LAN test
// install). It is refused unless TLS mode is http, insecure HTTP was
// explicitly allowed, the account is the portal admin and has no password yet.
// It returns the audit event name when a weak password was actually accepted
// ("" when the password already satisfies policy). The password must still be
// non-empty and valid text. The use is logged; the caller must audit the event.
func (p Policy) InsecureBootstrapOverride(pw string, req BootstrapRequest) (event string, err error) {
	if err := req.eligible(); err != nil {
		return "", err
	}
	if pw == "" || !utf8.ValidString(pw) || strings.ContainsRune(pw, 0) || utf8.RuneCountInString(NormalizePassword(pw)) > p.MaxLength {
		return "", ErrOverrideRefused
	}
	if len(p.Validate(pw, PolicyContext{Username: req.Username, Email: req.Email})) == 0 {
		return "", nil
	}
	slog.Warn("weak password accepted for initial admin bootstrap (insecure http mode)",
		"event", EventWeakPasswordBootstrap, "username", req.Username)
	return EventWeakPasswordBootstrap, nil
}
