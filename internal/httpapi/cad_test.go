// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
	"github.com/paulmataruso/easyftp/internal/cadpreview"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/rvt/rvttest"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const cadDXF = "0\nSECTION\n2\nENTITIES\n0\nENDSEC\n0\nEOF\n"

// cadRunner is the worker's runner with a stand-in for the sidecar, which
// answers each drawing with cadDXF, or fails it when its bytes say "broken".
func cadRunner(t *testing.T, w *filesWorld) (run func() bool, socket string) {
	t.Helper()
	socket = filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "broken") {
			rw.WriteHeader(422)
			_, _ = io.WriteString(rw, `{"code":"`+cadconvert.CodeFailed+`"}`)
			return
		}
		_, _ = io.WriteString(rw, cadDXF)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	r := &cadpreview.Runner{Jobs: sqlc.New(w.e.pool), Sidecar: cadpreview.NewClient(socket), Open: w.svc.OpenFile,
		Root: w.svc.FS.Root()}
	return func() bool {
		ran, err := r.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}, socket
}

func TestCadPreviewConversion(t *testing.T) {
	w := filesSeed(t, false)
	t.Cleanup(func() { _, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app.cad_jobs") })
	run, _ := cadRunner(t, w)
	c := w.cMasterA
	f := w.put(w.projA, "/plan.dwg", "AC1015 drawing")
	base := "/files/" + fid(f.ID) + "/cad-preview"
	state := func(path string) gen.CadPreview {
		t.Helper()
		rec := c.do("GET", path, nil)
		expect(t, rec, 200, "")
		return filesDecode[gen.CadPreview](t, rec)
	}
	jobs := func() int { return w.e.count(`SELECT count(*) FROM app.cad_jobs`) }

	expect(t, c.do("GET", base+"/content", nil), 409, "cad_preview_not_ready")
	if s := state(base); s.Status != "pending" || s.RetryAfterSeconds == nil {
		t.Fatalf("first: %+v", s)
	}
	if s := state(base); s.Status != "pending" || jobs() != 1 {
		t.Fatalf("second: %+v, %d jobs", s, jobs())
	}
	if !run() || run() {
		t.Fatal("expected exactly one job")
	}
	if s := state(base); s.Status != "ready" || s.Detail != nil {
		t.Fatalf("after run: %+v", s)
	}
	for range 2 {
		rec := c.do("GET", base+"/content", nil)
		expect(t, rec, 200, "")
		h := rec.Header()
		if rec.Body.String() != cadDXF || h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || !strings.Contains(h.Get("Content-Disposition"), "plan.dwg.dxf") {
			t.Fatalf("content: %v %q", h, rec.Body)
		}
	}
	if w.audits("file.previewed") != 1 || w.audits("file.download.started") != 0 ||
		w.e.count(`SELECT count(*) FROM app.transfers WHERE project_id=$1 AND direction='download'`, w.projA) != 0 {
		t.Fatal("want one preview event and no download")
	}
	// The raw file is not a viewer file.
	expect(t, c.do("GET", "/files/"+fid(f.ID)+"/preview", nil), 415, "preview_unsupported")

	// A pruned cache file is converted again.
	if err := w.svc.FS.Root().Remove(cadpreview.CachePath(ids.String(f.ID), cadpreview.ContentKey(f))); err != nil {
		t.Fatal(err)
	}
	expect(t, c.do("GET", base+"/content", nil), 409, "cad_preview_not_ready")
	if s := state(base); s.Status != "pending" || jobs() != 1 {
		t.Fatalf("after prune: %+v", s)
	}
	run()
	expect(t, c.do("GET", base+"/content", nil), 200, "")

	// A file the converter cannot read stays failed.
	bad := w.put(w.projA, "/bad.dgn", "broken")
	badBase := "/files/" + fid(bad.ID) + "/cad-preview"
	state(badBase)
	run()
	for range 2 {
		if s := state(badBase); s.Status != "failed" || s.Detail == nil || *s.Detail != cadconvert.CodeFailed {
			t.Fatalf("bad: %+v", s)
		}
	}

	// Download permission, and only DWG and DGN.
	up := mkFilesProject(t, w, "cadup", w.clientA, "upload_only")
	u := w.put(up, "/u.dwg", "AC1015")
	expect(t, c.do("GET", "/files/"+fid(u.ID)+"/cad-preview", nil), 404, "not_found")
	expect(t, w.cMstB.do("GET", base, nil), 404, "not_found")
	expect(t, w.cMstB.do("GET", base+"/content", nil), 404, "not_found")
	txt := w.put(w.projA, "/a.txt", "x")
	expect(t, c.do("GET", "/files/"+fid(txt.ID)+"/cad-preview", nil), 415, "preview_unsupported")
}

// A sidecar that cannot be reached fails the job after retries, and a later
// request queues it again.
func TestCadPreviewConverterDown(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	t.Cleanup(func() { _, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app.cad_jobs") })
	f := w.put(w.projA, "/plan.dwg", "AC1015")
	base := "/files/" + fid(f.ID) + "/cad-preview"
	expect(t, w.cMasterA.do("GET", base, nil), 200, "")
	r := &cadpreview.Runner{Jobs: sqlc.New(w.e.pool), Sidecar: cadpreview.NewClient(filepath.Join(t.TempDir(), "none.sock")),
		Open: w.svc.OpenFile, Root: w.svc.FS.Root()}
	for range 3 {
		if _, err := w.e.pool.Exec(ctx, `UPDATE app.cad_jobs SET next_attempt_at = now()`); err != nil {
			t.Fatal(err)
		}
		if ran, err := r.RunOnce(ctx); err != nil || !ran {
			t.Fatal(ran, err)
		}
	}
	s := filesDecode[gen.CadPreview](t, w.cMasterA.do("GET", base, nil))
	if s.Status != "failed" || *s.Detail != cadpreview.CodeUnavailable {
		t.Fatalf("%+v", s)
	}
	if _, err := w.e.pool.Exec(ctx, `UPDATE app.cad_jobs SET finished_at = $1`, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s := filesDecode[gen.CadPreview](t, w.cMasterA.do("GET", base, nil)); s.Status != "pending" {
		t.Fatalf("not queued again: %+v", s)
	}
}

func TestCadScanGate(t *testing.T) {
	w := filesSeed(t, true)
	for _, name := range []string{"/held.dwg", "/held.rvt"} {
		f := w.put(w.projA, name, "AC1015")
		paths := []string{"/cad-preview", "/cad-preview/content"}
		if strings.HasSuffix(name, "rvt") {
			paths = []string{"/cad-info", "/cad-info/thumbnail"}
		}
		for _, p := range paths {
			expect(t, w.cMasterA.do("GET", "/files/"+fid(f.ID)+p, nil), 409, "scan_pending")
		}
	}
	if w.audits("file.previewed") != 0 || w.e.count(`SELECT count(*) FROM app.cad_jobs`) != 0 {
		t.Fatal("a held file was previewed or queued")
	}
}

func TestCadInfo(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	f := w.put(w.projA, "/tower.rvt", string(rvttest.File(rvttest.Info("Format: 2024\r\nBuild: 20230308_1635(x64)", true), rvttest.Preview(32, 16))))
	rec := c.do("GET", "/files/"+fid(f.ID)+"/cad-info", nil)
	expect(t, rec, 200, "")
	info := filesDecode[gen.CadInfo](t, rec)
	if !info.Readable || !info.HasThumbnail || info.Version == nil || *info.Version != "2024" || info.Format != gen.Rvt {
		t.Fatalf("%s", rec.Body)
	}
	rec = c.do("GET", "/files/"+fid(f.ID)+"/cad-info/thumbnail", nil)
	expect(t, rec, 200, "")
	if rec.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(rec.Body.String(), "\x89PNG") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(rec.Header())
	}
	if w.audits("file.previewed") != 1 || w.audits("file.download.started") != 0 {
		t.Fatal("want one preview event and no download")
	}

	junk := w.put(w.projA, "/junk.rvt", "not revit")
	rec = c.do("GET", "/files/"+fid(junk.ID)+"/cad-info", nil)
	expect(t, rec, 200, "")
	if info := filesDecode[gen.CadInfo](t, rec); info.Readable || info.HasThumbnail {
		t.Fatalf("junk: %s", rec.Body)
	}
	expect(t, c.do("GET", "/files/"+fid(junk.ID)+"/cad-info/thumbnail", nil), 404, "not_found")
	expect(t, w.cMstB.do("GET", "/files/"+fid(f.ID)+"/cad-info", nil), 404, "not_found")
}
