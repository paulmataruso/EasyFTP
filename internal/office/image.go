// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoders
	"image/jpeg"
	"image/png"
	"io"
	"math"

	"github.com/signintech/gopdf"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// Bounds against decompression bombs and huge inputs (the worker runs in a 1 GB
// container). maxImagePixels and maxBitmapBytes apply when the pixels have to be
// decoded; a JPEG embedded as it is costs only its own size.
const (
	maxImageBytes     = 100 << 20
	maxEmbeddedPixels = 50 << 20
	maxImagePixels    = 25_000_000 // 24 MP cameras and a margin
	maxBitmapBytes    = 220 << 20  // decoded image plus the RGBA copy made of it
)

// errImage marks input that cannot be converted, however often it is tried.
var errImage = errors.New("office: not a usable image")

// ImageToPDF writes a one-page PDF holding the image (the first frame or page of
// GIF and TIFF files), the page sized to the image at 96 dpi. A JPEG is
// embedded as it is when possible; everything else is re-encoded losslessly with
// transparency flattened onto white.
func ImageToPDF(w io.Writer, r io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(r, maxImageBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxImageBytes {
		return errTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return errImage
	}
	if cfg.Width > maxEmbeddedPixels/cfg.Height {
		return errTooLarge
	}
	orientation := 1
	if format == "jpeg" {
		orientation = jpegOrientation(data)
	}
	width, height := cfg.Width, cfg.Height
	// gopdf takes baseline YCbCr and gray JPEG data as is.
	direct := format == "jpeg" && orientation == 1 && (cfg.ColorModel == color.YCbCrModel || cfg.ColorModel == color.GrayModel)
	if !direct {
		pixels := width * height
		if pixels > maxImagePixels || pixels*(bytesPerPixel(cfg.ColorModel)+4) > maxBitmapBytes {
			return errTooLarge
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return errImage
		}
		rgba := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
		draw.Draw(rgba, rgba.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Over)
		img = nil // collectable before orient allocates the second bitmap
		rgba = orient(rgba, orientation)
		width, height = rgba.Bounds().Dx(), rgba.Bounds().Dy()
		var buf bytes.Buffer
		if format == "jpeg" {
			err = jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 92})
		} else {
			err = png.Encode(&buf, rgba)
		}
		if err != nil {
			return err
		}
		data = buf.Bytes()
	}
	// 96 dpi, shrunk to the largest page PDF readers accept.
	pw, ph := float64(width)*0.75, float64(height)*0.75
	if k := 14400 / math.Max(pw, ph); k < 1 {
		pw, ph = pw*k, ph*k
	}
	pdf := gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: gopdf.Rect{W: pw, H: ph}})
	pdf.AddPage()
	holder, err := gopdf.ImageHolderByBytes(data)
	if err != nil {
		return err
	}
	if err := pdf.ImageByHolder(holder, 0, 0, &gopdf.Rect{W: pw, H: ph}); err != nil {
		return errImage
	}
	_, err = pdf.WriteTo(w)
	return err
}

// bytesPerPixel is what a decoded image of this color model holds in memory.
func bytesPerPixel(m color.Model) int {
	if _, ok := m.(color.Palette); ok {
		return 1
	}
	switch m {
	case color.GrayModel, color.AlphaModel:
		return 1
	case color.Gray16Model, color.Alpha16Model:
		return 2
	case color.YCbCrModel:
		return 3
	case color.RGBA64Model, color.NRGBA64Model:
		return 8
	}
	return 4
}

// jpegOrientation reads the EXIF orientation tag (1 to 8; 1 when absent), which
// phone cameras use instead of rotating the pixels.
func jpegOrientation(d []byte) int {
	for i := 2; i+4 <= len(d) && d[i] == 0xFF; {
		marker, n := d[i+1], int(binary.BigEndian.Uint16(d[i+2:]))
		if marker == 0xDA || n < 2 || i+2+n > len(d) {
			break
		}
		seg := d[i+4 : i+2+n]
		i += 2 + n
		if marker != 0xE1 || len(seg) < 14 || string(seg[:6]) != "Exif\x00\x00" {
			continue
		}
		t := seg[6:]
		var bo binary.ByteOrder = binary.BigEndian
		if string(t[:2]) == "II" {
			bo = binary.LittleEndian
		}
		off := int(bo.Uint32(t[4:]))
		if off < 8 || off+2 > len(t) {
			break
		}
		for e, k := off+2, int(bo.Uint16(t[off:])); k > 0 && e+12 <= len(t); e, k = e+12, k-1 {
			if bo.Uint16(t[e:]) == 0x0112 {
				if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
					return v
				}
			}
		}
		break
	}
	return 1
}

// orient applies an EXIF orientation.
func orient(src *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.SetRGBA(dx, dy, src.RGBAAt(x, y))
		}
	}
	return dst
}
