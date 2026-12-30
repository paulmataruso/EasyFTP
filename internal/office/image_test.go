// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

var mediaBox = regexp.MustCompile(`/MediaBox \[ 0 0 ([0-9.]+) ([0-9.]+) \]`)

func TestImageToPDF(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	img.Set(1, 1, color.NRGBA{R: 255, A: 128})
	enc := func(f func(w io.Writer) error) []byte {
		var b bytes.Buffer
		if err := f(&b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	jpg := enc(func(w io.Writer) error { return jpeg.Encode(w, img, nil) })
	// EXIF orientation 6 (rotated a quarter turn): the page is portrait.
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	seg := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(exif)+2))
	rotated := append(append(append([]byte{}, jpg[:2]...), append(seg, exif...)...), jpg[2:]...)
	if o := jpegOrientation(rotated); o != 6 {
		t.Fatalf("orientation %d", o)
	}
	for name, c := range map[string]struct {
		data []byte
		w, h string
	}{
		"png":     {enc(func(w io.Writer) error { return png.Encode(w, img) }), "30.00", "15.00"},
		"png16":   {enc(func(w io.Writer) error { return png.Encode(w, image.NewRGBA64(img.Bounds())) }), "30.00", "15.00"},
		"jpeg":    {jpg, "30.00", "15.00"},
		"rotated": {rotated, "15.00", "30.00"},
		"gif":     {enc(func(w io.Writer) error { return gif.Encode(w, img, nil) }), "30.00", "15.00"},
		"bmp":     {enc(func(w io.Writer) error { return bmp.Encode(w, img) }), "30.00", "15.00"},
		"tiff":    {enc(func(w io.Writer) error { return tiff.Encode(w, img, nil) }), "30.00", "15.00"},
	} {
		var out bytes.Buffer
		if err := ImageToPDF(&out, bytes.NewReader(c.data)); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		s := out.String()
		m := mediaBox.FindStringSubmatch(s)
		if !strings.HasPrefix(s, "%PDF-") || !strings.Contains(s, "/Subtype /Image") || m == nil || m[1] != c.w || m[2] != c.h {
			t.Errorf("%s: unexpected pdf (%d bytes, mediabox %v)", name, len(s), m)
		}
	}
	if err := ImageToPDF(io.Discard, strings.NewReader("not an image")); !errors.Is(err, errImage) {
		t.Errorf("garbage: %v", err)
	}
}

// Oversized images are refused from their header, before any pixel is decoded.
func TestImageCap(t *testing.T) {
	// header builds a PNG of the given size and bit depth (RGB) with no pixel data.
	header := func(w, h uint32, depth byte) []byte {
		ihdr := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte("IHDR"), w), h)
		ihdr = append(ihdr, depth, 2, 0, 0, 0)
		out := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), 13)
		return binary.BigEndian.AppendUint32(append(out, ihdr...), crc32.ChecksumIEEE(ihdr))
	}
	for name, c := range map[string]struct {
		data []byte
		want error
	}{
		"52 MP":        {header(7200, 7200, 8), errTooLarge},
		"26 MP":        {header(5100, 5100, 8), errTooLarge},
		"24 MP":        {header(6000, 4000, 8), errImage}, // accepted, then fails on the missing pixels
		"24 MP 16 bit": {header(6000, 4000, 16), errTooLarge},
	} {
		if err := ImageToPDF(io.Discard, bytes.NewReader(c.data)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
