// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// downloadZip streams a zip of a selection (Zip64, no temp file). The manifest
// is built, and every entry authorized (download permission at the entry's
// path and the scan gate), BEFORE the first byte; entries that fail either
// check are skipped silently for the caller and listed in the audit event.
// The bulk transfer is one audited transfer: bulk.started before the first
// byte, bulk.completed or bulk.failed after.
//
// The spec defines this operation as POST only; a GET with a short-lived
// signed token (true streaming from a plain link) is not in the spec.

const filesZipMaxEntries = 50000

type filesZipEntry struct {
	node files.Node
	name string // path inside the archive
}

type filesZipManifest struct {
	entries []filesZipEntry
	skipped []string
	held    int // entries skipped by the scan gate
}

func (m *filesZipManifest) skip(p, why string) {
	if why != "" {
		p += " (" + why + ")"
	}
	m.skipped = append(m.skipped, p)
}

func filesZipName(name *string, fallback string) string {
	n := ""
	if name != nil {
		n = *name
	}
	var b strings.Builder
	for _, r := range strings.TrimSpace(n) {
		if r < 0x20 || strings.ContainsRune(`/\:*?"<>|`, r) {
			continue
		}
		b.WriteRune(r)
	}
	n = strings.TrimSuffix(strings.TrimSpace(b.String()), ".zip")
	if n == "" {
		n = fallback
	}
	if r := []rune(n); len(r) > 100 {
		n = string(r[:100])
	}
	return n
}

// filesBuildZipManifest expands the selection and authorizes every entry.
func (s *Server) filesBuildZipManifest(ctx context.Context, svc *files.Service, ev *filesEval, pid pgtype.UUID, ids_ []pgtype.UUID) (*filesZipManifest, error) {
	q := sqlc.New(svc.DB)
	rows, err := q.ListNodesByIDs(ctx, ids_)
	if err != nil {
		return nil, mapErr(err)
	}
	byID := map[pgtype.UUID]files.Node{}
	for _, n := range rows {
		byID[n.ID] = n
	}
	m := &filesZipManifest{}
	used := map[string]int{}
	allowedFile := func(n files.Node) (bool, string, error) {
		ok, err := ev.has(n.ProjectID, n.Path, authz.PermDownload)
		if err != nil || !ok {
			return false, "", err
		}
		dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
		if err != nil {
			return false, "", err
		}
		if !dec.Allowed {
			return false, dec.Reason, nil
		}
		return true, "", nil
	}
	for _, id := range ids_ {
		n, ok := byID[id]
		if !ok || n.ProjectID != pid {
			continue // not in this project or missing: silently omitted
		}
		vis, err := ev.at(n.ProjectID, n.Path)
		if err != nil {
			return nil, mapErr(err)
		}
		if !vis.Has(authz.PermDownload) {
			continue
		}
		top := n.Name
		if c := used[strings.ToLower(top)]; c > 0 {
			ext := path.Ext(top)
			top = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(top, ext), c, ext)
		}
		used[strings.ToLower(n.Name)]++
		if n.Kind == "file" {
			ok, why, err := allowedFile(n)
			if err != nil {
				return nil, mapErr(err)
			}
			if !ok {
				if why != "" {
					m.held++
					m.skip(n.Path, why)
				}
				continue
			}
			m.entries = append(m.entries, filesZipEntry{n, top})
			continue
		}
		m.entries = append(m.entries, filesZipEntry{n, top + "/"})
		subs, err := q.ListSubtree(ctx, sqlc.ListSubtreeParams{ProjectID: pid, Pattern: strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(n.Path) + "/%"})
		if err != nil {
			return nil, mapErr(err)
		}
		for _, c := range subs {
			if len(m.entries) > filesZipMaxEntries {
				return nil, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "too_many_items"}
			}
			rel := top + strings.TrimPrefix(c.Path, n.Path)
			if c.Kind == "dir" {
				if ok, err := ev.has(c.ProjectID, c.Path, authz.PermDownload); err != nil {
					return nil, mapErr(err)
				} else if ok {
					m.entries = append(m.entries, filesZipEntry{c, rel + "/"})
				}
				continue
			}
			ok, why, err := allowedFile(c)
			if err != nil {
				return nil, mapErr(err)
			}
			if !ok {
				if why != "" {
					m.held++
				}
				m.skip(c.Path, why)
				continue
			}
			m.entries = append(m.entries, filesZipEntry{c, rel})
		}
	}
	return m, nil
}

type filesZipResponse struct {
	s        *Server
	ctx      context.Context
	svc      *files.Service
	proj     files.Project
	manifest *filesZipManifest
	name     string
	corr     string
	cancel   context.Context // request context: cancelled when the client goes away
}

type filesCtxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c filesCtxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (r filesZipResponse) VisitDownloadZipResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", filesDisposition("attachment", r.name+".zip"))
	filesHardeningHeaders(h)
	w.WriteHeader(http.StatusOK)
	cw := &filesCountWriter{ResponseWriter: w}
	zw := zip.NewWriter(cw)
	var werr error
	written, missing := 0, 0
loop:
	for _, e := range r.manifest.entries {
		if err := r.cancel.Err(); err != nil {
			werr = err
			break
		}
		fh := &zip.FileHeader{Name: e.name, Modified: e.node.ModifiedAt.Time.UTC(), Method: zip.Deflate}
		if e.node.Kind == "dir" {
			fh.Method = zip.Store
			if _, err := zw.CreateHeader(fh); err != nil {
				werr = err
				break loop
			}
			continue
		}
		f, _, err := r.svc.OpenFile(r.ctx, e.node.ID)
		if err != nil { // vanished since the manifest: skip it, keep the archive valid
			missing++
			continue
		}
		fw, err := zw.CreateHeader(fh)
		if err == nil {
			_, err = io.Copy(fw, filesCtxReader{r.cancel, f})
		}
		f.Close()
		if err != nil {
			werr = err
			break
		}
		written++
	}
	if werr == nil {
		werr = zw.Close()
	}
	typ, outcome, opts := "file.download.bulk.completed", audit.OutcomeSuccess, []auditlog.Option{auditlog.Meta("items", written), auditlog.Meta("bytes", cw.n)}
	if werr != nil {
		typ, outcome = "file.download.bulk.failed", audit.OutcomeFailure
		opts = append(opts, auditlog.Reason("client_gone_or_io_error"))
	} else if len(r.manifest.skipped) > 0 || missing > 0 {
		outcome = audit.OutcomePartial
		opts = append(opts, auditlog.Reason("skipped_entries"))
	}
	ev := auditlog.New(r.ctx, typ, outcome, append([]auditlog.Option{auditlog.Client(r.proj.ClientID), auditlog.Project(r.proj.IDString()),
		auditlog.Correlation(r.corr), auditlog.Object("project", r.proj.IDString(), "")}, opts...)...)
	if err := auditlog.Standalone(r.ctx, r.s.d.DB, r.s.d.Audit, ev); err != nil {
		r.s.logger().Error("bulk download terminal audit failed", "correlation", r.corr, "err", err)
	}
	return nil
}

// DownloadZip implements POST /projects/{project_id}/downloads.
func (s *Server) DownloadZip(ctx context.Context, req gen.DownloadZipRequestObject) (gen.DownloadZipResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermDownload); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A request body is required")
	}
	sel, err := filesDedupe(req.Body.NodeIds)
	if err != nil {
		return nil, err
	}
	if s.d.Ext.Scan == nil {
		return nil, unavailable()
	}
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	man, err := s.filesBuildZipManifest(ctx, svc, ev, pid, sel)
	if err != nil {
		return nil, err
	}
	if len(man.entries) == 0 {
		if man.held > 0 {
			return nil, &ProblemError{Status: http.StatusConflict, Code: "scan_pending"}
		}
		return nil, errNotFound()
	}
	proj, err := svc.GetProject(ctx, pid)
	if err != nil {
		return nil, filesErr(err)
	}
	corr := ids.New()
	opts := []auditlog.Option{auditlog.Client(proj.ClientID), auditlog.Project(proj.IDString()), auditlog.Correlation(corr),
		auditlog.Object("project", proj.IDString(), ""), auditlog.Meta("items", len(man.entries))}
	if len(man.skipped) > 0 {
		note := "skipped: " + strings.Join(man.skipped, "; ")
		if len(note) > 1500 {
			note = note[:1500] + "..."
		}
		opts = append(opts, auditlog.Meta("note", note))
	}
	if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, auditlog.New(ctx, "file.download.bulk.started", audit.OutcomeSuccess, opts...)); err != nil {
		return nil, mapErr(err)
	}
	name := filesZipName(req.Body.Name, "download")
	return filesZipResponse{s: s, ctx: context.WithoutCancel(ctx), svc: svc, proj: proj, manifest: man, name: name, corr: corr, cancel: ctx}, nil
}
