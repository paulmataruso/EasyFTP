// SPDX-License-Identifier: AGPL-3.0-only

package branding

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Canvas colours the contrast rules are checked against (design/tokens.md).
const (
	LightCanvas = "#FFFFFF"
	DarkCanvas  = "#111418"
)

var hexRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// ValidColor reports whether s is #RRGGBB.
func ValidColor(s string) bool { return hexRe.MatchString(s) }

// Tokens is the derived colour set of one theme (all #RRGGBB).
type Tokens struct {
	ActionBg, ActionFg, ActionBgHover, Link, SelectionBg, SelectionFg, Border string
}

// Check is one contrast verification.
type Check struct {
	Role, Foreground, Background string
	Ratio                        float64
	Level                        string
	Passes                       bool
}

// Adjustment explains a change made to the entered colour.
type Adjustment struct{ Token, From, To, Message string }

// Derived is the full derivation result.
type Derived struct {
	Light, Dark Tokens
	Checks      []Check
	Adjustments []Adjustment
}

// ---- colour maths (sRGB, OKLab/OKLCH) ----

type rgb struct{ r, g, b float64 } // 0..1 sRGB

func parseHex(s string) rgb {
	var r, g, b int
	_, _ = fmt.Sscanf(strings.ToLower(s), "#%02x%02x%02x", &r, &g, &b)
	return rgb{float64(r) / 255, float64(g) / 255, float64(b) / 255}
}

func (c rgb) hex() string {
	f := func(v float64) int { return int(math.Round(math.Min(1, math.Max(0, v)) * 255)) }
	return fmt.Sprintf("#%02X%02X%02X", f(c.r), f(c.g), f(c.b))
}

func lin(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func delin(v float64) float64 {
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

func luminance(c rgb) float64 { return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b) }

// Contrast is the WCAG 2 contrast ratio of two #RRGGBB colours.
func Contrast(a, b string) float64 {
	la, lb := luminance(parseHex(a)), luminance(parseHex(b))
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

type lch struct{ l, c, h float64 }

func toLCH(c rgb) lch {
	r, g, b := lin(c.r), lin(c.g), lin(c.b)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	L := 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
	A := 1.9779984951*l - 2.4285922050*m + 0.4505937099*s
	B := 0.0259040371*l + 0.7827717662*m - 0.8086757660*s
	return lch{L, math.Hypot(A, B), math.Atan2(B, A)}
}

func fromLCH(x lch) (rgb, bool) {
	A, B := x.c*math.Cos(x.h), x.c*math.Sin(x.h)
	l := x.l + 0.3963377774*A + 0.2158037573*B
	m := x.l - 0.1055613458*A - 0.0638541728*B
	s := x.l - 0.0894841775*A - 1.2914855480*B
	l, m, s = l*l*l, m*m*m, s*s*s
	r := 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	b := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
	in := func(v float64) bool { return v >= -1e-4 && v <= 1+1e-4 }
	return rgb{delin(math.Min(1, math.Max(0, r))), delin(math.Min(1, math.Max(0, g))), delin(math.Min(1, math.Max(0, b)))},
		in(r) && in(g) && in(b)
}

// at returns the colour with lightness l and chroma at most c (hue h),
// reducing chroma until it fits the sRGB gamut.
func at(h, l, c float64) string {
	l = math.Min(1, math.Max(0, l))
	for ; c > 0; c -= 0.004 {
		if v, ok := fromLCH(lch{l, c, h}); ok {
			return v.hex()
		}
	}
	v, _ := fromLCH(lch{l, 0, h})
	return v.hex()
}

func lightness(hex string) float64 { return toLCH(parseHex(hex)).l }

// ---- derivation ----

const minRatio = 4.5

// foreground picks the label colour for a fill: white when it reaches 4.5:1,
// otherwise a near-black of the same hue.
func foreground(bg string, h float64) (string, bool) {
	if Contrast("#FFFFFF", bg) >= minRatio {
		return "#FFFFFF", true
	}
	for l := 0.25; l >= 0.05; l -= 0.01 {
		if f := at(h, l, 0.03); Contrast(f, bg) >= minRatio {
			return f, true
		}
	}
	return "#000000", Contrast("#000000", bg) >= minRatio
}

// Derive computes the light and dark token sets, the contrast checks and the
// adjustments for the entered colour (#RRGGBB). Hue is preserved; only
// lightness and chroma move.
func Derive(color string) Derived {
	color = strings.ToUpper(color)
	in := toLCH(parseHex(color))
	h := in.h
	d := Derived{}

	// --- light ---
	bg := color
	fg, ok := foreground(bg, h)
	if !ok || (Contrast("#FFFFFF", bg) < minRatio && in.l < 0.70) {
		// Not light enough for dark text and too light for white: deepen.
		for l := in.l; l > 0.05; l -= 0.01 {
			bg = at(h, l, in.c)
			if Contrast("#FFFFFF", bg) >= minRatio {
				fg = "#FFFFFF"
				break
			}
		}
	}
	if bg != color {
		d.Adjustments = append(d.Adjustments, Adjustment{"action_bg", color, bg, "Your colour is too light for white text, so buttons use a deeper shade."})
	} else if fg != "#FFFFFF" {
		d.Adjustments = append(d.Adjustments, Adjustment{"action_fg", "#FFFFFF", fg, "Your colour is light, so button text is dark instead of white."})
	}
	step := 0.06
	if fg != "#FFFFFF" {
		step = 0.04
	}
	hover := at(h, lightness(bg)-step, in.c)
	if Contrast(fg, hover) < minRatio {
		hover = bg
	}
	subtleL := at(h, 0.965, 0.03)
	link := bg
	for l := lightness(bg); l > 0.05; l -= 0.01 {
		link = at(h, l, in.c)
		if Contrast(link, LightCanvas) >= minRatio+0.2 && Contrast(link, subtleL) >= minRatio+0.1 {
			break
		}
	}
	if link != color {
		d.Adjustments = append(d.Adjustments, Adjustment{"link", color, link, "Links and brand-coloured text use a deeper shade so they stay readable on white."})
	}
	selFg := "#0B1220"
	d.Light = Tokens{ActionBg: bg, ActionFg: fg, ActionBgHover: hover, Link: link, SelectionBg: subtleL, SelectionFg: selFg, Border: at(h, 0.78, 0.12)}

	// --- dark ---
	dbg := color
	dfg, _ := foreground(dbg, h)
	for l := lightness(dbg); l < 0.95; l += 0.01 {
		dbg = at(h, l, in.c)
		dfg, _ = foreground(dbg, h)
		if Contrast(dbg, DarkCanvas) >= 3 && Contrast(dfg, dbg) >= minRatio {
			break
		}
	}
	if Contrast(dfg, dbg) < minRatio || Contrast(dbg, DarkCanvas) < 3 { // very dark colour: lighten from the top
		for l := 0.5; l < 0.95; l += 0.01 {
			dbg = at(h, l, in.c)
			dfg, _ = foreground(dbg, h)
			if Contrast(dbg, DarkCanvas) >= 3 && Contrast(dfg, dbg) >= minRatio {
				break
			}
		}
	}
	if dbg != color {
		d.Adjustments = append(d.Adjustments, Adjustment{"action_bg_dark", color, dbg, "Your colour is too dark against the dark theme, so buttons use a lighter shade there."})
	}
	dhover := at(h, lightness(dbg)-0.05, in.c)
	if Contrast(dfg, dhover) < minRatio || Contrast(dhover, DarkCanvas) < 3 {
		dhover = dbg
	}
	dsub := at(h, 0.27, 0.06)
	dlink := dbg
	for l := lightness(dbg); l < 0.99; l += 0.01 {
		dlink = at(h, l, in.c)
		if Contrast(dlink, DarkCanvas) >= minRatio+0.2 && Contrast(dlink, dsub) >= minRatio+0.1 {
			break
		}
	}
	d.Dark = Tokens{ActionBg: dbg, ActionFg: dfg, ActionBgHover: dhover, Link: dlink, SelectionBg: dsub, SelectionFg: "#F3F4F6", Border: at(h, 0.45, 0.12)}

	add := func(role, fg, bg string) {
		r := Contrast(fg, bg)
		lvl := "fail"
		switch {
		case r >= 7:
			lvl = "AAA"
		case r >= minRatio:
			lvl = "AA"
		}
		d.Checks = append(d.Checks, Check{role, fg, bg, math.Round(r*100) / 100, lvl, lvl != "fail"})
	}
	add("button label (light)", d.Light.ActionFg, d.Light.ActionBg)
	add("link on canvas (light)", d.Light.Link, LightCanvas)
	add("selection text (light)", d.Light.SelectionFg, d.Light.SelectionBg)
	add("button label (dark)", d.Dark.ActionFg, d.Dark.ActionBg)
	add("link on canvas (dark)", d.Dark.Link, DarkCanvas)
	add("selection text (dark)", d.Dark.SelectionFg, d.Dark.SelectionBg)
	return d
}
