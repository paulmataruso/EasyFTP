// SPDX-License-Identifier: AGPL-3.0-only

package preview_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/preview"
)

func newPrev(t *testing.T) *preview.Previewer {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(dir+"/previews", 0o750); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return &preview.Previewer{Root: r}
}

func jpegBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 80, 255})
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func TestThumbnailJPEGPNGAndCache(t *testing.T) {
	p := newPrev(t)
	opens := 0
	src := jpegBytes(800, 400)
	open := func() (io.ReadCloser, error) { opens++; return io.NopCloser(bytes.NewReader(src)), nil }
	out, ct, err := p.Thumbnail(context.Background(), "node1", "abc", 256, open)
	if err != nil || ct != "image/jpeg" {
		t.Fatalf("%v %s", err, ct)
	}
	img, _, err := image.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds().Dx() != 256 || img.Bounds().Dy() != 128 {
		t.Fatalf("size %v %v", img.Bounds(), err)
	}
	if _, _, err := p.Thumbnail(context.Background(), "node1", "abc", 256, open); err != nil || opens != 1 {
		t.Fatalf("cache miss: opens=%d %v", opens, err)
	}
	// a different content hash is a different cache entry
	if _, _, err := p.Thumbnail(context.Background(), "node1", "def", 256, open); err != nil || opens != 2 {
		t.Fatal(opens, err)
	}
	// PNG with transparency stays PNG; small images are not upscaled
	a := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	a.Set(1, 1, color.NRGBA{255, 0, 0, 128})
	var pb bytes.Buffer
	_ = png.Encode(&pb, a)
	out, ct, err = p.Thumbnail(context.Background(), "node2", "p1", 128, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(pb.Bytes())), nil })
	if err != nil || ct != "image/png" {
		t.Fatalf("%v %s", err, ct)
	}
	if im, _, _ := image.Decode(bytes.NewReader(out)); im.Bounds().Dx() != 40 {
		t.Fatalf("upscaled to %v", im.Bounds())
	}
	if err := p.Invalidate("node1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Thumbnail(context.Background(), "node1", "abc", 256, open); err != nil || opens != 3 {
		t.Fatal(opens, err)
	}
	if _, _, err := p.Thumbnail(context.Background(), "../x", "abc", 64, open); err == nil {
		t.Fatal("unsafe cache key accepted")
	}
}

func TestThumbnailRefusesBombsAndNonImages(t *testing.T) {
	p := newPrev(t)
	p.MaxPixels = 1000
	_, _, err := p.Thumbnail(context.Background(), "n", "h", 64, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(jpegBytes(100, 100))), nil })
	if err != preview.ErrTooLarge {
		t.Fatalf("%v", err)
	}
	_, _, err = p.Thumbnail(context.Background(), "n2", "h", 64, func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.4 not an image")), nil })
	if err == nil {
		t.Fatal("non-image accepted")
	}
}

func TestTextPreview(t *testing.T) {
	r, err := preview.Text(strings.NewReader(strings.Repeat("héllo\n", 5000)), 1000)
	if err != nil || !r.Truncated || len(r.Text) > 1000 || !strings.HasSuffix(r.Text, "\n") && !strings.HasSuffix(r.Text, "o") && !strings.HasSuffix(r.Text, "l") {
		t.Fatalf("%v %d %v", err, len(r.Text), r.Truncated)
	}
	if r, err := preview.Text(strings.NewReader("short"), 0); err != nil || r.Truncated || r.Text != "short" {
		t.Fatal(r, err)
	}
	if _, err := preview.Text(bytes.NewReader([]byte{'a', 0, 'b'}), 100); err != preview.ErrNotText {
		t.Fatal(err)
	}
	if _, err := preview.Text(bytes.NewReader([]byte{0xff, 0xfe, 0xfd}), 100); err != preview.ErrNotText {
		t.Fatal(err)
	}
}

func TestKindAndPrune(t *testing.T) {
	for _, c := range [][3]string{{"application/pdf", "a.pdf", "pdf"}, {"image/png", "a.png", "image"}, {"text/plain", "a.txt", "text"},
		{"application/octet-stream", "a.log", "text"}, {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "a.docx", "none"},
		{"image/vnd.dxf", "a.dxf", "cad2d"}, {"image/vnd.dwg", "a.dwg", "cad2d_converted"}, {"", "A.DGN", "cad2d_converted"},
		{"application/octet-stream", "a.rvt", "cad_info"}, {"text/plain", "A.DXF", "cad2d"},
		{"model/stl", "a.stl", "model3d"}, {"application/octet-stream", "a.obj", "model3d"},
		{"text/plain", "a.step", "model3d"}, {"text/plain", "a.stp", "model3d"},
		{"model/iges", "a.iges", "model3d"}, {"application/octet-stream", "a.IGS", "model3d"},
		{"text/plain", "a.ifc", "bim"},
		{"model/vnd.dwf", "a.dwf", "dwf"}, {"application/octet-stream", "a.dwfx", "dwf"}} {
		if got := preview.Kind(c[0], c[1]); got != c[2] {
			t.Errorf("%v: %s", c, got)
		}
	}
	p := newPrev(t)
	src := jpegBytes(300, 300)
	for _, n := range []string{"a", "b", "c"} {
		if _, _, err := p.Thumbnail(context.Background(), n, "h", 256, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := p.Prune(1); err != nil || n != 3 {
		t.Fatalf("pruned %d %v", n, err)
	}
}
