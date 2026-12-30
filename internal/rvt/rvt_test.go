// SPDX-License-Identifier: AGPL-3.0-only

package rvt_test

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/paulmataruso/easyftp/internal/rvt"
	"github.com/paulmataruso/easyftp/internal/rvt/rvttest"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		name, text          string
		odd                 bool
		app, version, build string
	}{
		{"2018 and earlier", "Worksharing: Not enabled\r\nRevit Build: Autodesk Revit 2018 (Build: 20170223_1515(x64))\r\n", false,
			"Autodesk Revit", "2018", "20170223_1515(x64)"},
		{"discipline product", "Revit Build: Autodesk Revit Architecture 2014 (Build: 20130308_1515(x64))\r\n", true,
			"Autodesk Revit Architecture", "2014", "20130308_1515(x64)"},
		{"2019 and later", "Format: 2021\r\nBuild: 20200131_1515(x64)\r\n", true, "Autodesk Revit", "2021", "20200131_1515(x64)"},
		{"nothing known", "hello\r\n", false, "", "", ""},
	} {
		got, err := rvt.Parse(bytes.NewReader(rvttest.File(rvttest.Info(c.text, c.odd), nil)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Application != c.app || got.Version != c.version || got.Build != c.build || got.Thumbnail != nil {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestParseThumbnail(t *testing.T) {
	got, err := rvt.Parse(bytes.NewReader(rvttest.File(nil, rvttest.Preview(64, 48))))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(got.Thumbnail))
	if err != nil || cfg.Width != 64 || cfg.Height != 48 {
		t.Fatalf("thumbnail: %v %+v", err, cfg)
	}
	// An oversized image and a truncated one are dropped.
	for _, p := range [][]byte{rvttest.Preview(4000, 1), rvttest.Preview(64, 48)[:60]} {
		got, err := rvt.Parse(bytes.NewReader(rvttest.File(nil, p)))
		if err != nil || got.Thumbnail != nil {
			t.Fatalf("bad preview accepted: %v %d", err, len(got.Thumbnail))
		}
	}
}

// Damaged files are errors (or empty), never a panic or a hang.
func TestParseHostile(t *testing.T) {
	if _, err := rvt.Parse(bytes.NewReader([]byte("not a compound file at all"))); err == nil {
		t.Fatal("junk accepted")
	}
	good := rvttest.File(rvttest.Info("Format: 2021", false), rvttest.Preview(8, 8))
	for _, n := range []int{8, 100, 512, 600, 1100, len(good) - 700} {
		_, _ = rvt.Parse(bytes.NewReader(good[:n]))
	}
	for off := 24; off < 1536; off += 3 {
		for _, v := range []byte{0x00, 0x01, 0xFF} {
			b := bytes.Clone(good)
			b[off] = v
			_, _ = rvt.Parse(bytes.NewReader(b))
		}
	}
}
