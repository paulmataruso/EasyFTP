// SPDX-License-Identifier: AGPL-3.0-only

// Package audit is the pure (no database, no I/O) integrity core of the
// EasyFTP tamper-evident audit log: event catalogue, redaction, RFC 8785
// canonicalisation, hash chain, Ed25519 checkpoints, verification and the
// offline export format. See docs/architecture/audit-system.md.
package audit

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxSafeInteger is the largest integer magnitude accepted in strict mode
// (2^53-1). Larger integers cannot be represented exactly by an ES6 number,
// so RFC 8785 would silently round them; we reject them instead.
const MaxSafeInteger = 1<<53 - 1

const maxDepth = 64

// ErrCanonical wraps every canonicalisation failure.
var ErrCanonical = errors.New("audit: canonicalisation failed")

// Canonicalize returns the RFC 8785 (JCS) form of the JSON document in, in
// STRICT mode, which is what the audit log hashes. Strict mode is a subset of
// RFC 8785 chosen so that writer, verifier and PostgreSQL jsonb always agree:
//
//   - numbers must be integers written as -?(0|[1-9][0-9]*) with |n| <= 2^53-1
//     (no fractions, no exponents, no "-0"): audit-system.md section 5.2
//     forbids floats in audit payloads;
//   - strings must be valid UTF-8 without U+0000 (PostgreSQL text/jsonb cannot
//     store NUL) and without lone surrogates;
//   - duplicate object keys are rejected.
//
// Every output of strict mode is also valid RFC 8785 output.
func Canonicalize(in []byte) ([]byte, error) { return canonicalize(in, true) }

// CanonicalizeGeneral implements full RFC 8785 including ES6 number
// serialisation (used for the RFC test vectors and available for tooling).
// The audit log itself must use Canonicalize.
func CanonicalizeGeneral(in []byte) ([]byte, error) { return canonicalize(in, false) }

func canonicalize(in []byte, strict bool) ([]byte, error) {
	if !utf8.Valid(in) {
		return nil, fmt.Errorf("%w: input is not valid UTF-8", ErrCanonical)
	}
	p := &jparser{b: in, strict: strict}
	p.ws()
	v, err := p.value(0)
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.i != len(p.b) {
		return nil, p.errf("trailing data")
	}
	out := make([]byte, 0, len(in))
	return writeCanon(out, v), nil
}

type jnum string // already-canonical number text
type jobj []jmember
type jmember struct {
	key string
	val any
}

type jparser struct {
	b      []byte
	i      int
	strict bool
}

func (p *jparser) errf(f string, a ...any) error {
	return fmt.Errorf("%w: %s at offset %d", ErrCanonical, fmt.Sprintf(f, a...), p.i)
}

func (p *jparser) ws() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *jparser) value(depth int) (any, error) {
	if depth > maxDepth {
		return nil, p.errf("nesting deeper than %d", maxDepth)
	}
	if p.i >= len(p.b) {
		return nil, p.errf("unexpected end of input")
	}
	switch c := p.b[p.i]; {
	case c == '{':
		return p.object(depth)
	case c == '[':
		return p.array(depth)
	case c == '"':
		return p.str()
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	case c == 't':
		return p.lit("true", true)
	case c == 'f':
		return p.lit("false", false)
	case c == 'n':
		return p.lit("null", nil)
	default:
		return nil, p.errf("unexpected character %q", c)
	}
}

func (p *jparser) lit(s string, v any) (any, error) {
	if !strings.HasPrefix(string(p.b[p.i:min(len(p.b), p.i+len(s))]), s) {
		return nil, p.errf("invalid literal")
	}
	p.i += len(s)
	return v, nil
}

func (p *jparser) array(depth int) (any, error) {
	p.i++
	arr := []any{}
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == ']' {
		p.i++
		return arr, nil
	}
	for {
		p.ws()
		v, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		arr = append(arr, v)
		p.ws()
		if p.i >= len(p.b) {
			return nil, p.errf("unterminated array")
		}
		switch p.b[p.i] {
		case ',':
			p.i++
		case ']':
			p.i++
			return arr, nil
		default:
			return nil, p.errf("expected , or ]")
		}
	}
}

func (p *jparser) object(depth int) (any, error) {
	p.i++
	obj := jobj{}
	seen := map[string]struct{}{}
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == '}' {
		p.i++
		return obj, nil
	}
	for {
		p.ws()
		if p.i >= len(p.b) || p.b[p.i] != '"' {
			return nil, p.errf("expected object key")
		}
		k, err := p.str()
		if err != nil {
			return nil, err
		}
		key := k.(string)
		if _, dup := seen[key]; dup {
			return nil, p.errf("duplicate key %q", key)
		}
		seen[key] = struct{}{}
		p.ws()
		if p.i >= len(p.b) || p.b[p.i] != ':' {
			return nil, p.errf("expected :")
		}
		p.i++
		p.ws()
		v, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		obj = append(obj, jmember{key, v})
		p.ws()
		if p.i >= len(p.b) {
			return nil, p.errf("unterminated object")
		}
		switch p.b[p.i] {
		case ',':
			p.i++
		case '}':
			p.i++
			return obj, nil
		default:
			return nil, p.errf("expected , or }")
		}
	}
}

func hex4(b []byte) (rune, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var r rune
	for _, c := range b[:4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			r |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	return r, true
}

func (p *jparser) str() (any, error) {
	p.i++ // opening quote
	var sb strings.Builder
	for {
		if p.i >= len(p.b) {
			return nil, p.errf("unterminated string")
		}
		c := p.b[p.i]
		switch {
		case c == '"':
			p.i++
			return sb.String(), nil
		case c < 0x20:
			return nil, p.errf("unescaped control character")
		case c == '\\':
			p.i++
			if p.i >= len(p.b) {
				return nil, p.errf("bad escape")
			}
			e := p.b[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				sb.WriteByte(e)
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				r, ok := hex4(p.b[p.i:])
				if !ok {
					return nil, p.errf("bad \\u escape")
				}
				p.i += 4
				if utf16.IsSurrogate(r) {
					if r >= 0xDC00 || p.i+6 > len(p.b) || p.b[p.i] != '\\' || p.b[p.i+1] != 'u' {
						return nil, p.errf("lone surrogate")
					}
					r2, ok := hex4(p.b[p.i+2:])
					if !ok || r2 < 0xDC00 || r2 > 0xDFFF {
						return nil, p.errf("lone surrogate")
					}
					p.i += 6
					r = utf16.DecodeRune(r, r2)
				}
				if r == 0 && p.strict {
					return nil, p.errf("U+0000 not allowed")
				}
				sb.WriteRune(r)
			default:
				return nil, p.errf("bad escape \\%c", e)
			}
		default:
			if c == 0 && p.strict {
				return nil, p.errf("NUL not allowed")
			}
			sb.WriteByte(c)
			p.i++
		}
	}
}

func (p *jparser) number() (any, error) {
	start := p.i
	if p.b[p.i] == '-' {
		p.i++
	}
	switch {
	case p.i < len(p.b) && p.b[p.i] == '0':
		p.i++
	case p.i < len(p.b) && p.b[p.i] >= '1' && p.b[p.i] <= '9':
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
		}
	default:
		return nil, p.errf("invalid number")
	}
	isInt := true
	if p.i < len(p.b) && p.b[p.i] == '.' {
		isInt = false
		p.i++
		n := 0
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
			n++
		}
		if n == 0 {
			return nil, p.errf("invalid number")
		}
	}
	if p.i < len(p.b) && (p.b[p.i] == 'e' || p.b[p.i] == 'E') {
		isInt = false
		p.i++
		if p.i < len(p.b) && (p.b[p.i] == '+' || p.b[p.i] == '-') {
			p.i++
		}
		n := 0
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
			n++
		}
		if n == 0 {
			return nil, p.errf("invalid number")
		}
	}
	text := string(p.b[start:p.i])
	if p.strict {
		if !isInt {
			return nil, p.errf("non-integer number %q not allowed in audit payloads", text)
		}
		if text == "-0" {
			return nil, p.errf("negative zero not allowed")
		}
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n > MaxSafeInteger || n < -MaxSafeInteger {
			return nil, p.errf("integer %q outside +-(2^53-1)", text)
		}
		return jnum(strconv.FormatInt(n, 10)), nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, p.errf("number %q not representable as IEEE 754 double", text)
	}
	return jnum(FormatES6Number(f)), nil
}

// FormatES6Number formats f exactly like ECMAScript Number::toString (RFC 8785
// section 3.2.2.3). NaN and infinities must be rejected by the caller.
func FormatES6Number(f float64) string {
	if f == 0 {
		return "0" // also covers -0
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	s := strconv.FormatFloat(f, 'e', -1, 64) // d.ddddde+XX
	mant, expStr, _ := strings.Cut(s, "e")
	exp, _ := strconv.Atoi(expStr)
	digits := strings.Replace(mant, ".", "", 1)
	k := len(digits)
	n := exp + 1
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	e := n - 1
	es := "+"
	if e < 0 {
		es = "-"
		e = -e
	}
	if k == 1 {
		return sign + digits + "e" + es + strconv.Itoa(e)
	}
	return sign + digits[:1] + "." + digits[1:] + "e" + es + strconv.Itoa(e)
}

func utf16Key(s string) []uint16 { return utf16.Encode([]rune(s)) }

func lessUTF16(a, b []uint16) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func writeCanon(out []byte, v any) []byte {
	switch x := v.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		if x {
			return append(out, "true"...)
		}
		return append(out, "false"...)
	case jnum:
		return append(out, x...)
	case string:
		return writeCanonString(out, x)
	case []any:
		out = append(out, '[')
		for i, e := range x {
			if i > 0 {
				out = append(out, ',')
			}
			out = writeCanon(out, e)
		}
		return append(out, ']')
	case jobj:
		type kv struct {
			k []uint16
			m jmember
		}
		items := make([]kv, len(x))
		for i, m := range x {
			items[i] = kv{utf16Key(m.key), m}
		}
		sort.Slice(items, func(i, j int) bool { return lessUTF16(items[i].k, items[j].k) })
		out = append(out, '{')
		for i, it := range items {
			if i > 0 {
				out = append(out, ',')
			}
			out = writeCanonString(out, it.m.key)
			out = append(out, ':')
			out = writeCanon(out, it.m.val)
		}
		return append(out, '}')
	}
	panic("audit: unreachable canonical type")
}

const hexDigits = "0123456789abcdef"

func writeCanonString(out []byte, s string) []byte {
	out = append(out, '"')
	for _, r := range s {
		switch {
		case r == '"':
			out = append(out, '\\', '"')
		case r == '\\':
			out = append(out, '\\', '\\')
		case r == '\b':
			out = append(out, '\\', 'b')
		case r == '\f':
			out = append(out, '\\', 'f')
		case r == '\n':
			out = append(out, '\\', 'n')
		case r == '\r':
			out = append(out, '\\', 'r')
		case r == '\t':
			out = append(out, '\\', 't')
		case r < 0x20:
			out = append(out, '\\', 'u', '0', '0', hexDigits[r>>4], hexDigits[r&0xf])
		default:
			out = utf8.AppendRune(out, r)
		}
	}
	return append(out, '"')
}
