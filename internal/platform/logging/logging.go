// SPDX-License-Identifier: AGPL-3.0-only

// Package logging builds the process logger: slog JSON with redaction of
// secret-bearing attributes and known secret values.
package logging

import (
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
)

const redacted = "[REDACTED]"

var sensitiveKey = regexp.MustCompile(`(?i)(pass(word|wd)?|secret|token|cookie|authorization|api[_-]?key|private|signing|credential|session[_-]?key|csrf|signature)`)

// New returns a JSON logger writing to w. Any attribute whose key looks
// sensitive is replaced, and any literal occurrence of a value in secrets is
// scrubbed from messages and string attributes.
func New(w io.Writer, level slog.Level, secrets ...string) *slog.Logger {
	var known []string
	for _, s := range secrets {
		if len(s) >= 6 { // very short values would shred ordinary text
			known = append(known, s)
		}
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			return redact(a, known)
		},
	})
	return slog.New(h)
}

// ParseLevel maps a level name to slog.Level, defaulting to info.
func ParseLevel(s string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(strings.ToUpper(s))); err != nil {
		return slog.LevelInfo
	}
	return l
}

func redact(a slog.Attr, known []string) slog.Attr {
	if a.Value.Kind() == slog.KindGroup {
		return a // children are visited individually
	}
	if sensitiveKey.MatchString(a.Key) {
		return slog.String(a.Key, redacted)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, scrub(v.String(), known))
	case slog.KindAny:
		switch x := v.Any().(type) {
		case http.Header:
			return slog.Any(a.Key, redactHeader(x))
		case error:
			return slog.String(a.Key, scrub(x.Error(), known))
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

func scrub(s string, known []string) string {
	for _, k := range known {
		s = strings.ReplaceAll(s, k, redacted)
	}
	return s
}

func redactHeader(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, v := range h {
		if sensitiveKey.MatchString(k) {
			out[k] = []string{redacted}
			continue
		}
		out[k] = v
	}
	return out
}
