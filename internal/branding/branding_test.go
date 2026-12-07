// SPDX-License-Identifier: AGPL-3.0-only

package branding

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"strings"
	"testing"
)

const svgHead = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 100">`

var maliciousSVG = map[string]string{
	"script":           svgHead + `<script>alert(1)</script><rect width="10" height="10"/></svg>`,
	"onload":           `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)" viewBox="0 0 10 10"><rect width="5" height="5" onclick="alert(2)"/></svg>`,
	"xlink javascript": svgHead + `<a xlink:href="javascript:alert(1)"><rect width="10" height="10"/></a><use xlink:href="javascript:alert(1)"/></svg>`,
	"use external":     svgHead + `<use href="https://evil.example/x.svg#a"/><use xlink:href="//evil.example/x.svg#a"/></svg>`,
	"foreignObject":    svgHead + `<foreignObject width="10" height="10"><body xmlns="http://www.w3.org/1999/xhtml"><script>alert(1)</script></body></foreignObject></svg>`,
	"billion laughs":   `<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY lol "lol"><!ENTITY lol2 "&lol;&lol;&lol;&lol;&lol;"><!ENTITY lol3 "&lol2;&lol2;&lol2;&lol2;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&lol3;</text></svg>`,
	"xxe":              `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><text>&xxe;</text></svg>`,
	"style url":        svgHead + `<style>rect{fill:url(https://evil.example/a)}</style><rect width="10" height="10" style="fill:url(https://evil.example/a);stroke:red"/></svg>`,
	"data uri":         svgHead + `<use href="data:image/svg+xml;base64,PHN2Zy8+"/><image href="data:text/html;base64,PHNjcmlwdD4="/></svg>`,
	"animate":          svgHead + `<a><animate attributeName="href" values="javascript:alert(1)"/></a><set attributeName="onload" to="alert(1)"/></svg>`,
	"prefixed script":  `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:script>alert(1)</svg:script></svg:svg>`,
	"pi":               `<?xml-stylesheet href="evil.css"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
}

func TestSanitizeSVGMalicious(t *testing.T) {
	bad := []string{"<script", "alert", "onload", "onclick", "javascript", "evil.example", "foreignObject", "ENTITY", "DOCTYPE",
		"etc/passwd", "<style", "<animate", "<set", "data:text", "<a ", "xml-stylesheet", "<body"}
	for name, src := range maliciousSVG {
		t.Run(name, func(t *testing.T) {
			res, err := SanitizeSVG([]byte(src))
			if err != nil {
				if !errors.Is(err, ErrRejected) {
					t.Fatalf("unexpected error type: %v", err)
				}
				return // rejected outright is fine
			}
			out := string(res.Data)
			for _, b := range bad {
				if strings.Contains(out, b) {
					t.Fatalf("output still contains %q:\n%s", b, out)
				}
			}
		})
	}
}

func TestSanitizeSVGDoctypeAndEntitiesRejected(t *testing.T) {
	for _, n := range []string{"billion laughs", "xxe"} {
		if _, err := SanitizeSVG([]byte(maliciousSVG[n])); !errors.Is(err, ErrRejected) {
			t.Fatalf("%s: %v", n, err)
		}
	}
	if _, err := SanitizeSVG([]byte(`<html/>`)); !errors.Is(err, ErrRejected) {
		t.Fatal("non-svg root accepted")
	}
	if _, err := SanitizeSVG(bytes.Repeat([]byte("a"), MaxSVGBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal("oversize accepted")
	}
	deep := strings.Repeat("<g>", 100) + strings.Repeat("</g>", 100)
	if _, err := SanitizeSVG([]byte(svgHead + deep + "</svg>")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("deep nesting accepted: %v", err)
	}
}

func TestSanitizeSVGKeepsSafeContentAndTrims(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="400" viewBox="0 0 400 400">
<defs><linearGradient id="g"><stop offset="0" stop-color="#f00"/></linearGradient></defs>
<rect x="100" y="150" width="200" height="100" fill="url(#g)" style="fill-opacity:.5;behavior:url(x)"/>
<circle cx="200" cy="200" r="20" fill="#00f"/></svg>`
	res, err := SanitizeSVG([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out := string(res.Data)
	for _, want := range []string{`fill="url(#g)"`, `viewBox="100 150 200 100"`, "linearGradient", "fill-opacity:.5"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "behavior") {
		t.Fatal("unsafe style property kept")
	}
	if !res.Trimmed || res.Width != 200 || res.Height != 100 {
		t.Fatalf("trim: %+v", res)
	}
}

func TestSanitizeSVGKeepsViewBoxWhenNotComputable(t *testing.T) {
	src := svgHead + `<g transform="translate(5 5)"><rect width="10" height="10"/></g></svg>`
	res, err := SanitizeSVG([]byte(src))
	if err != nil || res.Trimmed || !strings.Contains(string(res.Data), `viewBox="0 0 100 100"`) {
		t.Fatalf("%v %+v", err, res)
	}
	src = svgHead + `<path d="M10 10 H 60 V 40 L 10 40 Z"/></svg>`
	res, err = SanitizeSVG([]byte(src))
	if err != nil || !res.Trimmed || !strings.Contains(string(res.Data), `viewBox="10 10 50 30"`) {
		t.Fatalf("path: %v %s", err, res.Data)
	}
}

func canvas(w, h int, fill func(x, y int) color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, fill(x, y))
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestRasterTrimAndReencode(t *testing.T) {
	data := canvas(200, 200, func(x, y int) color.NRGBA {
		if x >= 80 && x < 120 && y >= 90 && y < 110 {
			return color.NRGBA{200, 0, 0, 255}
		}
		return color.NRGBA{}
	})
	img, err := DecodeRaster(data)
	if err != nil {
		t.Fatal(err)
	}
	out, trimmed, err := TrimAlpha(img)
	if err != nil || !trimmed || out.Bounds().Dx() != 40 || out.Bounds().Dy() != 20 {
		t.Fatalf("%v %v %v", err, trimmed, out.Bounds())
	}
	enc, err := Encode(out)
	if err != nil || !bytes.HasPrefix(enc, []byte("\x89PNG")) {
		t.Fatal("not png")
	}
	small := Fit(out, 20, 20)
	if small.Bounds().Dx() != 20 || small.Bounds().Dy() != 10 {
		t.Fatalf("fit %v", small.Bounds())
	}
	if Fit(out, 400, 400) != out {
		t.Fatal("must not upscale")
	}
	empty := canvas(30, 30, func(x, y int) color.NRGBA { return color.NRGBA{} })
	im2, _ := DecodeRaster(empty)
	if _, _, err := TrimAlpha(im2); !errors.Is(err, ErrRejected) {
		t.Fatalf("empty image: %v", err)
	}
}

func TestRasterLimitsAndWebP(t *testing.T) {
	if _, err := DecodeRaster([]byte("RIFF\x00\x00\x00\x00WEBPVP8 ")); !errors.Is(err, ErrRejected) && !errors.Is(err, ErrUnsupported) {
		t.Fatalf("truncated webp must fail: %v", err)
	}
	if _, err := DecodeRaster([]byte("GIF89a not an image")); !errors.Is(err, ErrUnsupported) {
		t.Fatal("garbage")
	}
	// A header claiming 20000x20000 must be refused before pixel allocation.
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 8, 8)))
	raw := b.Bytes()
	raw[16], raw[17], raw[18], raw[19] = 0, 0, 0x4e, 0x20 // width = 20000
	binary.BigEndian.PutUint32(raw[29:33], crc32.ChecksumIEEE(raw[12:29]))
	if _, err := DecodeRaster(raw); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("decode bomb: %v", err)
	}
	if _, err := DecodeRaster(bytes.Repeat([]byte{0}, MaxRasterBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal("oversize")
	}
}

func TestICOHeader(t *testing.T) {
	ico := ICO([]byte("png"), 32, 32)
	if ico[2] != 1 || ico[4] != 1 || ico[6] != 32 {
		t.Fatalf("%v", ico[:8])
	}
}

func TestDeriveMeetsContrastForAnyColour(t *testing.T) {
	colours := []string{"#2563EB", "#E8590C", "#1F5C3A", "#F2C200", "#FFFFFF", "#000000", "#FFFF00", "#00FFFF", "#7F7F7F", "#0A0A3A"}
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 300; i++ {
		colours = append(colours, "#"+strings.ToUpper(string([]byte{}))+hex6(r))
	}
	for _, c := range colours {
		d := Derive(c)
		for _, ck := range d.Checks {
			if !ck.Passes {
				t.Errorf("%s: %s fails (%.2f)", c, ck.Role, ck.Ratio)
			}
		}
		if Contrast(d.Dark.ActionBg, DarkCanvas) < 3 {
			t.Errorf("%s: dark button fill below 3:1", c)
		}
		for _, v := range []string{d.Light.ActionBg, d.Light.Link, d.Dark.ActionBg, d.Dark.Link, d.Light.SelectionBg} {
			if !ValidColor(v) {
				t.Errorf("%s: bad token %q", c, v)
			}
		}
	}
	if d := Derive("#2563EB"); d.Light.ActionBg != "#2563EB" || d.Light.ActionFg != "#FFFFFF" {
		t.Fatalf("default colour must be used as given: %+v", d.Light)
	}
	if d := Derive("#E8590C"); d.Light.ActionBg == "#E8590C" || len(d.Adjustments) == 0 {
		t.Fatalf("orange must be deepened: %+v", d)
	}
	if d := Derive("#F2C200"); d.Light.ActionFg == "#FFFFFF" {
		t.Fatalf("yellow must flip the label: %+v", d.Light)
	}
}

func hex6(r *rand.Rand) string {
	const h = "0123456789ABCDEF"
	b := make([]byte, 6)
	for i := range b {
		b[i] = h[r.Intn(16)]
	}
	return string(b)
}

func TestTrimBackgroundOpaque(t *testing.T) {
	data := canvas(100, 100, func(x, y int) color.NRGBA {
		if x >= 30 && x < 70 && y >= 40 && y < 60 {
			return color.NRGBA{10, 20, 30, 255}
		}
		return color.NRGBA{255, 255, 255, 255}
	})
	img, _ := DecodeRaster(data)
	out, trimmed, err := TrimBackground(img)
	if err != nil || !trimmed || out.Bounds().Dx() != 40 || out.Bounds().Dy() != 20 {
		t.Fatalf("%v %v %v", err, trimmed, out.Bounds())
	}
	// A photo-like image with differing corners is left alone.
	data = canvas(50, 50, func(x, y int) color.NRGBA { return color.NRGBA{uint8(x * 5), uint8(y * 5), 0, 255} })
	img, _ = DecodeRaster(data)
	if _, trimmed, _ := TrimBackground(img); trimmed {
		t.Fatal("trimmed a non-uniform background")
	}
}

func TestProcessLogoAndFavicon(t *testing.T) {
	logo := canvas(600, 600, func(x, y int) color.NRGBA {
		if x >= 100 && x < 500 && y >= 250 && y < 350 {
			return color.NRGBA{0, 90, 200, 255}
		}
		return color.NRGBA{}
	})
	p, err := Process("logo", logo)
	if err != nil || !p.Trimmed || len(p.Variants) != 3 || p.Variants[0].Width != 400 || p.Variants[0].Height != 100 {
		t.Fatalf("%v %+v", err, p)
	}
	if p.Variants[2].Name != "h64" || p.Variants[2].Height != 64 {
		t.Fatalf("h64: %+v", p.Variants[2])
	}
	fav := canvas(128, 128, func(x, y int) color.NRGBA { return color.NRGBA{200, 10, 10, 255} })
	p, err = Process("favicon", fav)
	if err != nil || len(p.Variants) != 3 || p.Variants[1].Name != "ico" || p.Variants[2].Width != 180 {
		t.Fatalf("%v %+v", err, p)
	}
	if _, err := Process("favicon", canvas(100, 80, func(x, y int) color.NRGBA { return color.NRGBA{1, 2, 3, 255} })); !errors.Is(err, ErrRejected) {
		t.Fatalf("non-square favicon: %v", err)
	}
	if _, err := Process("logo", []byte("%PDF-1.4")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("pdf: %v", err)
	}
	s, err := Process("logo", []byte(maliciousSVG["script"]))
	if err != nil || !s.Vector || bytes.Contains(s.Variants[0].Data, []byte("script")) {
		t.Fatalf("svg: %v", err)
	}
}
