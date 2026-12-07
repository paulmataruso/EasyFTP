// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Redacted is the replacement for any value dropped by redaction.
const Redacted = "[REDACTED]"

// ChangedMask is the settings-diff mask for secret-typed fields
// (audit-system.md section 9). It is the only non-boolean value that survives
// under a deny-listed key, together with "changed".
const ChangedMask = "••••(changed)"

// substrings of the compacted (lower-case, alphanumeric-only) key that mark it
// as secret. Deliberately over-inclusive: dropping a harmless value is cheaper
// than storing a secret.
var denySubstrings = []string{
	"password", "passwd", "passphrase", "secret", "token", "cookie", "authorization",
	"credential", "apikey", "privatekey", "accesskey", "secretkey", "sshkey", "signingkey",
	"encryptionkey", "bearer", "csrf", "jwt", "recoverycode", "backupcode", "xauth",
}

// whole words (camelCase / snake_case split) that mark a key as secret; used
// for short words that would over-match as substrings ("otp" in "footprint").
var denyWords = map[string]bool{"pwd": true, "pass": true, "otp": true, "totp": true, "pin": true, "hmac": true}

// session keys are secret unless they are plainly identifiers: session_ref is a
// session *ID*, never a token (section 2).
var sessionAllowed = map[string]bool{"sessionid": true, "sessionref": true, "sessions": true, "sessionduration": true, "sessioncount": true}

func splitWords(k string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range k {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return words
}

// IsSecretKey reports whether a key name is on the deny-list.
func IsSecretKey(k string) bool {
	var compact strings.Builder
	for _, r := range strings.ToLower(k) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			compact.WriteRune(r)
		}
	}
	c := compact.String()
	for _, s := range denySubstrings {
		if strings.Contains(c, s) {
			return true
		}
	}
	if strings.Contains(c, "session") && !sessionAllowed[c] {
		return true
	}
	for _, w := range splitWords(k) {
		if denyWords[w] {
			return true
		}
	}
	return false
}

var (
	rePEM = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)
	// header-style lines: the whole remainder of the line is secret.
	reHeader = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|(?:set-)?cookie|x-api-key|x-auth-token)("?\s*[=:]\s*)[^\r\n]*`)
	reKV     = regexp.MustCompile(`(?i)\b([a-z0-9_.\-]*(?:password|passwd|passphrase|secret|token|api[_\-]?key|credential|private[_\-]?key|access[_\-]?key|session[_\-]?(?:id|key|token)|csrf)[a-z0-9_.\-]*|pwd)("?\s*[=:]\s*)(\[REDACTED\]|"[^"]*"|'[^']*'|[^\s,;&"']+)`)
	reBearer = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=\-]{6,}`)
	reJWT    = regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]*`)
	reURLPw  = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://)[^/\s:@]*:[^/\s@]+@`)
	reTokens = regexp.MustCompile(`\b(?:(?:AKIA|ASIA)[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abprs]-[A-Za-z0-9\-]{10,}|sk-[A-Za-z0-9_\-]{20,}|glpat-[A-Za-z0-9_\-]{20,})`)
)

// RedactString scrubs secret patterns from free text: PEM private key blocks,
// Authorization/Cookie header lines, key=value pairs whose key is secret, bearer
// tokens, JWTs, URL userinfo passwords and well-known API token formats.
//
// Known limitation: an unquoted secret value that itself contains spaces or
// "&,;" is only redacted up to the first such character. Callers should not
// put secrets in free text at all; this is the safety net.
func RedactString(s string) string {
	if s == "" {
		return s
	}
	s = rePEM.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	s = reHeader.ReplaceAllString(s, "${1}${2}"+Redacted)
	s = reKV.ReplaceAllString(s, "${1}${2}"+Redacted)
	s = reBearer.ReplaceAllString(s, "${1} "+Redacted)
	s = reJWT.ReplaceAllString(s, Redacted)
	s = reURLPw.ReplaceAllString(s, "${1}"+Redacted+"@")
	s = reTokens.ReplaceAllString(s, Redacted)
	return s
}

func keepUnderSecretKey(v any) bool {
	switch x := v.(type) {
	case nil, bool:
		return true
	case string:
		return x == "changed" || x == ChangedMask
	}
	return false
}

// normalize deep-copies v into plain JSON types (map[string]any, []any,
// string, bool, nil, json.Number).
func normalize(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("audit: details not JSON-serialisable: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// RedactValue returns a deep, redacted copy of any JSON-like value.
func RedactValue(v any) (any, error) {
	n, err := normalize(v)
	if err != nil {
		return nil, err
	}
	return redactNode(n, 0), nil
}

// RedactMap redacts a details map (metadata, previous_value, new_value). A nil
// map stays nil. The input is never modified.
func RedactMap(m map[string]any) (map[string]any, error) {
	if m == nil {
		return nil, nil
	}
	v, err := RedactValue(m)
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func redactNode(n any, depth int) any {
	if depth > maxDepth {
		return Redacted
	}
	switch x := n.(type) {
	case string:
		return RedactString(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redactNode(e, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys) // deterministic collision handling
		for _, k := range keys {
			v := x[k]
			nk := k
			if RedactString(k) != k {
				nk = Redacted // the key itself carried a secret
			}
			var nv any
			if IsSecretKey(k) && !keepUnderSecretKey(v) {
				nv = Redacted
			} else {
				nv = redactNode(v, depth+1)
			}
			// keep keys unique if several collapse onto the same name
			base := nk
			for i := 2; ; i++ {
				if _, taken := out[nk]; !taken {
					break
				}
				nk = base + "#" + strconv.Itoa(i)
			}
			out[nk] = nv
		}
		return out
	}
	return n // bool, nil, json.Number
}
