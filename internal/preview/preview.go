// SPDX-License-Identifier: AGPL-3.0-only

// Package preview derives thumbnails (JPEG and PNG) and text previews from
// stored files (storage.md section 10). Derived data lives under
// DATA_ROOT/previews/<node id>/ keyed by content hash, is never backed up and is
// rebuilt on demand. PDFs need no thumbnail: they are served to the browser's own
// viewer, and there is no pure-Go PDF rasteriser, so PDF first-page thumbnails
// are intentionally not produced. Office documents are not previewed (D10).
//
// Decoding is bounded: images above MaxPixels are refused before decoding
// (decompression-bomb guard). The caller is responsible for the scan gate: do
// not request a preview of a file the Gate holds.
package preview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	_ "image/gif" // register decoders
	_ "image/jpeg"

	"golang.org/x/image/draw"
)

// Errors.
var (
	ErrTooLarge    = errors.New("preview: image exceeds the pixel limit")
	ErrUnsupported = errors.New("preview: unsupported type")
	ErrNotText     = errors.New("preview: not text")
)

// Defaults.
const (
	DefaultMaxPixels = 50_000_000
	DefaultTextBytes = 64 << 10
)

// Sizes are the allowed thumbnail edge lengths in pixels.
var Sizes = []int{64, 128, 256, 512}

// Previewer produces and caches previews under the data root.
type Previewer struct {
	Root      *os.Root // opened on DATA_ROOT
	MaxPixels int
}

// Kind is the API preview_kind of a file: pdf, image, cad2d, model3d, bim, dwf,
// cad2d_converted (DWG, DGN), cad_info (RVT), text or none. CAD kinds are chosen by extension, ahead of the text MIME rule:
// their MIME types are unreliable and ASCII DXF, STEP or IFC files are often
// sniffed as text/plain.
func Kind(mimeType, name string) string {
	m := strings.ToLower(mimeType)
	switch {
	case m == "application/pdf":
		return "pdf"
	case m == "image/jpeg" || m == "image/png":
		return "image"
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".dxf":
		return "cad2d"
	case ".stl", ".obj", ".step", ".stp", ".iges", ".igs":
		return "model3d"
	case ".ifc":
		return "bim"
	case ".dwf", ".dwfx":
		return "dwf"
	case ".dwg", ".dgn":
		return "cad2d_converted"
	case ".rvt":
		return "cad_info"
	}
	switch {
	case strings.HasPrefix(m, "text/") || m == "application/json" || m == "application/xml" || m == "application/x-yaml":
		return "text"
	}
	switch ext {
	case ".txt", ".md", ".csv", ".log", ".json", ".xml", ".yaml", ".yml", ".ini", ".conf":
		return "text"
	}
	return "none"
}

func nearest(size int) int {
	for _, s := range Sizes {
		if size <= s {
			return s
		}
	}
	return Sizes[len(Sizes)-1]
}

// Thumbnail returns a JPEG (opaque sources) or PNG (sources with alpha) that fits
// size x size, from the cache when present. key is the node id and sha the content
// hash (hex): a changed file has a new hash and therefore a new cache entry. open
// supplies the source bytes only on a cache miss.
func (p *Previewer) Thumbnail(ctx context.Context, nodeID, sha string, size int, open func() (io.ReadCloser, error)) ([]byte, string, error) {
	size = nearest(size)
	if !safeSeg(nodeID) || !safeSeg(sha) {
		return nil, "", fmt.Errorf("preview: bad cache key")
	}
	dir := "previews/" + nodeID
	for _, ext := range []string{"jpg", "png"} {
		name := fmt.Sprintf("%s/%s_%d.%s", dir, sha, size, ext)
		if b, err := p.Root.ReadFile(name); err == nil {
			_ = p.touch(name)
			return b, ctype(ext), nil
		}
	}
	rc, err := open()
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, ext, err := p.render(rc, size)
	if err != nil {
		return nil, "", err
	}
	if err := p.Root.MkdirAll(dir, 0o750); err == nil {
		name := fmt.Sprintf("%s/%s_%d.%s", dir, sha, size, ext)
		tmp := name + ".tmp"
		if f, err := p.Root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640); err == nil {
			_, werr := f.Write(data)
			cerr := f.Close()
			if werr == nil && cerr == nil {
				_ = p.Root.Rename(tmp, name)
			} else {
				_ = p.Root.Remove(tmp)
			}
		}
	}
	return data, ctype(ext), nil
}

func safeSeg(s string) bool {
	return s != "" && !strings.ContainsAny(s, "/\\\x00") && s != "." && s != ".."
}

func ctype(ext string) string {
	if ext == "png" {
		return "image/png"
	}
	return "image/jpeg"
}

func (p *Previewer) touch(name string) error {
	return p.Root.Chtimes(name, nowT(), nowT())
}

func (p *Previewer) render(r io.Reader, size int) ([]byte, string, error) {
	max := p.MaxPixels
	if max <= 0 {
		max = DefaultMaxPixels
	}
	// Read through a small buffer so the header can be inspected before the full decode.
	var head bytes.Buffer
	cfg, format, err := image.DecodeConfig(io.TeeReader(r, &head))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	if format != "jpeg" && format != "png" && format != "gif" {
		return nil, "", ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > max {
		return nil, "", ErrTooLarge
	}
	img, _, err := image.Decode(io.MultiReader(&head, r))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if w > size || h > size {
		if w >= h {
			nw, nh = size, max1(h*size/w)
		} else {
			nw, nh = max1(w*size/h), size
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	var out bytes.Buffer
	if hasAlpha(dst) {
		if err := png.Encode(&out, dst); err != nil {
			return nil, "", err
		}
		return out.Bytes(), "png", nil
	}
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
		return nil, "", err
	}
	return out.Bytes(), "jpg", nil
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func hasAlpha(img *image.NRGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0xff {
			return true
		}
	}
	return false
}

// TextResult is a truncated text preview.
type TextResult struct {
	Text      string
	Truncated bool
}

// Text returns the first maxBytes (default 64 KiB) of r as UTF-8 text, cut on a
// rune boundary. Binary content (NUL bytes, or invalid UTF-8 in the first block)
// is refused with ErrNotText.
func Text(r io.Reader, maxBytes int) (TextResult, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultTextBytes
	}
	buf := make([]byte, maxBytes+1)
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return TextResult{}, err
	}
	b := buf[:n]
	trunc := false
	if len(b) > maxBytes {
		b, trunc = b[:maxBytes], true
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return TextResult{}, ErrNotText
	}
	// Drop an incomplete trailing rune caused by the cut.
	if trunc {
		for i := 1; i <= utf8.UTFMax && i <= len(b); i++ {
			if utf8.RuneStart(b[len(b)-i]) {
				if !utf8.FullRune(b[len(b)-i:]) {
					b = b[:len(b)-i]
				}
				break
			}
		}
	}
	if !utf8.Valid(b) {
		return TextResult{}, ErrNotText
	}
	return TextResult{Text: string(b), Truncated: trunc}, nil
}

// Invalidate removes all cached previews of a node.
func (p *Previewer) Invalidate(nodeID string) error {
	if !safeSeg(nodeID) {
		return nil
	}
	return p.Root.RemoveAll("previews/" + nodeID)
}

// Prune evicts the least recently used cache files until the cache is at most
// maxBytes (the cache-size cap of storage.md section 10).
func (p *Previewer) Prune(maxBytes int64) (removed int, err error) {
	type ent struct {
		name string
		size int64
		mt   int64
	}
	var all []ent
	var total int64
	err = fs.WalkDir(p.Root.FS(), "previews", func(name string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		all = append(all, ent{name, fi.Size(), fi.ModTime().UnixNano()})
		total += fi.Size()
		return nil
	})
	if err != nil || total <= maxBytes {
		return 0, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mt < all[j].mt })
	for _, e := range all {
		if total <= maxBytes {
			break
		}
		if p.Root.Remove(e.name) == nil {
			total -= e.size
			removed++
		}
	}
	return removed, nil
}
