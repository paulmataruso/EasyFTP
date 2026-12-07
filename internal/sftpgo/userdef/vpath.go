// SPDX-License-Identifier: AGPL-3.0-only

package userdef

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSegmentBytes = 120

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeSegment maps a display name to a cross-OS-safe path segment
// (file-transfer.md 4.2): the characters / \ : * ? " < > | and control
// characters become "-", leading and trailing dots/spaces are trimmed,
// Windows reserved names get "_" appended, and the result is at most 120
// bytes. An empty result becomes "Project". Unicode NFC normalisation is not
// applied (standard library only); callers should pass NFC names.
func SanitizeSegment(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r), unicode.IsControl(r), r == utf8.RuneError:
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	s := trimSeg(b.String())
	if s == "" {
		return "Project"
	}
	s = truncateBytes(s, maxSegmentBytes-1) // leave room for a "_" suffix
	s = trimSeg(s)
	if s == "" {
		return "Project"
	}
	stem := s
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if windowsReserved[strings.ToUpper(strings.TrimRight(stem, " "))] {
		s += "_"
	}
	return s
}

func trimSeg(s string) string { return strings.Trim(s, ". \t") }

func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// withSuffix appends " (suffix)" keeping the segment within the byte limit.
func withSuffix(base, suffix string) string {
	add := " (" + suffix + ")"
	return trimSeg(truncateBytes(base, maxSegmentBytes-len(add))) + add
}

func shortID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 8 {
		id = id[:8]
	}
	return id
}

// assignVirtualPaths returns one unique virtual path per project, in input
// order. Case-insensitive collisions are resolved deterministically and
// independent of input order: every member of a colliding set gets its
// project code appended, then (if still colliding) its short id, then a
// numeric counter assigned in (name, id) order.
func assignVirtualPaths(projs []Project) []string {
	type cand struct {
		idx         int
		group, name string
	}
	cs := make([]cand, len(projs))
	for i, p := range projs {
		c := cand{idx: i, name: SanitizeSegment(p.Name)}
		if p.Group != "" {
			c.group = SanitizeSegment(p.Group)
		}
		cs[i] = c
	}
	full := func(c cand) string {
		if c.group != "" {
			return "/" + c.group + "/" + c.name
		}
		return "/" + c.name
	}
	// Group names occupy top-level slots, so an ungrouped project must not
	// share a (case-insensitive) name with a group.
	groups := map[string]bool{}
	for _, c := range cs {
		if c.group != "" {
			groups[strings.ToLower(c.group)] = true
		}
	}
	collides := func() map[string][]int {
		m := map[string][]int{}
		for _, c := range cs {
			k := strings.ToLower(full(c))
			m[k] = append(m[k], c.idx)
		}
		for _, c := range cs {
			if c.group == "" && groups[strings.ToLower(c.name)] {
				k := strings.ToLower(full(c))
				m[k] = append(m[k], -1) // force "collision"
			}
		}
		return m
	}
	apply := func(suffix func(p Project) string) bool {
		changed := false
		for _, ids := range collides() {
			if len(ids) < 2 {
				continue
			}
			for _, i := range ids {
				if i < 0 {
					continue
				}
				if s := suffix(projs[i]); s != "" {
					cs[i].name = withSuffix(cs[i].name, s)
					changed = true
				}
			}
		}
		return changed
	}
	apply(func(p Project) string {
		if p.Code == "" {
			return ""
		}
		return SanitizeSegment(p.Code)
	})
	apply(func(p Project) string { return shortID(p.ID) })

	// Final guarantee: numeric counters in deterministic (name, id) order.
	order := make([]int, len(cs))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ia, ib := order[a], order[b]
		fa, fb := strings.ToLower(full(cs[ia])), strings.ToLower(full(cs[ib]))
		if fa != fb {
			return fa < fb
		}
		if projs[ia].ID != projs[ib].ID {
			return projs[ia].ID < projs[ib].ID
		}
		return projs[ia].StorageKey < projs[ib].StorageKey
	})
	taken := map[string]bool{}
	for g := range groups {
		taken["/"+g] = true
	}
	out := make([]string, len(cs))
	for _, i := range order {
		base := cs[i].name
		n := 1
		for {
			c := cs[i]
			if n > 1 {
				c.name = withSuffix(base, itoa(n))
			}
			p := full(c)
			k := strings.ToLower(p)
			if !taken[k] {
				taken[k] = true
				out[i] = p
				break
			}
			n++
		}
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
