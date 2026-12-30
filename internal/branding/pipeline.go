// SPDX-License-Identifier: AGPL-3.0-only

package branding

import (
	"bytes"
	"crypto/sha256"
)

// Variant is one stored rendition of an uploaded image.
type Variant struct {
	Name          string // original, w480, h64, ico, apple-touch
	Mime          string
	Data          []byte
	Width, Height int
}

// Processed is the result of the upload pipeline.
type Processed struct {
	Variants []Variant
	SHA256   []byte // of the sanitised original; shared by all variants
	Vector   bool
	Trimmed  bool
}

// Process runs the upload pipeline for kind (logo, logo_dark, wordmark, wordmark_dark, favicon): sniff
// the real type from the bytes (never the client's header), sanitise SVG or
// decode and re-encode raster images (PNG, JPEG, WebP), trim empty margins and
// derive the variants. Anything else is ErrUnsupported.
func Process(kind string, data []byte) (*Processed, error) {
	if looksLikeSVG(data) {
		res, err := SanitizeSVG(data)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(res.Data)
		return &Processed{Vector: true, Trimmed: res.Trimmed, SHA256: sum[:],
			Variants: []Variant{{"original", "image/svg+xml", res.Data, res.Width, res.Height}}}, nil
	}
	img, err := DecodeRaster(data)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	if b.Dx() < MinDim || b.Dy() < MinDim {
		return nil, reject("image is smaller than %dx%d", MinDim, MinDim)
	}
	p := &Processed{}
	if kind == "favicon" {
		if b.Dx() != b.Dy() || b.Dx() < 64 {
			return nil, reject("a favicon must be square and at least 64x64 pixels")
		}
	} else {
		var cut1, cut2 bool
		if img, cut1, err = TrimAlpha(img); err != nil {
			return nil, err
		}
		if img, cut2, err = TrimBackground(img); err != nil {
			return nil, err
		}
		p.Trimmed = cut1 || cut2
	}
	orig := Fit(img, MaxOriginalDim, MaxOriginalDim)
	push := func(name string, w, h int, data []byte, mime string) {
		p.Variants = append(p.Variants, Variant{name, mime, data, w, h})
	}
	ob, err := Encode(orig)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(ob)
	p.SHA256 = sum[:]
	push("original", orig.Bounds().Dx(), orig.Bounds().Dy(), ob, "image/png")
	if kind == "favicon" {
		ico := Resize(orig, 32, 32)
		ib, err := Encode(ico)
		if err != nil {
			return nil, err
		}
		push("ico", 32, 32, ICO(ib, 32, 32), "image/x-icon")
		at := OnWhite(orig, 180)
		ab, err := Encode(at)
		if err != nil {
			return nil, err
		}
		push("apple-touch", 180, 180, ab, "image/png")
		return p, nil
	}
	for _, v := range []struct {
		name       string
		maxW, maxH int
	}{{"w480", 480, 1 << 20}, {"h64", 1 << 20, 64}} {
		im := Fit(orig, v.maxW, v.maxH)
		eb := ob
		if im != orig {
			if eb, err = Encode(im); err != nil {
				return nil, err
			}
		}
		push(v.name, im.Bounds().Dx(), im.Bounds().Dy(), eb, "image/png")
	}
	return p, nil
}

func looksLikeSVG(b []byte) bool {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	b = bytes.TrimLeft(b, " \t\r\n")
	return len(b) > 0 && b[0] == '<'
}
