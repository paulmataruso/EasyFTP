// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// NormalizePath canonicalises a project-relative path to "/A/B" form ("/" is
// the root). It collapses repeated slashes and "." segments, drops a trailing
// slash, and rejects "..", NUL, backslashes, control characters and invalid
// UTF-8. This is not the I2 filesystem validator (which lives with storage);
// it only guarantees authz compares canonical paths.
func NormalizePath(p string) (string, error) {
	if !utf8.ValidString(p) {
		return "", ErrInvalidPath
	}
	for _, r := range p {
		if r == '\\' || unicode.IsControl(r) {
			return "", ErrInvalidPath
		}
	}
	var segs []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
		case "..":
			return "", ErrInvalidPath
		default:
			segs = append(segs, s)
		}
	}
	return "/" + strings.Join(segs, "/"), nil
}

func pathSegments(p string) []string {
	if p == "/" {
		return nil
	}
	return strings.Split(p[1:], "/")
}

// hasPathPrefix reports whether rule is a segment-wise prefix of path. Both
// must be normalised. Matching is case-insensitive per segment so that a rule
// on "/Contract Documents" also covers "/contract documents" (case-folding
// clients such as Windows or macOS; the narrowing direction is the safe one).
func hasPathPrefix(rule, path string) bool {
	r, p := pathSegments(rule), pathSegments(path)
	if len(r) > len(p) {
		return false
	}
	for i := range r {
		if !strings.EqualFold(r[i], p[i]) {
			return false
		}
	}
	return true
}
