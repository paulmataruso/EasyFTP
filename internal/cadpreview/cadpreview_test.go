// SPDX-License-Identifier: AGPL-3.0-only

package cadpreview

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
)

// sidecar serves h on a Unix socket, like the converter container.
func sidecar(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return NewClient(socket)
}

func TestClient(t *testing.T) {
	ctx := context.Background()
	answer := func(status int, body string) *Client {
		return sidecar(t, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if string(b) != "AC1015" || r.URL.Query().Get("format") != "dwg" {
				status = 400
			}
			if status == 302 {
				w.Header().Set("Location", "http://example.invalid/")
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})
	}
	convert := func(c *Client) (string, error) {
		rc, err := c.Convert(ctx, "dwg", strings.NewReader("AC1015"), 6)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return string(b), err
	}
	if got, err := convert(answer(200, "dxf")); err != nil || got != "dxf" {
		t.Fatal(got, err)
	}
	// A code the sidecar made up is not passed on.
	for body, want := range map[string]string{`{"code":"timeout"}`: "timeout", `{"code":"<script>"}`: cadconvert.CodeFailed, "junk": cadconvert.CodeFailed} {
		_, err := convert(answer(422, body))
		var ce *cadconvert.Error
		if !errors.As(err, &ce) || ce.Code != want {
			t.Fatalf("%s: %v", body, err)
		}
	}
	for _, status := range []int{500, 302} {
		_, err := convert(answer(status, ""))
		var ce *cadconvert.Error
		if err == nil || errors.As(err, &ce) {
			t.Fatalf("%d: %v", status, err)
		}
	}
}

func TestFormatAndTransient(t *testing.T) {
	if Format("A.DWG") != "dwg" || Format("x.dgn") != "dgn" || Format("x.dxf") != "" {
		t.Fatal("format")
	}
	if !Transient(CodeUnavailable) || Transient(cadconvert.CodeFailed) || Transient(cadconvert.CodeDGNv8) {
		t.Fatal("transient")
	}
}
