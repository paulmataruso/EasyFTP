// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// CAD files the browser cannot read itself. DWG and DGN are converted to DXF by
// the worker (internal/cadpreview); this half queues the job, reports it and
// serves the cached result. RVT shows its version and embedded preview image
// (internal/rvt). Both are previews: download permission, the scan gate, one
// file.previewed event and no transfer row, like previewFile.

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/cadconvert"
	"github.com/paulmataruso/easyftp/internal/cadpreview"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/preview"
	"github.com/paulmataruso/easyftp/internal/rvt"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	// cadRetryAfter is how soon a passing failure is queued again.
	cadRetryAfter = time.Minute
	cadPollAfter  = 2 // seconds
)

// rvtSlots bounds how many Revit files are parsed at once (memory).
var rvtSlots = make(chan struct{}, 2)

// cadOpen loads a file node of the wanted preview kind that the caller may read
// now: download permission, kill switch, scan gate.
func (s *Server) cadOpen(ctx context.Context, id openapi_types.UUID, kind string) (*files.Service, files.Node, error) {
	if s.core == nil {
		return nil, files.Node{}, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, id, authz.PermDownload)
	if err != nil {
		return nil, n, err
	}
	if n.Kind != "file" {
		return nil, n, errNotFound()
	}
	if preview.Kind(n.MimeType.String, n.Name) != kind || svc.FS == nil {
		return nil, n, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "preview_unsupported"}
	}
	if err := s.filesKill(); err != nil {
		return nil, n, err
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, n, err
	}
	return svc, n, nil
}

// filesAuditPreview records file.previewed, once per session and node while the
// preview grant lives. A failure means nothing may be shown.
func (s *Server) filesAuditPreview(ctx context.Context, svc *files.Service, n files.Node) (files.Project, error) {
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return proj, filesErr(err)
	}
	key := auditlog.FromContext(ctx).SessionID + "|" + ids.String(n.ID)
	if !filesPreviewGrant(key, s.now()) {
		ev := filesEvent(ctx, "file.previewed", audit.OutcomeSuccess, proj, n, "")
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			filesPreviewGrantDrop(key)
			return proj, mapErr(err)
		}
	}
	return proj, nil
}

// ---------------------------------------------------------------- DWG, DGN

func cadState(status, detail string) gen.CadPreview {
	out := gen.CadPreview{Status: gen.CadPreviewStatus(status)}
	if detail != "" {
		out.Detail = &detail
	}
	if status == cadpreview.Pending || status == cadpreview.Running {
		out.RetryAfterSeconds = ptr(cadPollAfter)
	}
	return out
}

// GetCadPreview implements GET /files/{node_id}/cad-preview: the state of the
// conversion, which it queues when there is none.
func (s *Server) GetCadPreview(ctx context.Context, req gen.GetCadPreviewRequestObject) (gen.GetCadPreviewResponseObject, error) {
	svc, n, err := s.cadOpen(ctx, req.NodeId, "cad2d_converted")
	if err != nil {
		return nil, err
	}
	state, err := s.cadJobState(ctx, svc, n)
	if err != nil {
		return nil, err
	}
	return gen.GetCadPreview200JSONResponse(state), nil
}

func (s *Server) cadJobState(ctx context.Context, svc *files.Service, n files.Node) (gen.CadPreview, error) {
	none := gen.CadPreview{}
	if n.SizeBytes.Int64 > cadconvert.DefaultMaxInput {
		return cadState(cadpreview.Failed, cadconvert.CodeTooLarge), nil
	}
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return none, errUnauthenticated()
	}
	uid := ids.MustParse(u.ID)
	key := sqlc.GetCADJobParams{NodeID: n.ID, ContentKey: cadpreview.ContentKey(n), ConverterVersion: cadpreview.ConverterVersion}
	queueFull := func() error {
		count, err := s.q.CountPendingCADJobs(ctx, uid)
		if err != nil {
			return mapErr(err)
		}
		if count >= maxPendingJobs {
			return &ProblemError{Status: http.StatusTooManyRequests, Code: "conversion_queue_full", RetryAfterSeconds: 30}
		}
		return nil
	}
	job, err := s.q.GetCADJob(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := queueFull(); err != nil {
			return none, err
		}
		// A concurrent request may have won: the unique index keeps one job.
		if _, err := s.q.InsertCADJob(ctx, sqlc.InsertCADJobParams{ID: ids.MustParse(ids.New()), ProjectID: n.ProjectID,
			NodeID: n.ID, ContentKey: key.ContentKey, ConverterVersion: key.ConverterVersion, RequestedBy: uid}); err != nil {
			return none, mapErr(err)
		}
		job, err = s.q.GetCADJob(ctx, key)
		if err != nil {
			return none, mapErr(err)
		}
	} else if err != nil {
		return none, mapErr(err)
	}
	again := false
	switch job.Status {
	case cadpreview.Ready:
		// The cache is pruned by age and size: convert again if the file is gone.
		_, err := svc.FS.Root().Stat(cadpreview.CachePath(ids.String(n.ID), job.ContentKey))
		if errors.Is(err, fs.ErrNotExist) {
			again = true
		} else if err != nil {
			return none, mapErr(err)
		}
	case cadpreview.Failed:
		again = cadpreview.Transient(job.ErrorCode.String) && s.now().Sub(job.FinishedAt.Time) >= cadRetryAfter
	}
	if again {
		if err := queueFull(); err != nil {
			return none, err
		}
		if _, err := s.q.RestartCADJob(ctx, sqlc.RestartCADJobParams{ID: job.ID, FromStatus: job.Status, RequestedBy: uid}); err != nil {
			return none, mapErr(err)
		}
		return cadState(cadpreview.Pending, ""), nil
	}
	return cadState(job.Status, job.ErrorCode.String), nil
}

type cadContentResponse struct{ *filesServe }

func (r cadContentResponse) VisitGetCadPreviewContentResponse(w http.ResponseWriter) error {
	return r.serve(w)
}

// GetCadPreviewContent implements GET /files/{node_id}/cad-preview/content:
// the converted DXF, served as opaque bytes like every CAD viewer file.
func (s *Server) GetCadPreviewContent(ctx context.Context, req gen.GetCadPreviewContentRequestObject) (gen.GetCadPreviewContentResponseObject, error) {
	svc, n, err := s.cadOpen(ctx, req.NodeId, "cad2d_converted")
	if err != nil {
		return nil, err
	}
	notReady := &ProblemError{Status: http.StatusConflict, Code: "cad_preview_not_ready"}
	key := cadpreview.ContentKey(n)
	job, err := s.q.GetCADJob(ctx, sqlc.GetCADJobParams{NodeID: n.ID, ContentKey: key, ConverterVersion: cadpreview.ConverterVersion})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && job.Status != cadpreview.Ready) {
		return nil, notReady
	}
	if err != nil {
		return nil, mapErr(err)
	}
	name := cadpreview.CachePath(ids.String(n.ID), key)
	f, err := svc.FS.Root().Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notReady // pruned; getCadPreview queues it again
	}
	if err != nil {
		return nil, mapErr(err)
	}
	proj, err := s.filesAuditPreview(ctx, svc, n)
	if err != nil {
		f.Close()
		return nil, err
	}
	now := s.now()
	_ = svc.FS.Root().Chtimes(name, now, now) // pruning evicts the least recently used
	rangeH, inm := "", ""
	if req.Params.Range != nil {
		rangeH = *req.Params.Range
	}
	if req.Params.IfNoneMatch != nil {
		inm = *req.Params.IfNoneMatch
	}
	shown := n
	shown.Name += ".dxf"
	return cadContentResponse{&filesServe{s: s, ctx: context.WithoutCancel(ctx), file: f, node: shown, proj: proj,
		ctype: "application/octet-stream", dispKind: "inline", rangeH: rangeH, inm: inm,
		etag: "\"" + key + "-" + cadpreview.ConverterVersion + "\""}}, nil
}

// ---------------------------------------------------------------- RVT

// cadParseRVT reads the Revit information of a node; ok is false for a file
// that is not a readable Revit file.
func (s *Server) cadParseRVT(ctx context.Context, svc *files.Service, n files.Node) (info rvt.Info, ok bool, err error) {
	select {
	case rvtSlots <- struct{}{}:
		defer func() { <-rvtSlots }()
	case <-ctx.Done():
		return info, false, ctx.Err()
	}
	f, err := s.filesOpenForRead(ctx, svc, n)
	if err != nil {
		return info, false, err
	}
	defer f.Close()
	info, perr := rvt.Parse(f)
	if perr != nil {
		s.logger().Info("unreadable Revit file", "node", ids.String(n.ID), "err", perr)
		return rvt.Info{}, false, nil
	}
	return info, true, nil
}

// GetCadInfo implements GET /files/{node_id}/cad-info.
func (s *Server) GetCadInfo(ctx context.Context, req gen.GetCadInfoRequestObject) (gen.GetCadInfoResponseObject, error) {
	svc, n, err := s.cadOpen(ctx, req.NodeId, "cad_info")
	if err != nil {
		return nil, err
	}
	info, ok, err := s.cadParseRVT(ctx, svc, n)
	if err != nil {
		return nil, mapErr(err)
	}
	if _, err := s.filesAuditPreview(ctx, svc, n); err != nil {
		return nil, err
	}
	out := gen.CadInfo{Format: gen.Rvt, Readable: ok, HasThumbnail: info.Thumbnail != nil}
	for _, f := range []struct {
		dst **string
		v   string
	}{{&out.Application, info.Application}, {&out.Version, info.Version}, {&out.Build, info.Build}} {
		if f.v != "" {
			*f.dst = ptr(f.v)
		}
	}
	return gen.GetCadInfo200JSONResponse(out), nil
}

type cadThumbResponse struct{ data []byte }

func (r cadThumbResponse) VisitGetCadInfoThumbnailResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "image/png")
	filesHardeningHeaders(h)
	http.ServeContent(w, &http.Request{Method: http.MethodGet, Header: http.Header{}}, "", time.Time{}, bytes.NewReader(r.data))
	return nil
}

// GetCadInfoThumbnail implements GET /files/{node_id}/cad-info/thumbnail.
func (s *Server) GetCadInfoThumbnail(ctx context.Context, req gen.GetCadInfoThumbnailRequestObject) (gen.GetCadInfoThumbnailResponseObject, error) {
	svc, n, err := s.cadOpen(ctx, req.NodeId, "cad_info")
	if err != nil {
		return nil, err
	}
	info, _, err := s.cadParseRVT(ctx, svc, n)
	if err != nil {
		return nil, mapErr(err)
	}
	if info.Thumbnail == nil {
		return nil, errNotFound()
	}
	if _, err := s.filesAuditPreview(ctx, svc, n); err != nil {
		return nil, err
	}
	return cadThumbResponse{data: info.Thumbnail}, nil
}
