// SPDX-License-Identifier: AGPL-3.0-only

// Package rvt reads what can be shown of a Revit file without Revit: the
// version that saved it and the preview image stored inside. An RVT (also RFA,
// RTE) is an OLE2 compound file; the model itself is a proprietary format and
// is not read.
//
// The input is untrusted: reading is bounded in bytes and calls, a parser panic
// is an error, and the image is decoded and encoded again.
package rvt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/richardlehane/mscfb"
)

// ErrFormat reports a file that is not a readable compound file.
var ErrFormat = errors.New("rvt: not a readable Revit file")

const (
	maxRead      = 16 << 20 // bytes read from the file, directory included
	maxReads     = 200_000
	maxInfo      = 64 << 10
	maxPreview   = 4 << 20
	maxThumbSide = 2048
)

// Info is what a Revit file tells about itself. Empty fields were not found.
type Info struct {
	Application string // "Autodesk Revit", "Autodesk Revit Architecture", ...
	Version     string // release year, "2024"
	Build       string // "20230308_1635(x64)"
	Thumbnail   []byte // PNG, nil when there is none
}

// budget bounds what a hostile directory or sector chain can make the parser read.
type budget struct {
	ra    io.ReaderAt
	bytes int64
	calls int
}

func (b *budget) ReadAt(p []byte, off int64) (int, error) {
	b.bytes -= int64(len(p))
	b.calls--
	if b.bytes < 0 || b.calls < 0 {
		return 0, errors.New("rvt: file needs too much reading")
	}
	return b.ra.ReadAt(p, off)
}

// Parse reads the information streams of a Revit file.
func Parse(ra io.ReaderAt) (info Info, err error) {
	defer func() {
		if p := recover(); p != nil {
			info, err = Info{}, fmt.Errorf("%w: %v", ErrFormat, p)
		}
	}()
	doc, err := mscfb.New(&budget{ra: ra, bytes: maxRead, calls: maxReads})
	if err != nil {
		return Info{}, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	for _, f := range doc.File {
		if f == nil || len(f.Path) != 0 {
			continue // only streams of the root storage
		}
		switch {
		case f.Name == "BasicFileInfo":
			if b := readStream(f, f.Size, maxInfo); b != nil {
				info.Application, info.Version, info.Build = basicInfo(b)
			}
		case strings.HasPrefix(f.Name, "RevitPreview"):
			if b := readStream(f, f.Size, maxPreview); b != nil {
				info.Thumbnail = thumbnail(b)
			}
		}
	}
	return info, nil
}

// readStream reads a whole stream of at most limit bytes, or returns nil.
func readStream(r io.Reader, size int64, limit int) []byte {
	if size <= 0 || size > int64(limit) {
		return nil
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil
	}
	return b
}

var (
	reApp    = regexp.MustCompile(`(Autodesk Revit(?: [A-Za-z]+){0,3}?) (20[0-9]{2})`)
	reFormat = regexp.MustCompile(`Format: ?(20[0-9]{2})`)
	reBuild  = regexp.MustCompile(`[0-9]{8}_[0-9]{4}(?:\(x(?:64|86)\))?`)
)

// basicInfo picks the version out of the BasicFileInfo stream: a binary record
// followed by UTF-16 text such as "Revit Build: Autodesk Revit 2018 (Build:
// 20170223_1515(x64))" or, since 2019, "Format: 2021" and "Build: ...". The
// text does not always start on an even offset, so both alignments are read.
func basicInfo(b []byte) (app, version, build string) {
	for off := 0; off < 2 && off < len(b); off++ {
		u := make([]uint16, (len(b)-off)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[off+2*i:])
		}
		s := string(utf16.Decode(u))
		if m := reApp.FindStringSubmatch(s); m != nil && app == "" {
			app, version = m[1], m[2]
		}
		if m := reFormat.FindStringSubmatch(s); m != nil {
			version = m[1]
		}
		if build == "" {
			build = reBuild.FindString(s)
		}
	}
	if app == "" && (version != "" || build != "") {
		app = "Autodesk Revit"
	}
	return app, version, build
}

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// thumbnail cuts the PNG out of a preview stream (it follows a small header)
// and encodes it afresh, so that nothing but the pixels is passed on.
func thumbnail(b []byte) []byte {
	i := bytes.Index(b, pngMagic)
	if i < 0 {
		return nil
	}
	b = b[i:]
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxThumbSide || cfg.Height > maxThumbSide {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil
	}
	return out.Bytes()
}
