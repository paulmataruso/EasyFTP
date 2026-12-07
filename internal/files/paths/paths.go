// SPDX-License-Identifier: AGPL-3.0-only

// Package paths holds EasyFTP's name and path rules (storage.md section 3):
// NFC normalisation, forbidden characters, Windows-hostile names, length
// limits, canonical project-relative paths and the case-collision key.
//
// Normalisation is NFC, never NFKC: compatibility folding would turn
// lookalikes such as U+FF0E into "." and could manufacture a ".." segment.
package paths

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Limits (storage.md section 3.2).
const (
	MaxNameBytes = 255
	MaxPathBytes = 4096
	MaxDepth     = 64
)

// Rule names reported in NameError.Rule (the API's name_invalid detail).
const (
	RuleEmpty         = "empty"
	RuleUTF8          = "invalid_utf8"
	RuleNUL           = "nul"
	RuleControl       = "control_character"
	RuleSeparator     = "separator"
	RuleBidi          = "bidi_control"
	RuleDot           = "dot_segment"
	RuleTrailing      = "trailing_dot_or_space"
	RuleLeadingSpace  = "leading_space"
	RuleReserved      = "windows_reserved"
	RuleHostile       = "windows_hostile_character"
	RuleTooLong       = "too_long"
	RulePathTooLong   = "path_too_long"
	RuleTooDeep       = "too_deep"
	RuleNotAbsolute   = "not_absolute"
	RuleEmptySegment  = "empty_segment"
	RuleTraversal     = "traversal"
	RuleUnnormalised  = "not_nfc"
	RuleSegmentsLimit = "segments"
)

// ErrInvalid matches every *NameError with errors.Is.
var ErrInvalid = errors.New("invalid name or path")

// NameError reports the violated rule.
type NameError struct {
	Rule   string
	Detail string
}

func (e *NameError) Error() string {
	if e.Detail == "" {
		return "invalid name or path: " + e.Rule
	}
	return "invalid name or path: " + e.Rule + " (" + e.Detail + ")"
}
func (e *NameError) Is(target error) bool { return target == ErrInvalid }

func bad(rule, detail string) error { return &NameError{Rule: rule, Detail: detail} }

// NFC returns s in Unicode normalisation form C.
func NFC(s string) string { return norm.NFC.String(s) }

var fold = cases.Fold()

// FoldKey is the case-collision key of a name: NFC, then Unicode case folding,
// then NFC again (folding can denormalise).
func FoldKey(name string) string { return norm.NFC.String(fold.String(norm.NFC.String(name))) }

func isBidi(r rune) bool { return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) }

var reserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func isReserved(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.ToUpper(strings.TrimRight(base, " "))
	if reserved[base] {
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

// ValidateName checks one path segment and returns it in NFC. The NFC form is
// what is length-checked and stored.
func ValidateName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", bad(RuleUTF8, "")
	}
	n := NFC(name)
	if n == "" {
		return "", bad(RuleEmpty, "")
	}
	for _, r := range n {
		switch {
		case r == 0:
			return "", bad(RuleNUL, "")
		case r == '/' || r == '\\':
			return "", bad(RuleSeparator, "")
		case unicode.IsControl(r):
			return "", bad(RuleControl, fmt.Sprintf("U+%04X", r))
		case isBidi(r):
			return "", bad(RuleBidi, fmt.Sprintf("U+%04X", r))
		case strings.ContainsRune(`<>:"|?*`, r):
			return "", bad(RuleHostile, string(r))
		}
	}
	trimmed := strings.TrimSpace(n)
	if n == "." || n == ".." || trimmed == "." || trimmed == ".." {
		return "", bad(RuleDot, "")
	}
	if strings.HasSuffix(n, " ") || strings.HasSuffix(n, ".") {
		return "", bad(RuleTrailing, "")
	}
	if strings.HasPrefix(n, " ") {
		return "", bad(RuleLeadingSpace, "")
	}
	if isReserved(n) {
		return "", bad(RuleReserved, "")
	}
	if len(n) > MaxNameBytes {
		return "", bad(RuleTooLong, strconv.Itoa(len(n))+" bytes")
	}
	return n, nil
}

// Clean validates a project-relative path and returns the canonical form:
// leading "/", "/" separators, no trailing slash, every segment valid and in
// NFC. The root is "/". Absolute paths are expected to be project-relative
// ("/A/B"); relative input ("A/B") is accepted and rooted. Backslashes are
// rejected rather than converted.
func Clean(p string) (string, error) {
	if !utf8.ValidString(p) {
		return "", bad(RuleUTF8, "")
	}
	if strings.ContainsRune(p, 0) {
		return "", bad(RuleNUL, "")
	}
	if p == "" {
		return "", bad(RuleEmpty, "")
	}
	if strings.Contains(p, "//") {
		return "", bad(RuleEmptySegment, "")
	}
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "/", nil
	}
	if strings.HasSuffix(p, "/") {
		p = strings.TrimSuffix(p, "/")
	}
	segs := strings.Split(p, "/")
	if len(segs) > MaxDepth {
		return "", bad(RuleTooDeep, "")
	}
	out := make([]string, len(segs))
	for i, s := range segs {
		if s == ".." || s == "." {
			return "", bad(RuleTraversal, "")
		}
		v, err := ValidateName(s)
		if err != nil {
			return "", err
		}
		out[i] = v
	}
	res := "/" + strings.Join(out, "/")
	if len(res) > MaxPathBytes {
		return "", bad(RulePathTooLong, "")
	}
	return res, nil
}

// Join appends one validated segment to a canonical parent path.
func Join(parent, name string) string {
	if parent == "/" || parent == "" {
		return "/" + name
	}
	return parent + "/" + name
}

// Split returns the parent path and the last segment of a canonical path. The
// root splits into ("/", "").
func Split(p string) (parent, name string) {
	if p == "/" || p == "" {
		return "/", ""
	}
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return "/", p[1:]
	}
	return p[:i], p[i+1:]
}

// Segments returns the segments of a canonical path.
func Segments(p string) []string {
	if p == "/" || p == "" {
		return nil
	}
	return strings.Split(p[1:], "/")
}

// IsWithin reports whether p is dir or lies under dir (both canonical).
func IsWithin(p, dir string) bool {
	if dir == "/" {
		return true
	}
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// KeepBothName returns "name (n).ext" (n >= 1); the extension is the last
// dot-suffix of a non-hidden name. Used for upload conflicts.
func KeepBothName(name string, n int) string {
	return suffixName(name, " ("+strconv.Itoa(n)+")")
}

// RestoredName returns "name (restored).ext" for n == 0, else "name (restored n).ext".
func RestoredName(name string, n int) string {
	if n <= 1 {
		return suffixName(name, " (restored)")
	}
	return suffixName(name, " (restored "+strconv.Itoa(n)+")")
}

func suffixName(name, suffix string) string {
	ext := ""
	base := name
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base, ext = name[:i], name[i:]
	}
	out := base + suffix + ext
	// Keep within the byte limit by trimming the base on a rune boundary.
	for len(out) > MaxNameBytes && len(base) > 1 {
		_, sz := utf8.DecodeLastRuneInString(base)
		base = base[:len(base)-sz]
		out = base + suffix + ext
	}
	return out
}

// NameIssues returns the portability flags of an on-disk name (reconciler):
// "windows_reserved", "trailing_dot_or_space", "windows_hostile_character",
// "not_nfc" ... or "" when the name is fine. Unsafe names (control or bidi
// characters) are reported as "unsafe".
func NameIssues(name string) string {
	if !utf8.ValidString(name) {
		return "unsafe"
	}
	if NFC(name) != name {
		return RuleUnnormalised
	}
	_, err := ValidateName(name)
	var ne *NameError
	if errors.As(err, &ne) {
		switch ne.Rule {
		case RuleControl, RuleBidi, RuleNUL, RuleUTF8:
			return "unsafe"
		}
		return ne.Rule
	}
	return ""
}

// CleanRaw canonicalises the structure of a path that already exists on disk
// (SFTPGo hooks, the reconciler): leading "/", no empty, "." or ".." segments,
// no NUL, valid UTF-8, within the length limits. Unlike Clean it neither
// normalises to NFC nor applies the portability rules, because the index must
// hold the exact on-disk name; non-portable names are flagged instead
// (storage.md 3.2, reconciler row).
func CleanRaw(p string) (string, error) {
	if !utf8.ValidString(p) {
		return "", bad(RuleUTF8, "")
	}
	if strings.ContainsRune(p, 0) {
		return "", bad(RuleNUL, "")
	}
	p = "/" + strings.Trim(p, "/")
	if p == "/" {
		return "/", nil
	}
	segs := strings.Split(p[1:], "/")
	if len(segs) > MaxDepth {
		return "", bad(RuleTooDeep, "")
	}
	for _, s := range segs {
		switch {
		case s == "":
			return "", bad(RuleEmptySegment, "")
		case s == "." || s == "..":
			return "", bad(RuleTraversal, "")
		case len(s) > MaxNameBytes:
			return "", bad(RuleTooLong, "")
		}
	}
	if len(p) > MaxPathBytes {
		return "", bad(RulePathTooLong, "")
	}
	return p, nil
}
