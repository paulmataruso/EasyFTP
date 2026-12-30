// SPDX-License-Identifier: AGPL-3.0-only

// Package rvttest builds minimal OLE2 compound files with the two streams
// internal/rvt reads. They are test input only, not Revit models.
package rvttest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"unicode/utf16"
)

const (
	sector     = 512
	endOfChain = 0xFFFFFFFE
	fatSector  = 0xFFFFFFFD
	noStream   = 0xFFFFFFFF
	// Streams of this size or more live in ordinary sectors, so that no mini
	// stream is needed.
	minStream = 4096
)

// Info is a BasicFileInfo stream: a short binary record, then UTF-16 text,
// which starts on an odd offset when odd is set.
func Info(text string, odd bool) []byte {
	b := make([]byte, 16)
	if odd {
		b = append(b, 0)
	}
	for _, u := range utf16.Encode([]rune(text)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return b
}

// Preview is a preview stream: a small header, then a PNG of the given size.
func Preview(w, h int) []byte {
	var out bytes.Buffer
	out.Write(make([]byte, 24))
	_ = png.Encode(&out, image.NewGray(image.Rect(0, 0, w, h)))
	return out.Bytes()
}

// File returns a compound file with the given root streams; a nil stream is left
// out.
func File(info, preview []byte) []byte {
	type stream struct {
		name  string
		data  []byte
		start int
	}
	var streams []*stream
	for _, s := range []*stream{{name: "BasicFileInfo", data: info}, {name: "RevitPreview4.0", data: preview}} {
		if s.data == nil {
			continue
		}
		n := max(len(s.data), minStream)
		n = (n + sector - 1) / sector * sector
		s.data = append(append([]byte{}, s.data...), make([]byte, n-len(s.data))...)
		streams = append(streams, s)
	}
	// Sector 0 is the FAT, sector 1 the directory, the streams follow.
	fat := []uint32{fatSector, endOfChain}
	var body []byte
	for _, s := range streams {
		s.start = len(fat)
		for i := 0; i < len(s.data)/sector; i++ {
			fat = append(fat, uint32(len(fat)+1))
		}
		fat[len(fat)-1] = endOfChain
		body = append(body, s.data...)
	}
	if len(fat) > sector/4 {
		panic("rvttest: streams too large for one FAT sector")
	}
	fatBytes := bytes.Repeat([]byte{0xFF}, sector)
	for i, v := range fat {
		binary.LittleEndian.PutUint32(fatBytes[4*i:], v)
	}

	dir := make([]byte, sector)
	entry := func(i int, name string, typ byte, right, child, start uint32, size int) {
		e := dir[128*i : 128*(i+1)]
		u := utf16.Encode([]rune(name))
		for j, c := range u {
			binary.LittleEndian.PutUint16(e[2*j:], c)
		}
		binary.LittleEndian.PutUint16(e[64:], uint16(2*len(u)+2))
		e[66], e[67] = typ, 1
		binary.LittleEndian.PutUint32(e[68:], noStream)
		binary.LittleEndian.PutUint32(e[72:], right)
		binary.LittleEndian.PutUint32(e[76:], child)
		binary.LittleEndian.PutUint32(e[116:], start)
		binary.LittleEndian.PutUint64(e[120:], uint64(size))
	}
	child := uint32(noStream)
	if len(streams) > 0 {
		child = 1
	}
	entry(0, "Root Entry", 5, noStream, child, endOfChain, 0)
	for i := 1; i < 4; i++ {
		if i > len(streams) {
			entry(i, "", 0, noStream, noStream, 0, 0)
			continue
		}
		right := uint32(noStream)
		if i < len(streams) {
			right = uint32(i + 1)
		}
		s := streams[i-1]
		entry(i, s.name, 2, right, noStream, uint32(s.start), len(s.data))
	}

	h := make([]byte, sector)
	copy(h, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	put16 := func(off int, v uint16) { binary.LittleEndian.PutUint16(h[off:], v) }
	put32 := func(off int, v uint32) { binary.LittleEndian.PutUint32(h[off:], v) }
	put16(24, 0x3E)
	put16(26, 3)
	put16(28, 0xFFFE)
	put16(30, 9)
	put16(32, 6)
	put32(44, 1) // FAT sectors
	put32(48, 1) // directory sector
	put32(56, minStream)
	put32(60, endOfChain) // mini FAT
	put32(68, endOfChain) // DIFAT
	for i := 76; i < sector; i += 4 {
		put32(i, noStream)
	}
	put32(76, 0)
	return append(append(append(h, fatBytes...), dir...), body...)
}
