// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// upFileNode loads a file node and authorises permission need at its folder
// (the node's own path decides, so folder rules apply). Any failure is 404.
func (s *Server) upFileNode(ctx context.Context, nodeID gen.Uuid, need authz.PermSet) (*files.Service, files.Node, authz.Decision, error) {
	svc, err := s.upFiles()
	if err != nil {
		markDecided(ctx)
		return nil, files.Node{}, authz.Decision{}, err
	}
	n, err := svc.Get(ctx, pgtype.UUID{Bytes: nodeID, Valid: true})
	if err != nil || n.Kind != "file" {
		markDecided(ctx)
		return nil, files.Node{}, authz.Decision{}, errNotFound()
	}
	d, err := s.authz.RequireProject(ctx, ids.String(n.ProjectID), n.Path, need)
	if err != nil {
		return nil, files.Node{}, authz.Decision{}, err
	}
	return svc, n, d, nil
}

func upHex(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	h := fmt.Sprintf("%x", b)
	return &h
}

// ListFileVersions implements GET /files/{node_id}/versions.
func (s *Server) ListFileVersions(ctx context.Context, req gen.ListFileVersionsRequestObject) (gen.ListFileVersionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.UploadsNodeVersionRows(ctx, n.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	users := s.upNewUsers()
	uids := []pgtype.UUID{n.ModifiedBy}
	for _, r := range rows {
		uids = append(uids, r.CreatedBy)
	}
	users.load(ctx, uids...)
	size := int64(0)
	if n.SizeBytes.Valid {
		size = n.SizeBytes.Int64
	}
	cur := gen.FileVersion{
		CreatedAt: upTS(n.ModifiedAt), CreatedBy: users.ref(n.ModifiedBy), Id: upUUID(n.ID), IsCurrent: true, NodeId: upUUID(n.ID),
		Sha256: upHex(n.Sha256), SizeBytes: size, VersionNumber: int(n.VersionNo),
	}
	if n.ModifiedVia.Valid {
		cur.CreatedVia = upChannel(n.ModifiedVia.String)
	}
	out := gen.FileVersionList{Items: []gen.FileVersion{cur}}
	for _, r := range rows {
		v := gen.FileVersion{
			CreatedAt: upTS(r.CreatedAt), CreatedBy: users.ref(r.CreatedBy), Id: upUUID(r.ID), NodeId: upUUID(r.NodeID),
			Sha256: upHex(r.Sha256), SizeBytes: r.SizeBytes, VersionNumber: int(r.VersionNumber),
		}
		if r.CreatedVia.Valid {
			v.CreatedVia = upChannel(r.CreatedVia.String)
		}
		if r.PurgeAfter.Valid {
			t := upTS(r.PurgeAfter)
			v.PurgeAfter = &t
		}
		out.Items = append(out.Items, v)
	}
	return gen.ListFileVersions200JSONResponse(out), nil
}

// RestoreFileVersion implements POST /files/{node_id}/versions/{version_id}/restore.
func (s *Server) RestoreFileVersion(ctx context.Context, req gen.RestoreFileVersionRequestObject) (gen.RestoreFileVersionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, d, err := s.upFileNode(ctx, req.NodeId, authz.PermOverwrite)
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if req.VersionId == req.NodeId {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "version_current"}
	}
	node, err := svc.RestoreVersion(ctx, upActor(ctx), n.ID, pgtype.UUID{Bytes: req.VersionId, Valid: true})
	if err != nil {
		return nil, upErr(err)
	}
	users := s.upNewUsers()
	users.load(ctx, node.CreatedBy, node.ModifiedBy)
	return gen.RestoreFileVersion200JSONResponse(upNodeDTO(node, d.Permissions, users)), nil
}

// PurgeFileVersion implements DELETE /files/{node_id}/versions/{version_id}.
func (s *Server) PurgeFileVersion(ctx context.Context, req gen.PurgeFileVersionRequestObject) (gen.PurgeFileVersionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapFilesAccessAll); err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	n, err := svc.Get(ctx, pgtype.UUID{Bytes: req.NodeId, Valid: true})
	if err != nil || n.Kind != "file" {
		return nil, errNotFound()
	}
	if req.VersionId == req.NodeId {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "version_current"}
	}
	vid := pgtype.UUID{Bytes: req.VersionId, Valid: true}
	v, err := s.q.UploadsVersionOfNode(ctx, sqlc.UploadsVersionOfNodeParams{ID: vid, NodeID: n.ID})
	if err != nil || v.PurgedAt.Valid {
		return nil, errNotFound()
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if err := svc.PurgeVersion(ctx, upActor(ctx), vid); err != nil {
		return nil, upErr(err)
	}
	return gen.PurgeFileVersion204Response{}, nil
}

// ------------------------------------------------------------------ download

// upVersionDownload is the streaming response of downloadFileVersion. It
// serves the file with http.ServeContent (Range, If-Range, conditional
// requests) and closes the Pattern C transfer afterwards.
type upVersionDownload struct {
	f interface {
		io.ReadSeeker
		io.Closer
	}
	name   string
	mtime  time.Time
	rng    string
	finish func(bytes int64, expected int64, status int)
}

// upAttachment builds an RFC 6266 Content-Disposition with filename and filename*.
func upAttachment(name string) string {
	ascii := make([]rune, 0, len(name))
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '%' {
			r = '_'
		}
		ascii = append(ascii, r)
	}
	return `attachment; filename="` + string(ascii) + `"; filename*=UTF-8''` + strings.ReplaceAll(url.PathEscape(name), "+", "%2B")
}

type upCountingWriter struct {
	http.ResponseWriter
	n      int64
	status int
}

func (w *upCountingWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *upCountingWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.n += int64(n)
	return n, err
}

// VisitDownloadFileVersionResponse implements gen.DownloadFileVersionResponseObject.
func (r upVersionDownload) VisitDownloadFileVersionResponse(w http.ResponseWriter) error {
	defer r.f.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", upAttachment(r.name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	cw := &upCountingWriter{ResponseWriter: w}
	fake := &http.Request{Method: http.MethodGet, Header: http.Header{}}
	if r.rng != "" {
		fake.Header.Set("Range", r.rng)
	}
	http.ServeContent(cw, fake, r.name, r.mtime, r.f)
	expected, _ := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	r.finish(cw.n, expected, cw.status)
	return nil
}

// DownloadFileVersion implements GET /files/{node_id}/versions/{version_id}/content.
// The version id of the current content is the node id.
func (s *Server) DownloadFileVersion(ctx context.Context, req gen.DownloadFileVersionRequestObject) (gen.DownloadFileVersionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if s.d.Ext.Scan != nil {
		dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
		if err != nil {
			return nil, mapErr(err)
		}
		if !dec.Allowed {
			return nil, &ProblemError{Status: http.StatusConflict, Code: dec.Reason}
		}
	}
	var (
		f interface {
			io.ReadSeeker
			io.Closer
		}
		mtime time.Time
		size  int64
		vid   string
	)
	if req.VersionId == req.NodeId {
		of, node, err := svc.OpenFile(ctx, n.ID)
		if err != nil {
			return nil, upErr(err)
		}
		f, mtime, size = of, node.ModifiedAt.Time, node.SizeBytes.Int64
	} else {
		of, v, err := svc.OpenVersion(ctx, pgtype.UUID{Bytes: req.VersionId, Valid: true})
		if err != nil {
			return nil, upErr(err)
		}
		if v.NodeID != n.ID {
			_ = of.Close()
			return nil, errNotFound()
		}
		f, mtime, size, vid = of, v.CreatedAt.Time, v.SizeBytes, ids.String(v.ID)
	}
	pr, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		_ = f.Close()
		return nil, upErr(err)
	}
	rng := ""
	if req.Params.Range != nil {
		rng = *req.Params.Range
	}
	p, _ := s.requireSession(ctx)
	uid, _ := ids.Parse(p.User.ID)
	tid := ids.NewUUID()
	ip := auditlog.FromContext(ctx).IP
	ev := func(typ string, out audit.Outcome, meta map[string]any) *audit.Event {
		opts := []auditlog.Option{
			auditlog.Project(pr.IDString()), auditlog.Client(pr.ClientID), auditlog.Object("file", ids.String(n.ID), n.Name),
			func(e *audit.Event) { e.ObjectPath, e.TransferID = n.Path, ids.String(tid) },
		}
		for k, v := range meta {
			opts = append(opts, auditlog.Meta(k, v))
		}
		return auditlog.New(ctx, typ, out, opts...)
	}
	startMeta := map[string]any{"bytes": size}
	if vid != "" {
		startMeta["version_id"] = vid
	}
	if rng != "" {
		startMeta["byte_range"] = rng
	}
	// file.download.started is committed before the first byte (Pattern C).
	err = s.tx(ctx, func(tx pgx.Tx) error {
		ins := sqlc.UploadsInsertTransferParams{ID: tid, Direction: "download", Source: "web", UserID: uid, ProjectID: n.ProjectID, NodeID: n.ID,
			Path: n.Path, BytesExpected: pgtype.Int8{Int64: size, Valid: true}}
		if ip.IsValid() {
			ins.ClientIp = &ip
		}
		if err := sqlc.New(tx).UploadsInsertTransfer(ctx, ins); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, ev("file.download.started", audit.OutcomeSuccess, startMeta))
	})
	if err != nil {
		_ = f.Close()
		return nil, mapErr(err)
	}
	finish := func(sent, expected int64, status int) {
		bg := context.WithoutCancel(ctx)
		typ, out, state := "file.download.completed", audit.OutcomeSuccess, "completed"
		meta := map[string]any{"bytes": sent, "bytes_sent": sent}
		if vid != "" {
			meta["version_id"] = vid
		}
		switch {
		case status >= 400 || status == 0:
			typ, out, state = "file.download.failed", audit.OutcomeFailure, "failed"
		case sent < expected:
			typ, out, state = "file.download.interrupted", audit.OutcomePartial, "interrupted"
		}
		e := ev(typ, out, meta)
		if out == audit.OutcomeFailure {
			e.FailureReason = "io_error"
		}
		werr := s.tx(bg, func(tx pgx.Tx) error {
			if err := sqlc.New(tx).UploadsEndTransfer(bg, sqlc.UploadsEndTransferParams{ID: tid, State: state,
				Bytes: pgtype.Int8{Int64: sent, Valid: true}}); err != nil {
				return err
			}
			return s.writeAudit(bg, tx, e)
		})
		if werr != nil {
			s.logger().Error("download completion not audited", "err", werr)
		}
	}
	return upVersionDownload{f: f, name: n.Name, mtime: mtime, rng: rng, finish: finish}, nil
}
