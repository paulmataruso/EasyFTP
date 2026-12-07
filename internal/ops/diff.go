// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"fmt"
	"regexp"
	"strings"
)

var secretValue = regexp.MustCompile(`(?i)("[^"]*(?:password|secret|api_key|token)[^"]*"\s*:\s*)"[^"]*"`)

// secretHeader matches {"key": "X-...-Secret", "value": "..."} header pairs.
var secretHeader = regexp.MustCompile(`(?i)("key"\s*:\s*"[^"]*(?:password|secret|token)[^"]*"\s*,\s*"value"\s*:\s*)"[^"]*"`)

// Redact masks secret-looking JSON string values so a diff is safe to print.
func Redact(s string) string {
	s = secretHeader.ReplaceAllString(s, `${1}"<redacted>"`)
	return secretValue.ReplaceAllString(s, `${1}"<redacted>"`)
}

// Diff renders a compact line diff (changed lines only, with one line of
// context) between old and new, or "" when they are equal. Secret-looking
// values are redacted. It uses a longest-common-subsequence over lines.
func Diff(name, old, new string) string {
	if old == new {
		return ""
	}
	a := splitLines(Redact(old))
	b := splitLines(Redact(new))
	// LCS table.
	n, m := len(a), len(b)
	t := make([][]int, n+1)
	for i := range t {
		t[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	type op struct {
		c byte
		s string
	}
	var ops []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, op{' ', a[i]})
			i++
			j++
		case t[i+1][j] >= t[i][j+1]:
			ops = append(ops, op{'-', a[i]})
			i++
		default:
			ops = append(ops, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, op{'-', a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, op{'+', b[j]})
	}
	keep := make([]bool, len(ops))
	for k, o := range ops {
		if o.c != ' ' {
			for d := -1; d <= 1; d++ {
				if k+d >= 0 && k+d < len(ops) {
					keep[k+d] = true
				}
			}
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s (current)\n+++ %s (new)\n", name, name)
	skipped := false
	for k, o := range ops {
		if !keep[k] {
			skipped = true
			continue
		}
		if skipped {
			sb.WriteString("  ...\n")
			skipped = false
		}
		fmt.Fprintf(&sb, "%c %s\n", o.c, o.s)
	}
	return sb.String()
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
