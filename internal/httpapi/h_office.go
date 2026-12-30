// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// In-browser Office editing and conversion (internal/office). The first half
// serves signed-in users; the content and callback operations at the end serve
// the Document Server only and authenticate by signed link and JWT.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/office"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	officeCallbackPrefix = "/api/v1/office/callback/"
	officeCallbackLimit  = 10 << 20
	officeAPIScript      = "/onlyoffice/web-apps/apps/api/documents/api.js"
	officeConfigTTL      = 24 * time.Hour
	maxPendingJobs       = 20
)

// officeAuthHeader hands the Document Server's Authorization header to the
// office operations (strict handlers do not see the request).
func officeAuthHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/office/") {
			r = r.WithContext(context.WithValue(r.Context(), keyOfficeAuth, r.Header.Get("Authorization")))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) officeDeps() (*OfficeDeps, error) {
	if s.d.Ext.Office == nil {
		return nil, unavailable()
	}
	return s.d.Ext.Office, nil
}

// officeUsers renders the users of an edit session: those the Document Server
// reports as connected, else whoever opened it.
func officeUsers(ses sqlc.AppOfficeEditSession) []pgtype.UUID {
	if len(ses.Connected) > 0 {
		return ses.Connected
	}
	return []pgtype.UUID{ses.OpenedBy}
}

func officeRefs(u *upUsers, ids []pgtype.UUID) []gen.UserRef {
	out := []gen.UserRef{}
	for _, id := range ids {
		if r := u.ref(id); r != nil {
			r.Username = nil // co-editors need a name, not a login
			out = append(out, *r)
		}
	}
	return out
}

// GetOfficeStatus implements GET /files/{node_id}/office-session.
func (s *Server) GetOfficeStatus(ctx context.Context, req gen.GetOfficeStatusRequestObject) (gen.GetOfficeStatusResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, n, d, err := s.filesLoadNode(ctx, req.NodeId, authz.PermList)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" {
		return nil, errNotFound()
	}
	out := gen.OfficeStatus{Users: []gen.UserRef{}, ConvertTargets: []string{}}
	if s.d.Ext.Office == nil {
		return gen.GetOfficeStatus200JSONResponse(out), nil
	}
	if f, ok := office.Classify(n.Name); ok {
		t := gen.OfficeStatusDocumentType(f.DocumentType)
		out.DocumentType = &t
		out.Supported = d.Has(authz.PermDownload)
		out.Editable = f.Editable
		out.CanEdit = out.Supported && f.Editable && d.Has(office.EditPerms)
	}
	if d.Has(authz.PermDownload) {
		ev, err := s.filesEvaluator(ctx)
		if err != nil {
			return nil, err
		}
		dir, _ := paths.Split(n.Path)
		folder, err := ev.at(n.ProjectID, dir)
		if err != nil {
			return nil, mapErr(err)
		}
		if folder.Has(authz.PermUpload) {
			out.ConvertTargets = append(out.ConvertTargets, office.Targets(n.Name)...)
		}
	}
	ses, err := s.q.GetActiveOfficeSession(ctx, n.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, mapErr(err)
	default:
		users := s.upNewUsers()
		users.load(ctx, officeUsers(ses)...)
		since := upTS(ses.OpenedAt)
		out.Editing, out.EditingSince, out.Users = true, &since, officeRefs(users, officeUsers(ses))
	}
	return gen.GetOfficeStatus200JSONResponse(out), nil
}

// ListOfficeSessions implements GET /projects/{project_id}/office-sessions.
func (s *Server) ListOfficeSessions(ctx context.Context, req gen.ListOfficeSessionsRequestObject) (gen.ListOfficeSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.ForProject(ctx, ids.String(pid), "/"); err != nil {
		return nil, err
	}
	rows, err := s.q.ListActiveOfficeSessionsByProject(ctx, pid)
	if err != nil {
		return nil, mapErr(err)
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	users := s.upNewUsers()
	out := gen.OfficeSessionList{Items: []gen.OfficeSessionSummary{}}
	for _, r := range rows {
		n, err := svc.Get(ctx, r.NodeID)
		if err != nil || n.ProjectID != pid {
			continue
		}
		d, err := ev.at(pid, n.Path)
		if err != nil {
			return nil, mapErr(err)
		}
		if !d.Has(authz.PermList) {
			continue
		}
		users.load(ctx, officeUsers(r)...)
		out.Items = append(out.Items, gen.OfficeSessionSummary{NodeId: upUUID(n.ID), OpenedAt: upTS(r.OpenedAt), Users: officeRefs(users, officeUsers(r))})
	}
	return gen.ListOfficeSessions200JSONResponse(out), nil
}

// officeEditSession joins the active edit session of the node's current content
// or starts one. All co-editors share one session and so one document key.
//
// Quota policy: saving an edit is never refused for quota (edits must not be
// lost), so instead no new session starts in a project at or over its quota.
// Joining a session that is already open stays possible.
func (s *Server) officeEditSession(ctx context.Context, n files.Node, uid pgtype.UUID) (sqlc.AppOfficeEditSession, error) {
	var none sqlc.AppOfficeEditSession
	for range 4 {
		ses, err := s.q.GetActiveOfficeSession(ctx, n.ID)
		switch {
		case err == nil && bytes.Equal(ses.ContentSha256, n.Sha256) && ses.ProjectID == n.ProjectID:
			return ses, s.q.JoinOfficeSession(ctx, sqlc.JoinOfficeSessionParams{ID: ses.ID, UserID: uid})
		case err == nil: // the file changed outside the editor: start over on the new content
			if err := s.q.SupersedeOfficeSession(ctx, ses.ID); err != nil {
				return none, err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return none, err
		}
		qt, err := s.q.UploadsProjectQuota(ctx, n.ProjectID)
		if err != nil {
			return none, err
		}
		if qt.QuotaBytes.Valid && qt.UsedBytes+qt.ReservedBytes >= qt.QuotaBytes.Int64 {
			return none, &ProblemError{Status: http.StatusConflict, Code: "quota_exceeded",
				Detail: "This project has run out of storage quota, so the file can only be opened for viewing."}
		}
		id := ids.NewUUID()
		// Zero rows: somebody else started a session meanwhile; join that one.
		if _, err := s.q.InsertOfficeSession(ctx, sqlc.InsertOfficeSessionParams{ID: id, ProjectID: n.ProjectID, NodeID: n.ID,
			DocKey: office.DocKey(ids.String(n.ID), n.VersionNo, n.Sha256, ids.String(id)), VersionNo: n.VersionNo,
			ContentSha256: n.Sha256, OpenedBy: uid}); err != nil {
			return none, err
		}
	}
	return none, errors.New("office: could not join an edit session")
}

// OpenOfficeSession implements POST /files/{node_id}/office-session.
func (s *Server) OpenOfficeSession(ctx context.Context, req gen.OpenOfficeSessionRequestObject) (gen.OpenOfficeSessionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, d, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	deps, err := s.officeDeps()
	if err != nil {
		return nil, err
	}
	format, ok := office.Classify(n.Name)
	if !ok {
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "office_unsupported"}
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return nil, errUnauthenticated()
	}
	uid, err := ids.Parse(u.ID)
	if err != nil {
		return nil, errUnauthenticated()
	}
	me, err := s.q.GetUserWithRole(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	wantView, lang := false, "en"
	if b := req.Body; b != nil {
		wantView = b.Mode != nil && *b.Mode == gen.OpenOfficeRequestMode("view")
		if b.Lang != nil && *b.Lang != "" && len(*b.Lang) <= 10 {
			lang = *b.Lang
		}
	}
	// While the audit log is unavailable nothing may be written: open read only.
	edit := format.Editable && d.Has(office.EditPerms) && !wantView && s.upKill() == nil

	now := s.now()
	editor := map[string]any{"mode": "view", "lang": lang, "user": map[string]any{"id": u.ID, "name": me.DisplayName},
		"customization": map[string]any{"autosave": true, "forcesave": edit, "plugins": false, "macros": false}}
	// Viewers get their own key without a callback: they never take part in an
	// edit session, so nothing they do can be saved.
	key := "v" + office.DocKey(ids.String(n.ID), n.VersionNo, n.Sha256, "")
	meta := []auditlog.Option{auditlog.Meta("mode", "view")}
	if edit {
		ses, err := s.officeEditSession(ctx, n, uid)
		if err != nil {
			return nil, mapErr(err)
		}
		key = ses.DocKey
		editor["mode"] = "edit"
		editor["callbackUrl"] = deps.AppURL + officeCallbackPrefix + office.SignLink(deps.LinkKey,
			office.Link{Kind: office.LinkCallback, NodeID: ids.String(n.ID), SessionID: ids.String(ses.ID)}, now, office.CallbackTTL)
		meta = []auditlog.Option{auditlog.Meta("mode", "edit"), auditlog.Meta("session_id", ids.String(ses.ID))}
	}
	config := map[string]any{
		"documentType": format.DocumentType,
		"document": map[string]any{
			"fileType": format.Ext, "key": key, "title": n.Name, "url": office.ContentURL(deps.LinkKey, deps.AppURL, n, now),
			"permissions": map[string]any{"edit": edit, "comment": edit, "review": edit, "fillForms": edit, "download": true, "print": true},
		},
		"editorConfig": editor,
	}
	token, err := office.SignJWT(deps.Secret, config, now, officeConfigTTL)
	if err != nil {
		return nil, err
	}
	config["token"] = token
	ev := filesEvent(ctx, "file.office.opened", audit.OutcomeSuccess, proj, n, "", meta...)
	if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
		return nil, mapErr(err)
	}
	mode := gen.OfficeSessionMode("view")
	if edit {
		mode = gen.OfficeSessionMode("edit")
	}
	return gen.OpenOfficeSession200JSONResponse{Mode: mode, Config: config, ApiScriptUrl: officeAPIScript}, nil
}

// ---------------------------------------------------------------- conversion

func officeJob(j sqlc.AppConversionJob) gen.ConversionJob {
	out := gen.ConversionJob{Id: upUUID(j.ID), NodeId: upUUID(j.SourceNodeID), SourceName: j.SourceName, Target: j.Target,
		Status: gen.ConversionJobStatus(j.Status), CreatedAt: upTS(j.CreatedAt)}
	if j.ErrorCode.Valid {
		out.ErrorCode = &j.ErrorCode.String
	}
	out.ResultNodeId = filesUUIDPtr(j.ResultNodeID)
	if j.FinishedAt.Valid {
		t := upTS(j.FinishedAt)
		out.FinishedAt = &t
	}
	return out
}

// ConvertFile implements POST /files/{node_id}/convert.
func (s *Server) ConvertFile(ctx context.Context, req gen.ConvertFileRequestObject) (gen.ConvertFileResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	dir, _ := paths.Split(n.Path)
	if _, err := s.authz.RequireProject(ctx, ids.String(n.ProjectID), dir, authz.PermUpload); err != nil {
		return nil, err
	}
	if _, err := s.officeDeps(); err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("target", "required", "Choose a format to convert to")
	}
	target := req.Body.Target
	if !slices.Contains(office.Targets(n.Name), target) {
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "convert_unsupported"}
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return nil, errUnauthenticated()
	}
	uid, err := ids.Parse(u.ID)
	if err != nil {
		return nil, errUnauthenticated()
	}
	pending, err := s.q.FindPendingConversionJob(ctx, sqlc.FindPendingConversionJobParams{SourceNodeID: n.ID, Target: target, RequestedBy: uid})
	if err == nil {
		return gen.ConvertFile202JSONResponse(officeJob(pending)), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, mapErr(err)
	}
	if count, err := s.q.CountPendingConversionJobs(ctx, uid); err != nil {
		return nil, mapErr(err)
	} else if count >= maxPendingJobs {
		return nil, &ProblemError{Status: http.StatusTooManyRequests, Code: "conversion_queue_full", RetryAfterSeconds: 30}
	}
	// The output size is unknown: the source size is the estimate.
	if ok, _ := s.upDiskFloor().Check(ctx, n.SizeBytes.Int64); !ok {
		return nil, &ProblemError{Status: http.StatusInsufficientStorage, Code: "insufficient_storage", RetryAfterSeconds: 60}
	}
	qt, err := s.q.UploadsProjectQuota(ctx, n.ProjectID)
	if err != nil {
		return nil, mapErr(err)
	}
	if qt.QuotaBytes.Valid && qt.UsedBytes+qt.ReservedBytes+n.SizeBytes.Int64 > qt.QuotaBytes.Int64 {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "quota_exceeded"}
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	var job sqlc.AppConversionJob
	err = s.tx(ctx, func(tx pgx.Tx) error {
		job, err = sqlc.New(tx).InsertConversionJob(ctx, sqlc.InsertConversionJobParams{ID: ids.NewUUID(), ProjectID: n.ProjectID,
			SourceNodeID: n.ID, SourceName: n.Name, Target: target, RequestedBy: uid})
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, filesEvent(ctx, "file.conversion.requested", audit.OutcomeSuccess, proj, n, "",
			auditlog.Meta("job_id", ids.String(job.ID)), auditlog.Meta("target", target)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ConvertFile202JSONResponse(officeJob(job)), nil
}

// ListFileConversions implements GET /files/{node_id}/conversions.
func (s *Server) ListFileConversions(ctx context.Context, req gen.ListFileConversionsRequestObject) (gen.ListFileConversionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListConversionJobsByNode(ctx, n.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	out := gen.ConversionJobList{Items: []gen.ConversionJob{}}
	for _, r := range rows {
		out.Items = append(out.Items, officeJob(r))
	}
	return gen.ListFileConversions200JSONResponse(out), nil
}

// GetConversionJob implements GET /conversions/{job_id}. The requester may
// always follow their job; others need download on the source.
func (s *Server) GetConversionJob(ctx context.Context, req gen.GetConversionJobRequestObject) (gen.GetConversionJobResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	job, err := s.q.GetConversionJob(ctx, filesPG(req.JobId))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound()
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if ids.String(job.RequestedBy) != p.User.ID {
		if _, _, _, err := s.upFileNode(ctx, upUUID(job.SourceNodeID), authz.PermDownload); err != nil {
			return nil, err
		}
	}
	return gen.GetConversionJob200JSONResponse(officeJob(job)), nil
}

// ------------------------------------------------------------ Document Server

// officeUsed remembers content links that were delivered in full: each works
// once. A failed or partial download may be retried until the link expires.
var officeUsed = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

func officeLinkUsed(nonce string) bool {
	officeUsed.Lock()
	defer officeUsed.Unlock()
	_, ok := officeUsed.m[nonce]
	return ok
}

func officeLinkSpend(nonce string, expires int64, now time.Time) {
	officeUsed.Lock()
	defer officeUsed.Unlock()
	for k, e := range officeUsed.m {
		if now.After(e) {
			delete(officeUsed.m, k)
		}
	}
	officeUsed.m[nonce] = time.Unix(expires, 0)
}

type officeContentResponse struct {
	file *os.File
	link office.Link
	now  time.Time
}

func (r officeContentResponse) VisitGetOfficeContentResponse(w http.ResponseWriter) error {
	defer r.file.Close()
	fi, err := r.file.Stat()
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	filesHardeningHeaders(h)
	if _, err := io.Copy(w, r.file); err == nil {
		officeLinkSpend(r.link.Nonce, r.link.Expires, r.now)
	}
	return nil
}

func officeForbidden() *ProblemError {
	return &ProblemError{Status: http.StatusForbidden, Code: "forbidden"}
}

// officeContentFile opens the content the link was made for: the current file,
// or the version holding it when the file has changed since.
func officeContentFile(ctx context.Context, svc *files.Service, n files.Node, sha string) (*os.File, error) {
	if hex.EncodeToString(n.Sha256) == sha {
		f, _, err := svc.OpenFile(ctx, n.ID)
		return f, err
	}
	versions, err := svc.ListVersions(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	for _, v := range versions {
		if hex.EncodeToString(v.Sha256) == sha && !v.PurgedAt.Valid {
			f, _, err := svc.OpenVersion(ctx, v.ID)
			return f, err
		}
	}
	return nil, files.ErrNotFound
}

// GetOfficeContent implements GET /office/content/{token}.
func (s *Server) GetOfficeContent(ctx context.Context, req gen.GetOfficeContentRequestObject) (gen.GetOfficeContentResponseObject, error) {
	Public(ctx)
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	deps, err := s.officeDeps()
	if err != nil {
		return nil, err
	}
	now := s.now()
	link, err := office.VerifyLink(deps.LinkKey, req.Token, office.LinkContent, now)
	auth, _ := ctx.Value(keyOfficeAuth).(string)
	if err != nil || office.VerifyDownload(deps.Secret, auth, deps.AppURL+office.ContentPath+req.Token, now) != nil || officeLinkUsed(link.Nonce) {
		return nil, officeForbidden()
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	id, err := ids.Parse(link.NodeID)
	if err != nil {
		return nil, errNotFound()
	}
	n, err := svc.Get(ctx, id)
	if err != nil || n.Kind != "file" {
		return nil, errNotFound()
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	f, err := officeContentFile(ctx, svc, n, link.SHA256)
	if err != nil {
		return nil, filesErr(err)
	}
	return officeContentResponse{file: f, link: link, now: now}, nil
}

// OfficeCallback implements POST /office/callback/{token}.
func (s *Server) OfficeCallback(ctx context.Context, req gen.OfficeCallbackRequestObject) (gen.OfficeCallbackResponseObject, error) {
	Public(ctx)
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	deps, err := s.officeDeps()
	if err != nil {
		return nil, err
	}
	now := s.now()
	link, err := office.VerifyLink(deps.LinkKey, req.Token, office.LinkCallback, now)
	if err != nil || req.Body == nil {
		return nil, officeForbidden()
	}
	body, err := json.Marshal(*req.Body)
	if err != nil {
		return nil, officeForbidden()
	}
	auth, _ := ctx.Value(keyOfficeAuth).(string)
	cb, err := office.ParseCallback(deps.Secret, auth, body, now)
	if err != nil {
		return nil, officeForbidden()
	}
	sid, err := ids.Parse(link.SessionID)
	if err != nil {
		return nil, officeForbidden()
	}
	// The save must finish even if the Document Server gives up waiting.
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	switch err := deps.Saver.Handle(hctx, sid, cb); {
	case errors.Is(err, office.ErrUnknownSession), errors.Is(err, office.ErrKeyMismatch):
		return nil, officeForbidden()
	case err != nil:
		s.logger().Error("office callback failed", "session", link.SessionID, "status", cb.Status, "final", office.IsPermanent(err), "err", err)
		if !office.IsPermanent(err) {
			// The Document Server retries 429 and 5xx only, keeping the document.
			return nil, &ProblemError{Status: http.StatusServiceUnavailable, Code: "unavailable", RetryAfterSeconds: 5}
		}
		return gen.OfficeCallback200JSONResponse{Error: 1}, nil
	}
	return gen.OfficeCallback200JSONResponse{Error: 0}, nil
}
