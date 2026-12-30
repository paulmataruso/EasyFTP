// SPDX-License-Identifier: AGPL-3.0-only

package cadconvert

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const okDXF = "999\ncomment\n  0\nSECTION\n  2\nENTITIES\n  0\nENDSEC\n  0\nEOF\n"

func TestSniff(t *testing.T) {
	for _, c := range []struct{ format, head, code string }{
		{DWG, "AC1032\x00", ""},
		{DWG, "MC0.0", ""},
		{DWG, "0\nSECTION", CodeUnsupported},
		{DGN, "\x08\x09\xfe\x02", ""},
		{DGN, "\xc8\x09\xfe\x02", ""},
		{DGN, "\x08\x05\x17\x00", ""},
		{DGN, "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1", CodeDGNv8},
		{DGN, "<OGRVRTDataSource>", CodeUnsupported},
		{"pdf", "%PDF", CodeUnsupported},
	} {
		err := Sniff(c.format, []byte(c.head))
		var ce *Error
		got := ""
		if errors.As(err, &ce) {
			got = ce.Code
		}
		if got != c.code {
			t.Errorf("%s %q: %q, want %q", c.format, c.head, got, c.code)
		}
	}
}

// fakeTool writes a script standing in for dwg2dxf (-y -o OUT IN).
func fakeTool(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dwg2dxf")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nout=$3 in=$4\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServerConvert(t *testing.T) {
	for _, c := range []struct {
		name, script, body string
		status             int
		want               string
	}{
		{"ok", `printf '` + strings.ReplaceAll(okDXF, "\n", `\n`) + `' > "$out"`, "AC1015 drawing", 200, okDXF},
		{"converter fails", "exit 1", "AC1015", 422, CodeFailed},
		{"no output", "exit 0", "AC1015", 422, CodeFailed},
		{"not a DXF", `echo hello > "$out"`, "AC1015", 422, CodeFailed},
		{"wrong magic", "exit 0", "PK\x03\x04", 422, CodeUnsupported},
		{"too slow", "sleep 30", "AC1015", 422, CodeTimeout},
		{"output too large", `head -c 100000 /dev/zero > "$out"`, "AC1015", 422, CodeOutputTooLarge},
		{"input too large", "exit 0", "AC1015" + strings.Repeat("x", 2000), 413, CodeTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			scratch := t.TempDir()
			cleaned := 0
			s := &Server{MaxInput: 1000, After: func() { cleaned++ }, Log: slog.New(slog.DiscardHandler),
				Converter: &Converter{Scratch: scratch, Dwg2dxf: fakeTool(t, c.script), MaxOutput: 4096, Timeout: time.Second}}
			srv := httptest.NewServer(s.Handler())
			defer srv.Close()
			start := time.Now()
			res, err := http.Post(srv.URL+"/convert?format=dwg", "application/octet-stream", strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			got, _ := io.ReadAll(res.Body)
			if res.StatusCode != c.status || !strings.Contains(string(got), c.want) {
				t.Fatalf("%d %q", res.StatusCode, got)
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal("the timeout did not kill the converter")
			}
			if left, _ := os.ReadDir(scratch); len(left) != 0 {
				t.Fatalf("scratch not cleaned: %v", left)
			}
		})
	}
}

// The converter gets nothing of the server's environment.
func TestConvertEnvironment(t *testing.T) {
	t.Setenv("SECRET_THING", "leak")
	dir := t.TempDir()
	c := &Converter{Scratch: dir, Dwg2dxf: fakeTool(t, `[ -z "$SECRET_THING" ] || exit 1; printf '0\nSECTION\n0\nEOF\n' > "$out"`)}
	if _, err := c.Convert(context.Background(), DWG, dir); err != nil {
		t.Fatal(err)
	}
}
