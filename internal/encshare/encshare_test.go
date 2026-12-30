// SPDX-License-Identifier: AGPL-3.0-only

package encshare

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func seal(t *testing.T, plain []byte, m Meta) ([]byte, []byte) {
	t.Helper()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Encrypt(&out, bytes.NewReader(plain), int64(len(plain)), m, key); err != nil {
		t.Fatal(err)
	}
	want, err := CipherSize(int64(len(plain)), m)
	if err != nil || want != int64(out.Len()) {
		t.Fatalf("CipherSize %d, wrote %d, %v", want, out.Len(), err)
	}
	return out.Bytes(), key
}

func TestRoundTrip(t *testing.T) {
	m := Meta{Name: "Tender señor.pdf", Type: "application/pdf"}
	for _, size := range []int{0, 1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 3*ChunkSize + 7} {
		plain := make([]byte, size)
		_, _ = rand.Read(plain)
		blob, key := seal(t, plain, m)
		var got bytes.Buffer
		gm, err := Decrypt(&got, bytes.NewReader(blob), key)
		if err != nil || gm != m || !bytes.Equal(got.Bytes(), plain) {
			t.Fatalf("size %d: %v %+v equal=%v", size, err, gm, bytes.Equal(got.Bytes(), plain))
		}
		if bytes.Contains(blob, []byte("Tender")) || bytes.Contains(blob, []byte("application/pdf")) {
			t.Fatal("metadata in clear")
		}
		if size >= 32 && bytes.Contains(blob, plain[:32]) {
			t.Fatal("plaintext in clear")
		}
	}
}

func TestTamper(t *testing.T) {
	plain := make([]byte, 2*ChunkSize+100)
	_, _ = rand.Read(plain)
	blob, key := seal(t, plain, Meta{Name: "a.bin"})
	start := HeaderLen + int(binary.BigEndian.Uint32(blob[24:])) // first chunk
	const c = ChunkSize + 16
	edit := func(f func(b []byte) []byte) []byte { return f(bytes.Clone(blob)) }
	cases := map[string][]byte{
		"truncated at a chunk boundary": blob[:start+2*c],
		"truncated mid chunk":           blob[:len(blob)-1],
		"extended":                      append(bytes.Clone(blob), 0),
		"swapped chunks": edit(func(b []byte) []byte {
			copy(b[start:start+c], blob[start+c:start+2*c])
			copy(b[start+c:start+2*c], blob[start:start+c])
			return b
		}),
		"size lowered to two chunks": edit(func(b []byte) []byte {
			binary.BigEndian.PutUint64(b[16:], 2*ChunkSize)
			return b[:start+2*c]
		}),
		"header flag": edit(func(b []byte) []byte { b[31] = 1; return b }),
		"metadata":    edit(func(b []byte) []byte { b[HeaderLen] ^= 1; return b }),
		"data":        edit(func(b []byte) []byte { b[len(b)-20] ^= 1; return b }),
		"version":     edit(func(b []byte) []byte { b[7] = 2; return b }),
	}
	for name, bad := range cases {
		if _, err := Decrypt(&bytes.Buffer{}, bytes.NewReader(bad), key); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other, _ := NewKey()
	if _, err := Decrypt(&bytes.Buffer{}, bytes.NewReader(blob), other); !errors.Is(err, ErrFormat) {
		t.Errorf("wrong key: %v", err)
	}
}

// A flag is refused even in a container that authenticates, as in decrypt.ts.
func TestUnknownFlag(t *testing.T) {
	key, _ := NewKey()
	aead, err := newGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	mj := []byte(`{"name":"a","type":"b"}`)
	header := make([]byte, HeaderLen)
	copy(header, magic)
	header[7] = Version
	binary.BigEndian.PutUint32(header[8:], ChunkSize)
	binary.BigEndian.PutUint32(header[24:], uint32(len(mj)+tagLen))
	build := func() []byte {
		b := aead.Seal(bytes.Clone(header), nonce(header[12:16], metaCounter), mj, metaAAD(header))
		return aead.Seal(b, nonce(header[12:16], 0), nil, chunkAAD(nil, header, 0, true))
	}
	if _, err := Decrypt(&bytes.Buffer{}, bytes.NewReader(build()), key); err != nil {
		t.Fatalf("control: %v", err)
	}
	header[31] = 1
	if _, err := Decrypt(&bytes.Buffer{}, bytes.NewReader(build()), key); !errors.Is(err, ErrFormat) {
		t.Errorf("flag accepted: %v", err)
	}
}

type sweepRows struct{ dead, marked []pgtype.UUID }

func (s *sweepRows) ExpireEncryptedShares(context.Context, pgtype.Timestamptz) error { return nil }
func (s *sweepRows) ListDeadEncryptedShares(context.Context, pgtype.Timestamptz) ([]pgtype.UUID, error) {
	return s.dead, nil
}
func (s *sweepRows) MarkEncryptedBlobDeleted(_ context.Context, id pgtype.UUID) error {
	s.marked = append(s.marked, id)
	return nil
}
func (s *sweepRows) EncryptedShareExists(context.Context, pgtype.UUID) (bool, error) {
	return true, nil
}

func TestSweepPassesAnUnremovableBlob(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	stuck, fine := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	// A non-empty directory cannot be removed, even by root.
	if err := os.MkdirAll(dir+"/"+BlobPath(stuck)+"/x", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/"+BlobPath(fine), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rows := &sweepRows{dead: []pgtype.UUID{stuck, fine}}
	removed, err := Sweep(context.Background(), rows, root, time.Now())
	if err == nil || removed != 1 || len(rows.marked) != 1 || rows.marked[0] != fine {
		t.Fatalf("removed %d, marked %v, err %v", removed, rows.marked, err)
	}
}

func TestSourceSizeChanged(t *testing.T) {
	key, _ := NewKey()
	for _, size := range []int64{4, 6} {
		if err := Encrypt(&bytes.Buffer{}, strings.NewReader("12345"), size, Meta{}, key); !errors.Is(err, ErrSizeChanged) {
			t.Errorf("size %d: %v", size, err)
		}
	}
}

func TestCode(t *testing.T) {
	c, err := NewCode()
	if err != nil || len(c) != 9 || c[4] != '-' {
		t.Fatalf("%q %v", c, err)
	}
	n, ok := NormalizeCode(c)
	if !ok || n != strings.ReplaceAll(c, "-", "") {
		t.Fatalf("normalize %q -> %q %v", c, n, ok)
	}
	if got, ok := NormalizeCode(" abcd efgh "); !ok || got != "ABCDEFGH" {
		t.Errorf("lower case: %q %v", got, ok)
	}
	if got, ok := NormalizeCode("oOiI-lL23"); !ok || got != "00111123" {
		t.Errorf("look-alikes: %q %v", got, ok)
	}
	for _, bad := range []string{"", "ABC", "ABCDEFGHJ", "ABCD-EFG!", "UUUUUUUU", strings.Repeat("-", 100)} {
		if _, ok := NormalizeCode(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestEffective(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		status string
		at     time.Time
		want   string
	}{
		{StatusSent, now.Add(time.Hour), StatusSent},
		{StatusOpened, now, StatusExpired},
		{StatusRevoked, now.Add(-time.Hour), StatusRevoked},
	} {
		if got := Effective(c.status, c.at, now); got != c.want {
			t.Errorf("%s: %s, want %s", c.status, got, c.want)
		}
	}
}

// TestWriteSample writes a blob and its key for checking a browser decryptor
// against this implementation; only with ENCSHARE_SAMPLE set to a directory.
func TestWriteSample(t *testing.T) {
	dir := os.Getenv("ENCSHARE_SAMPLE")
	if dir == "" {
		t.Skip("ENCSHARE_SAMPLE not set")
	}
	plain := make([]byte, 2*ChunkSize+12345)
	_, _ = rand.Read(plain)
	blob, key := seal(t, plain, Meta{Name: "sample señor.bin", Type: "application/octet-stream"})
	for name, b := range map[string][]byte{"plain": plain, "blob": blob, "key": []byte(EncodeKey(key))} {
		if err := os.WriteFile(dir+"/"+name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
