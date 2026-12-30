// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	_ "embed"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// Great Vibes, SIL Open Font License 1.1 (fonts/OFL-GreatVibes.txt).
//
//go:embed fonts/GreatVibes-Regular.ttf
var scriptTTF []byte

type face struct {
	name string
	data []byte
	once sync.Once
	font *sfnt.Font
}

var (
	scriptFace  = &face{name: "script", data: scriptTTF}
	italicFace  = &face{name: "italic", data: goitalic.TTF}
	captionFace = &face{name: "caption", data: goregular.TTF}
)

// covers reports whether the face has a glyph for every rune of s.
func (f *face) covers(s string) bool {
	f.once.Do(func() { f.font, _ = sfnt.Parse(f.data) })
	if f.font == nil {
		return false
	}
	var buf sfnt.Buffer
	for _, r := range s {
		if g, err := f.font.GlyphIndex(&buf, r); err != nil || g == 0 {
			return false
		}
	}
	return true
}

// printable replaces runes the face lacks with "?".
func (f *face) printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		if f.covers(string(r)) {
			return r
		}
		return '?'
	}, s)
}

// typedFace is the font a typed name is written in: the script face, else the
// italic one (wider character coverage), else nil.
func typedFace(name string) *face {
	for _, f := range []*face{scriptFace, italicFace} {
		if f.covers(name) {
			return f
		}
	}
	return nil
}

// CanType reports whether a typed signature can be rendered for name. Other
// scripts need a drawn signature.
func CanType(name string) bool { return typedFace(name) != nil }
