// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/preview"
)

// Content reads: downloadFile, previewFile, getFileThumbnail.
//
// The generated strict response types cannot set Content-Range, ETag or
// Content-Disposition and cannot honour Range, so these operations return
// their own response objects (any type with the Visit<Operation>Response
// method satisfies the generated interface). They serve with http.ServeContent
// behind a counting writer, which gives ranges, 206/416 and conditional
// requests for free, and lets the terminal audit event record what was sent.

// filesEvent builds a file event for a node with the project's client.
func filesEvent(ctx context.Context, typ string, out audit.Outcome, p files.Project, n files.Node, transfer string, opts ...auditlog.Option) *audit.Event {
	base := []auditlog.Option{
		auditlog.Client(p.ClientID), auditlog.Project(p.IDString()), auditlog.Object("file", ids.String(n.ID), n.Name),
		func(e *audit.Event) { e.ObjectPath, e.TransferID = n.Path, transfer },
	}
	return auditlog.New(ctx, typ, out, append(base, opts...)...)
}

// filesGate applies the scan gate to a node for a read. An administrator may
// override a hold (never for quarantined files) when override is set; the
// return reports whether the override was used.
func (s *Server) filesGate(ctx context.Context, n files.Node, override bool) (overridden bool, err error) {
	if s.d.Ext.Scan == nil {
		return false, unavailable()
	}
	dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
	if err != nil {
		return false, mapErr(err)
	}
	if dec.Allowed {
		return false, nil
	}
	if override && dec.Overridable {
		subj, err := s.subject(ctx)
		if err == nil && subj.User.Kind == authz.KindAdmin {
			return true, nil
		}
	}
	return false, &ProblemError{Status: http.StatusConflict, Code: dec.Reason}
}

// filesDisposition renders Content-Disposition with an ASCII fallback and an
// RFC 6266 / 5987 filename*.
func filesDisposition(kind, name string) string {
	var fb strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '%' || r == '/':
			fb.WriteByte('_')
		default:
			fb.WriteRune(r)
		}
	}
	var enc strings.Builder
	for _, b := range []byte(name) {
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', strings.IndexByte("!#$&+-.^_`|~", b) >= 0:
			enc.WriteByte(b)
		default:
			fmt.Fprintf(&enc, "%%%02X", b)
		}
	}
	return fmt.Sprintf("%s; filename=\"%s\"; filename*=UTF-8''%s", kind, fb.String(), enc.String())
}

func filesHardeningHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// filesCountWriter records the status and the bytes written by ServeContent.
type filesCountWriter struct {
	http.ResponseWriter
	status int
	n      int64
	err    error
}

func (c *filesCountWriter) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *filesCountWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	n, err := c.ResponseWriter.Write(b)
	c.n += int64(n)
	if err != nil && c.err == nil {
		c.err = err
	}
	return n, err
}

func (c *filesCountWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// filesServe is one audited read of a file's content.
type filesServe struct {
	s        *Server
	ctx      context.Context // request values, no cancellation: terminal events must be written
	file     *os.File
	node     files.Node
	proj     files.Project
	ctype    string
	dispKind string
	rangeH   string
	inm      string
	transfer string // empty: no transfer row or terminal event (previews)
}

func filesETag(n files.Node) string {
	if len(n.Sha256) > 0 {
		return fmt.Sprintf("\"%x\"", n.Sha256)
	}
	return fmt.Sprintf("\"%s-%d-%d\"", ids.String(n.ID), n.SizeBytes.Int64, n.ModifiedAt.Time.UnixNano())
}

// serve writes the response and the terminal audit event.
func (r *filesServe) serve(w http.ResponseWriter) error {
	defer r.file.Close()
	fi, err := r.file.Stat()
	if err != nil {
		r.finish(0, 0, 500, err)
		return err
	}
	h := w.Header()
	h.Set("Content-Type", r.ctype)
	h.Set("Content-Disposition", filesDisposition(r.dispKind, r.node.Name))
	h.Set("ETag", filesETag(r.node))
	filesHardeningHeaders(h)
	if r.dispKind == "inline" && strings.HasPrefix(r.ctype, "application/pdf") {
		// The preview page shows PDFs in an iframe with the browser's built-in
		// viewer, which Chromium refuses to run in a sandboxed document. So an
		// inline PDF (and only that) drops the sandbox directive and may be
		// framed by the portal's own pages; nosniff still forbids any HTML
		// reinterpretation. Every other response stays sandboxed and DENY.
		h.Set("Content-Security-Policy", "default-src 'none'; object-src 'self'; frame-ancestors 'self'")
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
	fake := &http.Request{Method: http.MethodGet, Header: http.Header{}}
	if r.rangeH != "" {
		fake.Header.Set("Range", r.rangeH)
	}
	if r.inm != "" {
		fake.Header.Set("If-None-Match", r.inm)
	}
	cw := &filesCountWriter{ResponseWriter: w}
	http.ServeContent(cw, fake, r.node.Name, fi.ModTime(), r.file)
	expected, _ := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	r.finish(cw.n, expected, cw.status, cw.err)
	return nil
}

// finish records the terminal state of a download transfer.
func (r *filesServe) finish(sent, expected int64, status int, werr error) {
	if r.transfer == "" {
		return
	}
	ctx := r.ctx
	state, typ, outcome, reason := "completed", "file.download.completed", audit.OutcomeSuccess, ""
	switch {
	case status == http.StatusNotModified:
	case status == http.StatusRequestedRangeNotSatisfiable:
		state, typ, outcome, reason = "failed", "file.download.failed", audit.OutcomeFailure, "range_not_satisfiable"
	case status != http.StatusOK && status != http.StatusPartialContent:
		state, typ, outcome, reason = "failed", "file.download.failed", audit.OutcomeFailure, "io_error"
	case werr != nil || sent < expected:
		state, typ, outcome, reason = "interrupted", "file.download.interrupted", audit.OutcomePartial, "client_gone"
	}
	opts := []auditlog.Option{auditlog.Meta("bytes", sent)}
	if outcome != audit.OutcomeSuccess {
		opts = append(opts, auditlog.Reason(reason))
	}
	ev := filesEvent(ctx, typ, outcome, r.proj, r.node, r.transfer, opts...)
	err := r.s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE app.transfers SET state=$2, bytes_transferred=$3, ended_at=now(), last_progress_at=now(), error=NULLIF($4,'') WHERE id=$1`,
			mustPGUUID(r.transfer), state, sent, reason); err != nil {
			return err
		}
		return r.s.writeAudit(ctx, tx, ev)
	})
	if err != nil {
		r.s.logger().Error("download terminal audit failed", "transfer", r.transfer, "err", err)
	}
}

func mustPGUUID(s string) [16]byte { return mustUUID(s) }

// filesBeginDownload commits file.download.started (and the transfer row, plus
// file.download.override_scan when a hold was overridden) BEFORE the first
// byte; a failure means nothing is served.
func (s *Server) filesBeginDownload(ctx context.Context, p files.Project, n files.Node, rangeH string, overridden bool) (string, error) {
	transfer := ids.New()
	u, _ := authn.UserFromContext(ctx)
	r := auditlog.FromContext(ctx)
	opts := []auditlog.Option{auditlog.Meta("size", n.SizeBytes.Int64)}
	if rangeH != "" {
		opts = append(opts, auditlog.Meta("byte_range", rangeH))
	}
	evs := []*audit.Event{}
	if overridden {
		evs = append(evs, filesEvent(ctx, "file.download.override_scan", audit.OutcomeSuccess, p, n, transfer,
			auditlog.Meta("scan_result", n.ScanStatus)))
	}
	evs = append(evs, filesEvent(ctx, "file.download.started", audit.OutcomeSuccess, p, n, transfer, opts...))
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var ip any
		if r.IP.IsValid() {
			ip = r.IP
		}
		var uid any
		if u != nil {
			uid = mustUUID(u.ID)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.transfers (id, direction, source, user_id, project_id, node_id, path, state, bytes_expected, started_at, last_progress_at, client_ip)
			VALUES ($1,'download','web',$2,$3,$4,$5,'started',$6, now(), now(), $7)`,
			mustUUID(transfer), uid, n.ProjectID.Bytes, n.ID.Bytes, n.Path, n.SizeBytes.Int64, ip); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, evs...)
	})
	return transfer, mapErr(err)
}

// filesOpenForRead opens the node's file, mapping a missing file to 404.
func (s *Server) filesOpenForRead(ctx context.Context, svc *files.Service, n files.Node) (*os.File, error) {
	f, _, err := svc.OpenFile(ctx, n.ID)
	if err != nil {
		return nil, filesErr(err)
	}
	return f, nil
}

// ---------------------------------------------------------------- downloadFile

type filesDownloadResponse struct{ *filesServe }

func (r filesDownloadResponse) VisitDownloadFileResponse(w http.ResponseWriter) error {
	return r.serve(w)
}

// DownloadFile implements GET /files/{node_id}/content.
func (s *Server) DownloadFile(ctx context.Context, req gen.DownloadFileRequestObject) (gen.DownloadFileResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" {
		return nil, errNotFound()
	}
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	override := req.Params.OverrideScan != nil && *req.Params.OverrideScan
	overridden, err := s.filesGate(ctx, n, override)
	if err != nil {
		return nil, err
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	f, err := s.filesOpenForRead(ctx, svc, n)
	if err != nil {
		return nil, err
	}
	rangeH, inm := "", ""
	if req.Params.Range != nil {
		rangeH = *req.Params.Range
	}
	if req.Params.IfNoneMatch != nil {
		inm = *req.Params.IfNoneMatch
	}
	transfer, err := s.filesBeginDownload(ctx, proj, n, rangeH, overridden)
	if err != nil {
		f.Close()
		return nil, err
	}
	kind := "attachment"
	if req.Params.Disposition != nil && *req.Params.Disposition == gen.DownloadFileParamsDispositionInline &&
		preview.Kind(n.MimeType.String, n.Name) != "none" {
		kind = "inline"
	}
	return filesDownloadResponse{&filesServe{s: s, ctx: context.WithoutCancel(ctx), file: f, node: n, proj: proj,
		ctype: "application/octet-stream", dispKind: kind, rangeH: rangeH, inm: inm, transfer: transfer}}, nil
}

// ---------------------------------------------------------------- previewFile

// filesPreviewGrants folds the many range requests of a viewer into one
// file.previewed event: a grant per (session, node) lives two minutes and is
// refreshed by each request.
var filesPreviewGrants = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

const filesPreviewGrantTTL = 2 * time.Minute

// filesPreviewGrant reports whether a live grant exists, creating or
// refreshing it.
func filesPreviewGrant(key string, now time.Time) (existed bool) {
	g := &filesPreviewGrants
	g.Lock()
	defer g.Unlock()
	if len(g.m) > 10000 {
		for k, t := range g.m {
			if now.After(t) {
				delete(g.m, k)
			}
		}
	}
	t, ok := g.m[key]
	g.m[key] = now.Add(filesPreviewGrantTTL)
	return ok && now.Before(t)
}

type filesPreviewResponse struct{ *filesServe }

func (r filesPreviewResponse) VisitPreviewFileResponse(w http.ResponseWriter) error {
	return r.serve(w)
}

// PreviewFile implements GET /files/{node_id}/preview.
//
// The CAD viewers read their bytes here too: looking at a drawing is a preview
// (file.previewed, no transfer row), not a download. Those bytes, and the .mtl
// material file an OBJ viewer reads from the same folder, are served opaque
// (application/octet-stream, nosniff, sandboxed).
func (s *Server) PreviewFile(ctx context.Context, req gen.PreviewFileRequestObject) (gen.PreviewFileResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" {
		return nil, errNotFound()
	}
	kind := preview.Kind(n.MimeType.String, n.Name)
	// .mtl is not a preview kind of its own (and is often sniffed as text/plain).
	if strings.EqualFold(path.Ext(n.Name), ".mtl") {
		kind = "material"
	}
	ctype := ""
	switch kind {
	case "cad2d", "model3d", "bim", "dwf", "material":
		ctype = "application/octet-stream"
	case "pdf":
		ctype = "application/pdf"
	case "image":
		ctype = strings.ToLower(n.MimeType.String)
	case "text":
		ctype = "text/plain; charset=utf-8"
	default:
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "preview_unsupported"}
	}
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	f, err := s.filesOpenForRead(ctx, svc, n)
	if err != nil {
		return nil, err
	}
	sess := auditlog.FromContext(ctx).SessionID
	if !filesPreviewGrant(sess+"|"+ids.String(n.ID), s.now()) {
		ev := filesEvent(ctx, "file.previewed", audit.OutcomeSuccess, proj, n, "")
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			f.Close()
			filesPreviewGrantDrop(sess + "|" + ids.String(n.ID))
			return nil, mapErr(err)
		}
	}
	rangeH, inm := "", ""
	if req.Params.Range != nil {
		rangeH = *req.Params.Range
	}
	if req.Params.IfNoneMatch != nil {
		inm = *req.Params.IfNoneMatch
	}
	return filesPreviewResponse{&filesServe{s: s, ctx: context.WithoutCancel(ctx), file: f, node: n, proj: proj,
		ctype: ctype, dispKind: "inline", rangeH: rangeH, inm: inm}}, nil
}

func filesPreviewGrantDrop(key string) {
	g := &filesPreviewGrants
	g.Lock()
	delete(g.m, key)
	g.Unlock()
}

// ---------------------------------------------------------------- thumbnail

type filesThumbResponse struct {
	data  []byte
	ctype string
	inm   string
	mod   time.Time
	etag  string
}

func (r filesThumbResponse) VisitGetFileThumbnailResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", r.ctype)
	h.Set("ETag", r.etag)
	filesHardeningHeaders(h)
	h.Set("Cache-Control", "private, max-age=3600")
	fake := &http.Request{Method: http.MethodGet, Header: http.Header{}}
	if r.inm != "" {
		fake.Header.Set("If-None-Match", r.inm)
	}
	http.ServeContent(w, fake, "", r.mod, bytes.NewReader(r.data))
	return nil
}

// GetFileThumbnail implements GET /files/{node_id}/thumbnail.
func (s *Server) GetFileThumbnail(ctx context.Context, req gen.GetFileThumbnailRequestObject) (gen.GetFileThumbnailResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" {
		return nil, errNotFound()
	}
	size := 256
	if v := req.Params.Variant; v != nil {
		switch *v {
		case gen.GetFileThumbnailParamsVariantSmall:
			size = 128
		case gen.GetFileThumbnailParamsVariantMedium:
			size = 256
		case gen.GetFileThumbnailParamsVariantLarge:
			size = 512
		default:
			return nil, validation("variant", "invalid", "Unknown thumbnail size")
		}
	}
	if preview.Kind(n.MimeType.String, n.Name) != "image" || svc.FS == nil {
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "preview_unsupported"}
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("m%d-%d", n.SizeBytes.Int64, n.ModifiedAt.Time.UnixNano())
	if len(n.Sha256) > 0 {
		key = fmt.Sprintf("%x", n.Sha256)
	}
	pv := &preview.Previewer{Root: svc.FS.Root()}
	data, ctype, err := pv.Thumbnail(ctx, ids.String(n.ID), key, size, func() (io.ReadCloser, error) {
		f, _, err := svc.OpenFile(ctx, n.ID)
		return f, err
	})
	if err != nil {
		switch {
		case errors.Is(err, preview.ErrUnsupported), errors.Is(err, preview.ErrTooLarge):
			return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "preview_unsupported"}
		}
		return nil, filesErr(err)
	}
	inm := ""
	if req.Params.IfNoneMatch != nil {
		inm = *req.Params.IfNoneMatch
	}
	return filesThumbResponse{data: data, ctype: ctype, inm: inm, mod: n.ModifiedAt.Time,
		etag: fmt.Sprintf("\"t-%s-%d\"", key, size)}, nil
}
