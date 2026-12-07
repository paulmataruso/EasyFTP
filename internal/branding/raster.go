// SPDX-License-Identifier: AGPL-3.0-only

package branding

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // decoders
	"image/png"
	"io"
	"math"

	_ "golang.org/x/image/webp" // decoder
)

// Raster limits (decode-bomb guard).
const (
	MaxRasterBytes  = 5 << 20
	MaxSourceDim    = 4096
	MaxSourcePixels = 16 << 20
	MinDim          = 16
	MaxOriginalDim  = 2048
	alphaThreshold  = 8 // 0..255; below this a pixel counts as empty
)

// Raster is a re-encoded PNG.
type Raster struct {
	PNG           []byte
	Width, Height int
	Trimmed       bool
}

// DecodeRaster decodes a PNG or JPEG under the size limits and returns it as
// a normalised NRGBA image (PNG, JPEG or WebP). Metadata (EXIF, ICC, text
// chunks) is dropped because only pixels survive re-encoding.
func DecodeRaster(in []byte) (*image.NRGBA, error) {
	if len(in) > MaxRasterBytes {
		return nil, ErrTooLarge
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(in))
	if err != nil {
		return nil, ErrUnsupported
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxSourceDim || cfg.Height > MaxSourceDim || cfg.Width*cfg.Height > MaxSourcePixels {
		return nil, ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(in))
	if err != nil {
		return nil, reject("image cannot be decoded")
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out, nil
}

// TrimAlpha crops the transparent margins. It reports whether anything was
// cut; a fully transparent image is rejected.
func TrimAlpha(img *image.NRGBA) (*image.NRGBA, bool, error) {
	b := img.Bounds()
	minX, minY, maxX, maxY := b.Max.X, b.Max.Y, b.Min.X-1, b.Min.Y-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+b.Dx()*4]
		for x := 0; x < b.Dx(); x++ {
			if row[x*4+3] > alphaThreshold {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX {
		return nil, false, reject("image is empty")
	}
	r := image.Rect(minX, minY, maxX+1, maxY+1)
	if r == b {
		return img, false, nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out, true, nil
}

// Encode PNG-encodes img.
func Encode(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Fit scales img down (never up) to at most maxW x maxH preserving aspect
// ratio, using area averaging in premultiplied space.
func Fit(img *image.NRGBA, maxW, maxH int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	s := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	if s >= 1 {
		return img
	}
	return Resize(img, max(1, int(math.Round(float64(w)*s))), max(1, int(math.Round(float64(h)*s))))
}

// Resize scales to exactly w x h (box filter).
func Resize(img *image.NRGBA, w, h int) *image.NRGBA {
	sb := img.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0, y1 := float64(y)*float64(sh)/float64(h), float64(y+1)*float64(sh)/float64(h)
		for x := 0; x < w; x++ {
			x0, x1 := float64(x)*float64(sw)/float64(w), float64(x+1)*float64(sw)/float64(w)
			var r, g, bl, a, wsum float64
			for sy := int(y0); sy < int(math.Ceil(y1)) && sy < sh; sy++ {
				wy := math.Min(y1, float64(sy+1)) - math.Max(y0, float64(sy))
				for sx := int(x0); sx < int(math.Ceil(x1)) && sx < sw; sx++ {
					wx := math.Min(x1, float64(sx+1)) - math.Max(x0, float64(sx))
					p := img.Pix[sy*img.Stride+sx*4:]
					wt := wx * wy
					al := float64(p[3]) / 255
					r += float64(p[0]) * al * wt
					g += float64(p[1]) * al * wt
					bl += float64(p[2]) * al * wt
					a += al * wt
					wsum += wt
				}
			}
			if a > 0 {
				o := out.Pix[y*out.Stride+x*4:]
				o[0], o[1], o[2] = uint8(r/a+0.5), uint8(g/a+0.5), uint8(bl/a+0.5)
				o[3] = uint8(a/wsum*255 + 0.5)
			}
		}
	}
	return out
}

// OnWhite composes img centred on an opaque white square (apple-touch icon).
func OnWhite(img *image.NRGBA, size int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	inner := Fit(img, size, size)
	ib := inner.Bounds()
	off := image.Pt((size-ib.Dx())/2, (size-ib.Dy())/2)
	draw.Draw(out, ib.Add(off), inner, ib.Min, draw.Over)
	return out
}

// ICO wraps a PNG of at most 256x256 in an ICO container (PNG-in-ICO).
func ICO(pngData []byte, w, h int) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, 1})
	dim := func(v int) byte {
		if v >= 256 {
			return 0
		}
		return byte(v)
	}
	b.Write([]byte{dim(w), dim(h), 0, 0})
	_ = binary.Write(&b, binary.LittleEndian, [2]uint16{1, 32})
	_ = binary.Write(&b, binary.LittleEndian, [2]uint32{uint32(len(pngData)), 22})
	_, _ = io.Copy(&b, bytes.NewReader(pngData))
	return b.Bytes()
}

// TrimBackground crops the uniform margin of an opaque image (a JPEG or a
// flattened PNG whose canvas is larger than the artwork). It only acts when
// the image has no transparency and the four corners agree; otherwise img is
// returned unchanged. It reports whether anything was cut.
func TrimBackground(img *image.NRGBA) (*image.NRGBA, bool, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	px := func(x, y int) [3]int {
		p := img.Pix[y*img.Stride+x*4:]
		return [3]int{int(p[0]), int(p[1]), int(p[2])}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if img.Pix[y*img.Stride+x*4+3] != 255 {
				return img, false, nil
			}
		}
	}
	bg := px(0, 0)
	dist := func(a [3]int) int {
		d := 0
		for i := range a {
			d += max(a[i]-bg[i], bg[i]-a[i])
		}
		return d
	}
	for _, c := range [][2]int{{w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		if dist(px(c[0], c[1])) > 36 {
			return img, false, nil
		}
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if dist(px(x, y)) > 60 {
				minX, maxX = min(minX, x), max(maxX, x)
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
	}
	if maxX < 0 { // a solid image has no margin to cut
		return img, false, nil
	}
	r := image.Rect(minX, minY, maxX+1, maxY+1)
	if r == b {
		return img, false, nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out, true, nil
}
