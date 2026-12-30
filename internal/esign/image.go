// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"strings"
)

// Bounds on a drawn signature.
const (
	MaxImageBytes  = 512 << 10
	MaxImageWidth  = 4000
	MaxImageHeight = 2000
	maxImagePixels = 4_000_000
	minInkPixels   = 20
)

// ErrImage marks a drawn signature that cannot be used.
var ErrImage = errors.New("esign: not a usable signature image")

const dataURLPrefix = "data:image/png;base64,"

// DecodeSignature checks a PNG data URL and returns a clean PNG (metadata
// dropped) cropped to what was drawn. White and transparent pixels are
// background and come out transparent.
func DecodeSignature(dataURL string) ([]byte, error) {
	enc, ok := strings.CutPrefix(dataURL, dataURLPrefix)
	if !ok || len(enc) > base64.StdEncoding.EncodedLen(MaxImageBytes) {
		return nil, ErrImage
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(raw) > MaxImageBytes {
		return nil, ErrImage
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageWidth || cfg.Height > MaxImageHeight ||
		cfg.Width*cfg.Height > maxImagePixels {
		return nil, ErrImage
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrImage
	}
	b := src.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)
	ink := image.Rectangle{}
	n := 0
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			p := img.Pix[img.PixOffset(x, y):][:4]
			lum := (299*int(p[0]) + 587*int(p[1]) + 114*int(p[2])) / 1000
			if p[3] < 16 || lum > 240 {
				p[3] = 0
				continue
			}
			n++
			ink = ink.Union(image.Rect(x, y, x+1, y+1))
		}
	}
	if n < minInkPixels {
		return nil, ErrImage
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img.SubImage(ink)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
