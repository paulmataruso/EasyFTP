// SPDX-License-Identifier: AGPL-3.0-only

package cadpreview

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
)

// TestLiveSidecar converts real drawings through a running cadconvert container.
// Set EASYFTP_TEST_CADCONVERT_SOCKET and EASYFTP_TEST_CAD_DIR to run it.
func TestLiveSidecar(t *testing.T) {
	socket, dir := os.Getenv("EASYFTP_TEST_CADCONVERT_SOCKET"), os.Getenv("EASYFTP_TEST_CAD_DIR")
	if socket == "" || dir == "" {
		t.Skip("no sidecar given")
	}
	c := NewClient(socket)
	// Twice each: the sidecar cleans up after every job and must keep serving.
	for range 2 {
		for _, name := range []string{"A-101 Floor Plan.dwg", "A-101 Floor Plan.dgn"} {
			b, err := os.ReadFile(dir + "/" + name)
			if err != nil {
				t.Fatal(err)
			}
			rc, err := c.Convert(context.Background(), Format(name), bytes.NewReader(b), int64(len(b)))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			out, err := io.ReadAll(rc)
			rc.Close()
			if err != nil || !bytes.Contains(out, []byte("SECTION")) || !bytes.Contains(out, []byte("CONFERENCE")) {
				t.Fatalf("%s: %v, %d bytes", name, err, len(out))
			}
			t.Logf("%s: %d -> %d bytes", name, len(b), len(out))
		}
	}
}
