// SPDX-License-Identifier: AGPL-3.0-only

package scan_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/filestest"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/scan"
)

var ctx = context.Background()

// fakeClamd speaks enough of the clamd protocol for the client: zPING and zINSTREAM
// with a size limit; it flags any stream containing the EICAR string.
func fakeClamd(t *testing.T, limit int, mode string) (addr string, conns *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	conns = new(atomic.Int32)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer c.Close()
				cmd := make([]byte, 0, 16)
				b := make([]byte, 1)
				for {
					if _, err := c.Read(b); err != nil {
						return
					}
					if b[0] == 0 {
						break
					}
					cmd = append(cmd, b[0])
				}
				switch string(cmd) {
				case "zPING":
					_, _ = c.Write([]byte("PONG\x00"))
				case "zINSTREAM":
					if mode == "garbage" {
						_, _ = c.Write([]byte("what is this\x00"))
						return
					}
					var data []byte
					for {
						var h [4]byte
						if _, err := io.ReadFull(c, h[:]); err != nil {
							return
						}
						n := binary.BigEndian.Uint32(h[:])
						if n == 0 {
							break
						}
						chunk := make([]byte, n)
						if _, err := io.ReadFull(c, chunk); err != nil {
							return
						}
						data = append(data, chunk...)
						if limit > 0 && len(data) > limit {
							_, _ = c.Write([]byte("INSTREAM size limit exceeded. ERROR\x00"))
							return
						}
					}
					switch {
					case mode == "error":
						_, _ = c.Write([]byte("stream: lstat() failed. ERROR\x00"))
					case bytes.Contains(data, scan.EICAR):
						_, _ = c.Write([]byte("stream: Win.Test.EICAR_HDB-1 FOUND\x00"))
					default:
						_, _ = c.Write([]byte("stream: OK\x00"))
					}
				default:
					_, _ = c.Write([]byte("UNKNOWN COMMAND\x00"))
				}
			}()
		}
	}()
	return l.Addr().String(), conns
}

func TestClamdClientAgainstFakeServer(t *testing.T) {
	addr, _ := fakeClamd(t, 1<<20, "")
	c := &scan.Client{Addr: addr, ChunkSize: 1000}
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	clean := bytes.Repeat([]byte("clean data "), 50_000) // multi-chunk
	r, err := c.Scan(ctx, bytes.NewReader(clean))
	if err != nil || r.Infected {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = c.Scan(ctx, io.MultiReader(bytes.NewReader([]byte("prefix")), bytes.NewReader(scan.EICAR)))
	if err != nil || !r.Infected || r.Signature != "Win.Test.EICAR_HDB-1" {
		t.Fatalf("EICAR: %+v %v", r, err)
	}
	r, err = c.Scan(ctx, bytes.NewReader(nil))
	if err != nil || r.Infected {
		t.Fatalf("empty: %+v %v", r, err)
	}
	// size limit: clamd answers and hangs up while the client is still writing
	addr2, _ := fakeClamd(t, 10_000, "")
	c2 := &scan.Client{Addr: addr2, ChunkSize: 4096}
	if _, err := c2.Scan(ctx, bytes.NewReader(bytes.Repeat([]byte("x"), 5<<20))); !errors.Is(err, scan.ErrSizeLimit) {
		t.Fatalf("want size limit, got %v", err)
	}
	addr3, _ := fakeClamd(t, 0, "error")
	if _, err := (&scan.Client{Addr: addr3}).Scan(ctx, strings.NewReader("x")); !errors.Is(err, scan.ErrScanner) {
		t.Fatalf("want scanner error, got %v", err)
	}
	addr4, _ := fakeClamd(t, 0, "garbage")
	if _, err := (&scan.Client{Addr: addr4}).Scan(ctx, strings.NewReader("x")); !errors.Is(err, scan.ErrScanner) {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := (&scan.Client{Addr: "127.0.0.1:1"}).Scan(ctx, strings.NewReader("x")); err == nil {
		t.Fatal("connection refused not reported")
	}
	// a cancelled context aborts a scan
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Scan(cctx, strings.NewReader("x")); err == nil {
		t.Fatal("cancelled context accepted")
	}
}

func TestParseReply(t *testing.T) {
	for in, want := range map[string]bool{"stream: OK": false, "stream: Eicar-Test-Signature FOUND": true} {
		r, err := scan.ParseReply(in)
		if err != nil || r.Infected != want {
			t.Errorf("%q: %+v %v", in, r, err)
		}
	}
	if _, err := scan.ParseReply("INSTREAM size limit exceeded. ERROR"); !errors.Is(err, scan.ErrSizeLimit) {
		t.Error(err)
	}
}

type stubEngine struct {
	res   scan.Result
	err   error
	calls atomic.Int32
}

func (s *stubEngine) Scan(_ context.Context, r io.Reader) (scan.Result, error) {
	s.calls.Add(1)
	b, _ := io.ReadAll(r)
	if s.err != nil {
		return scan.Result{}, s.err
	}
	if bytes.Contains(b, scan.EICAR) {
		return scan.Result{Infected: true, Signature: "Eicar-Test-Signature"}, nil
	}
	return s.res, nil
}
func (s *stubEngine) Ping(context.Context) error { return nil }

func TestScanFlowCleanInfectedAndGate(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	addr, _ := fakeClamd(t, 0, "")
	sc := &scan.Scanner{Files: e.Svc, Engine: &scan.Client{Addr: addr}}
	gate := &scan.Gate{DB: e.Pool, Settings: files.StaticSettings(*e.Settings)}

	good := e.MustUpload(p, "/good.txt", "harmless")
	bad := e.MustUpload(p, "/bad.com", string(scan.EICAR))
	if good.ScanStatus != "pending" {
		t.Fatalf("scan status %q", good.ScanStatus)
	}
	// hold-until-scanned (D9): pending files are blocked
	if ok, err := gate.Allowed(ctx, p.ID, "/good.txt"); err != nil || ok {
		t.Fatalf("pending file allowed: %v %v", ok, err)
	}
	if d, _ := gate.Check(ctx, p.ID, "/good.txt"); d.Reason != "scan_pending" || !d.Overridable {
		t.Fatalf("%+v", d)
	}
	if ok, _ := gate.Allowed(ctx, p.ID, "/not-indexed-yet.txt"); ok {
		t.Fatal("unindexed file allowed under hold")
	}
	n, err := sc.RunBatch(ctx)
	if err != nil || n != 2 {
		t.Fatalf("processed %d: %v", n, err)
	}
	g, _ := e.Svc.Get(ctx, good.ID)
	if g.ScanStatus != "clean" || !g.ScannedAt.Valid {
		t.Fatalf("%+v", g.ScanStatus)
	}
	if ok, _ := gate.Allowed(ctx, p.ID, "/good.txt"); !ok {
		t.Fatal("clean file blocked")
	}
	if e.Events(p, "file.scan.completed") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	// infected: quarantined
	if _, err := e.Svc.Get(ctx, bad.ID); files.Code(err) != files.CodeNotFound {
		t.Fatal("infected node still in the index")
	}
	if e.Exists(p, "/bad.com") {
		t.Fatal("infected file still in the live tree")
	}
	qs, _, _ := e.Svc.ListQuarantine(ctx, p.ID, "", 10)
	if len(qs) != 1 || qs[0].Signature != "Win.Test.EICAR_HDB-1" {
		t.Fatalf("%+v", qs)
	}
	qf := filepath.Join(e.Root, "quarantine", ids.String(qs[0].StorageKey))
	if b, err := os.ReadFile(qf); err != nil || !bytes.Equal(b, scan.EICAR) {
		t.Fatal("quarantine file", err)
	}
	if e.Events(p, "security.malware.detected") != 1 || e.Events(p, "security.file.quarantined") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	if d, _ := gate.Check(ctx, p.ID, "/bad.com"); d.Allowed || d.Reason != "quarantined" || d.Overridable {
		t.Fatalf("%+v", d)
	}
	u, _ := e.Q.GetUsage(ctx, p.ID)
	if u.QuarantineBytes != int64(len(scan.EICAR)) || u.LiveFiles != 1 {
		t.Fatalf("%+v", u)
	}
	// admin release: back in place, scan skipped, audited
	n2, err := e.Svc.ReleaseQuarantine(ctx, e.Actor, qs[0].ID, pgtype.UUID{}, "")
	if err != nil || n2.ScanStatus != "skipped" || e.Read(p, "/bad.com") != string(scan.EICAR) {
		t.Fatalf("%+v %v", n2, err)
	}
	if e.Events(p, "security.file.released") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	if ok, _ := gate.Allowed(ctx, p.ID, "/bad.com"); !ok {
		t.Fatal("released file blocked")
	}
	// purge path
	if _, err := e.Upload(p, "/bad2.com", scan.EICAR, files.ConflictFail); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.RunBatch(ctx); err != nil {
		t.Fatal(err)
	}
	qs, _, _ = e.Svc.ListQuarantine(ctx, p.ID, "", 10)
	if len(qs) != 1 {
		t.Fatal(qs)
	}
	if err := e.Svc.PurgeQuarantine(ctx, e.Actor, qs[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.Root, "quarantine", ids.String(qs[0].StorageKey))); err == nil {
		t.Fatal("quarantine file not purged")
	}
}

func TestScanErrorsRetryThenError(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	e.Settings.ScanMaxAttempts = 2
	eng := &stubEngine{err: errors.New("clamd down")}
	sc := &scan.Scanner{Files: e.Svc, Engine: eng}
	f := e.MustUpload(p, "/x.txt", "x")
	if n, _ := sc.RunBatch(ctx); n != 1 {
		t.Fatal(n)
	}
	g, _ := e.Svc.Get(ctx, f.ID)
	if g.ScanStatus != "pending" || g.ScanAttempts != 1 || !g.ScanNextAt.Valid || !g.ScanNextAt.Time.After(time.Now()) {
		t.Fatalf("after 1st failure: %+v", g)
	}
	if n, _ := sc.RunBatch(ctx); n != 0 {
		t.Fatalf("backoff not honoured: %d", n)
	}
	if _, err := e.Pool.Exec(ctx, "UPDATE app.file_nodes SET scan_next_at = now() - interval '1 second' WHERE id = $1", f.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = sc.RunBatch(ctx)
	g, _ = e.Svc.Get(ctx, f.ID)
	if g.ScanStatus != "error" {
		t.Fatalf("after max attempts: %+v", g.ScanStatus)
	}
	if e.Events(p, "system.job.failed") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	gate := &scan.Gate{DB: e.Pool, Settings: files.StaticSettings(*e.Settings)}
	if d, _ := gate.Check(ctx, p.ID, "/x.txt"); d.Allowed || d.Reason != "scan_error" {
		t.Fatalf("%+v", d)
	}
	// admin rescan once clamd is back
	eng.err = nil
	if err := e.Svc.RequeueScan(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = sc.RunBatch(ctx)
	if g, _ = e.Svc.Get(ctx, f.ID); g.ScanStatus != "clean" {
		t.Fatalf("%s", g.ScanStatus)
	}
}

func TestScanOversizeContentChangeAndDisabled(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	e.Settings.MaxScanBytes = 5
	eng := &stubEngine{}
	sc := &scan.Scanner{Files: e.Svc, Engine: eng}
	big := e.MustUpload(p, "/big.bin", "0123456789")
	_, _ = sc.RunBatch(ctx)
	if g, _ := e.Svc.Get(ctx, big.ID); g.ScanStatus != "skipped" || eng.calls.Load() != 0 {
		t.Fatalf("oversize: %s calls=%d", g.ScanStatus, eng.calls.Load())
	}
	if e.Events(p, "file.scan.skipped") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	// replaced content while a scan result is in flight is not marked clean
	e.Settings.MaxScanBytes = 1 << 20
	f := e.MustUpload(p, "/r.txt", "v1")
	ok, err := e.Svc.CompleteScan(ctx, f.ID, "clean", []byte("different-hash-different-hash---"), "t", "")
	if err != nil || ok {
		t.Fatalf("stale scan applied: %v %v", ok, err)
	}
	// AV switched off: pending files are released as skipped without calling clamd
	e.Settings.ClamEnabled, e.Settings.HoldUntilScanned = false, false
	_, _ = sc.RunBatch(ctx)
	if g, _ := e.Svc.Get(ctx, f.ID); g.ScanStatus != "skipped" || eng.calls.Load() != 0 {
		t.Fatalf("%s", g.ScanStatus)
	}
	n := e.MustUpload(p, "/after.txt", "x")
	if n.ScanStatus != "skipped" {
		t.Fatalf("ClamAV off => skipped, got %s", n.ScanStatus)
	}
	gate := &scan.Gate{DB: e.Pool, Settings: files.StaticSettings(*e.Settings)}
	if ok, _ := gate.Allowed(ctx, p.ID, "/after.txt"); !ok {
		t.Fatal("blocked with AV off")
	}
	if ok, _ := gate.Allowed(ctx, p.ID, "/nowhere.txt"); !ok {
		t.Fatal("hold off must allow unknown paths")
	}
}
