// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// Uploads: getUploadConfig and the tus endpoint mounted at /uploads/.
//
// The tus protocol itself lives in internal/tusd; this file holds its hooks
// (authentication, authorisation, quota, audit, ingest) and the helpers the
// trash, versions and quarantine handlers share (actor, error mapping, DTOs).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/notify"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/tusd"
)

// upMetadataKeys are the accepted tus Upload-Metadata keys (api.md section 3).
var upMetadataKeys = []string{"project_id", "parent_node_id", "filename", "relative_path", "path", "conflict",
	"client_mtime", "share_token", "uploader_name", "uploader_email"}

// ---------------------------------------------------------------- settings

// upSettings is the "upload" settings section as the handlers need it.
type upSettings struct {
	MaxFileBytes         *int64   `json:"max_file_bytes"`
	ChunkMiB             int      `json:"chunk_mib"`
	MaxConcurrentUploads int      `json:"max_concurrent_uploads"`
	AbandonAfterHours    int      `json:"abandon_after_hours"`
	DefaultConflict      string   `json:"default_conflict"`
	DeniedExtensions     []string `json:"denied_extensions"`
	AllowedExtensions    []string `json:"allowed_extensions"`
}

func (c *core) upLoadSettings(ctx context.Context) (upSettings, error) {
	s := upSettings{ChunkMiB: 32, MaxConcurrentUploads: 4, AbandonAfterHours: 24, DefaultConflict: "prompt"}
	raw, err := c.q.GetSettingsValue(ctx, "upload")
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, store.ErrNotFound) {
			return s, nil
		}
		return s, err
	}
	_ = json.Unmarshal(raw, &s)
	if s.ChunkMiB < 1 {
		s.ChunkMiB = 32
	}
	if s.AbandonAfterHours < 1 {
		s.AbandonAfterHours = 24
	}
	return s, nil
}

// upDiskFloor is the free-space floor of the upload staging filesystem
// (storage.md section 9), configured by the `storage` settings section.
func (c *core) upDiskFloor() *diskfloor.Floor {
	c.floorOnce.Do(func() {
		if c.floor == nil {
			c.floor = &diskfloor.Floor{Dir: c.d.Ext.UploadStagingDir, Load: diskfloor.FromDB(c.d.DB)}
		}
	})
	return c.floor
}

// ------------------------------------------------------- shared helpers

// upFiles returns the storage service or the 503 `unavailable` problem.
func (c *core) upFiles() (*files.Service, error) {
	if c.d.Ext.Files == nil {
		return nil, unavailable()
	}
	return c.d.Ext.Files, nil
}

// upKill is the audit kill switch: every file mutation answers 503 while tripped.
func (c *core) upKill() error {
	if c.d.Kill != nil && killswitch.Ready(c.d.Kill) != nil {
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "audit_unavailable", RetryAfterSeconds: 5}
	}
	return nil
}

// upActor builds the storage-core actor from the request context.
func upActor(ctx context.Context) files.Actor {
	req := auditlog.FromContext(ctx)
	a := files.Actor{Source: "web", IP: req.IP, UserAgent: req.UserAgent, SessionRef: req.SessionID, RequestID: req.RequestID}
	if req.Actor != nil {
		a.UserID, a.Username, a.Role = req.Actor.UserID, req.Actor.Username, req.Actor.Role
		if a.Role == "" {
			a.Role = req.Actor.Kind
		}
	}
	return a
}

// upErr maps storage-core, audit-writer and generic errors to problems.
func upErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *ProblemError
	if errors.As(err, &pe) {
		return err
	}
	var we *writer.Error
	if errors.As(err, &we) {
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "audit_unavailable", RetryAfterSeconds: 5}
	}
	if m := mapErr(err); m != err {
		return m
	}
	code := files.Code(err)
	var fe *files.Error
	msg := ""
	if errors.As(err, &fe) {
		msg = fe.Msg
	}
	switch code {
	case files.CodeNotFound:
		return errNotFound()
	case files.CodeNameConflict:
		return &ProblemError{Status: 409, Code: "name_conflict", Detail: msg}
	case files.CodeNameInvalid:
		p := &ProblemError{Status: 400, Code: "name_invalid", Detail: msg}
		var ne *paths.NameError
		if errors.As(err, &ne) {
			p.Metadata = map[string]any{"rule": ne.Rule}
			if d := nameRuleDetail(ne.Rule); d != "" {
				p.Detail = d
			}
		}
		return p
	case files.CodeParentMissing:
		return &ProblemError{Status: 409, Code: "restore_parent_missing"}
	case files.CodeNotFolder:
		return &ProblemError{Status: 409, Code: "parent_not_folder"}
	case files.CodeInvalidMove:
		return &ProblemError{Status: 409, Code: "invalid_move"}
	case files.CodeSymlink:
		return &ProblemError{Status: 409, Code: "symlink_refused"}
	case files.CodeScanHold:
		return &ProblemError{Status: 409, Code: "scan_pending"}
	case files.CodeSkipped:
		return &ProblemError{Status: 409, Code: "skipped"}
	case files.CodeInvalidRequest:
		return &ProblemError{Status: 400, Code: "validation_failed", Detail: msg}
	}
	return err
}

func upUUID(u pgtype.UUID) gen.Uuid { return gen.Uuid(u.Bytes) }

func upTS(t pgtype.Timestamptz) time.Time { return t.Time.UTC() }

func upChannel(v string) *gen.Channel {
	var c gen.Channel
	switch v {
	case "api", "web", "":
		c = gen.ChannelWeb
	case "scp", "sftp":
		c = gen.ChannelSftp
	case "ftp":
		c = gen.ChannelFtp
	case "ftps":
		c = gen.ChannelFtps
	case "webdav":
		c = gen.ChannelWebdav
	case "share":
		c = gen.ChannelShare
	default:
		c = gen.ChannelSystem
	}
	return &c
}

// upUsers resolves display names for a set of user ids.
type upUsers struct {
	c *core
	m map[pgtype.UUID]gen.UserRef
}

func (c *core) upNewUsers() *upUsers { return &upUsers{c: c, m: map[pgtype.UUID]gen.UserRef{}} }

func (u *upUsers) load(ctx context.Context, ids ...pgtype.UUID) {
	var need []pgtype.UUID
	for _, id := range ids {
		if _, ok := u.m[id]; id.Valid && !ok {
			need = append(need, id)
		}
	}
	if len(need) == 0 {
		return
	}
	rows, err := u.c.q.UploadsUserRefs(ctx, need)
	if err != nil {
		return
	}
	for _, r := range rows {
		un := r.Username
		u.m[r.ID] = gen.UserRef{Id: upUUID(r.ID), DisplayName: r.DisplayName, Username: &un}
	}
}

func (u *upUsers) ref(id pgtype.UUID) *gen.UserRef {
	if r, ok := u.m[id]; ok {
		return &r
	}
	return nil
}

// upNodeDTO renders a storage node. perms are the caller's permissions on it.
func upNodeDTO(n files.Node, perms authz.PermSet, users *upUsers) gen.Node {
	out := gen.Node{
		Id: upUUID(n.ID), Kind: gen.NodeKind(n.Kind), Name: n.Name, Path: n.Path, ProjectId: upUUID(n.ProjectID),
		ModifiedAt: upTS(n.ModifiedAt), Permissions: []gen.Permission{},
	}
	for _, p := range perms.Names() {
		out.Permissions = append(out.Permissions, gen.Permission(p))
	}
	if n.ParentID.Valid {
		pid := openapi_types.UUID(n.ParentID.Bytes)
		out.ParentId = &pid
	}
	if n.CreatedAt.Valid {
		t := upTS(n.CreatedAt)
		out.CreatedAt = &t
	}
	if n.Kind == "file" {
		if n.SizeBytes.Valid {
			v := n.SizeBytes.Int64
			out.SizeBytes = &v
		}
		if n.MimeType.Valid {
			v := n.MimeType.String
			out.MimeType = &v
		}
		if len(n.Sha256) > 0 {
			h := fmt.Sprintf("%x", n.Sha256)
			out.Sha256 = &h
		}
		sc := gen.ScanStatus(n.ScanStatus)
		out.ScanStatus = &sc
	}
	if n.NameIssue.Valid {
		v := n.NameIssue.String
		out.NameIssue = &v
	}
	if n.ModifiedVia.Valid {
		out.ModifiedVia = upChannel(n.ModifiedVia.String)
	}
	if users != nil {
		out.CreatedBy, out.ModifiedBy = users.ref(n.CreatedBy), users.ref(n.ModifiedBy)
	}
	return out
}

// upCursorTime encodes a keyset cursor "unix-micro|uuid".
func upEncodeCursor(t time.Time, id pgtype.UUID) string {
	return fmt.Sprintf("%d_%s", t.UnixMicro(), ids.String(id))
}

func upDecodeCursor(cur string) (pgtype.Timestamptz, pgtype.UUID, error) {
	var us int64
	var rest string
	if _, err := fmt.Sscanf(strings.Replace(cur, "_", " ", 1), "%d %s", &us, &rest); err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, &ProblemError{Status: 400, Code: "invalid_cursor"}
	}
	id, err := ids.Parse(rest)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, &ProblemError{Status: 400, Code: "invalid_cursor"}
	}
	return pgtype.Timestamptz{Time: time.UnixMicro(us).UTC(), Valid: true}, id, nil
}

// ------------------------------------------------------------- getUploadConfig

// GetUploadConfig implements GET /uploads/config.
func (s *Server) GetUploadConfig(ctx context.Context, _ gen.GetUploadConfigRequestObject) (gen.GetUploadConfigResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	st, err := s.upLoadSettings(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	cfg := gen.UploadConfig{
		ChunkSizeBytes: int64(st.ChunkMiB) << 20, MaxConcurrentUploads: st.MaxConcurrentUploads, MaxUploadBytes: st.MaxFileBytes,
		MetadataKeys: append([]string{}, upMetadataKeys...), TusEndpoint: "/uploads/",
		AbandonAfterHours: &st.AbandonAfterHours,
	}
	if st.DefaultConflict != "" {
		dc := gen.UploadConfigDefaultConflict(st.DefaultConflict)
		if dc.Valid() {
			cfg.DefaultConflict = &dc
		}
	}
	if len(st.DeniedExtensions) > 0 {
		cfg.DeniedExtensions = &st.DeniedExtensions
	}
	if len(st.AllowedExtensions) > 0 {
		cfg.AllowedExtensions = &st.AllowedExtensions
	}
	return gen.GetUploadConfig200JSONResponse(cfg), nil
}

// ------------------------------------------------------------------ tus hooks

type upHooks struct {
	c   *core
	tus *tusd.Handler
}

// upTusProblem renders a tus or application error as problem+json.
func (c *core) upWriteError(w http.ResponseWriter, r *http.Request, err error) {
	var te *tusd.Error
	var pe *ProblemError
	switch {
	case errors.As(err, &pe):
	case errors.As(err, &te):
		pe = &ProblemError{Status: te.Status, Code: te.Code, Detail: te.Msg}
	default:
		m := upErr(err)
		if !errors.As(m, &pe) {
			if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "unexpected EOF") {
				pe = &ProblemError{Status: http.StatusBadRequest, Code: "upload_interrupted"}
			} else {
				c.logger().Error("tus handler error", "method", r.Method, "path", r.URL.Path, "err", err)
				pe = &ProblemError{Status: http.StatusInternalServerError, Code: "internal_error"}
			}
		}
	}
	WriteProblem(w, r, pe)
}

// upCaller returns the signed-in user or 401; it also refuses while a password change is pending.
func (c *core) upCaller(ctx context.Context) (*authn.User, *authn.Session, error) {
	markDecided(ctx)
	u, ok := authn.UserFromContext(ctx)
	s, ok2 := authn.SessionFromContext(ctx)
	if !ok || !ok2 {
		return nil, nil, errUnauthenticated()
	}
	if u.MustChangePassword {
		return nil, nil, &ProblemError{Status: http.StatusForbidden, Code: "password_change_required"}
	}
	return u, s, nil
}

// upShareOwner prefixes the owner of an upload made through an upload-request link.
const upShareOwner = "share:"

func upIsShare(up *tusd.Upload) bool { return strings.HasPrefix(up.Owner, upShareOwner) }

func upShareOpts(up *tusd.Upload) []auditlog.Option {
	if id := up.Extra["share_id"]; id != "" && upIsShare(up) {
		return []auditlog.Option{sharesActor(id)}
	}
	return nil
}

// upShareCookie hands the ef_share cookie (set by the unlock operations) to
// the share checks; the share middleware of the API only does so under
// /public/shares/.
func upShareCookie(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ck, err := r.Cookie(ShareCookieName); err == nil && ck.Value != "" {
			r = r.WithContext(WithShareCookie(r.Context(), ck.Value))
		}
		next.ServeHTTP(w, r)
	})
}

// shareTarget re-validates the upload-request link of an upload (revocation,
// expiry, switches, password or OTP, the creator's permission) and checks it is
// still the link the upload began with.
func (h *upHooks) shareTarget(ctx context.Context, up *tusd.Upload) (ShareUploadTarget, error) {
	srv := &Server{core: h.c}
	st, err := srv.ShareUploadTarget(ctx, up.Extra["share_token"], "")
	if err != nil {
		return st, err
	}
	if st.ShareID != up.Extra["share_id"] || upShareOwner+st.ShareID != up.Owner {
		return st, errNotFound()
	}
	return st, nil
}

// upResolveShare validates the metadata of an anonymous upload through an
// upload-request link. The destination is the shared folder (plus an existing
// relative_path inside it); the project comes from the link, never from the
// request; files never replace existing ones (keep_both).
func (h *upHooks) upResolveShare(ctx context.Context, svc *files.Service, token string, meta map[string]string) (*upTarget, ShareUploadTarget, error) {
	if meta["path"] != "" || meta["parent_node_id"] != "" {
		return nil, ShareUploadTarget{}, upBadMeta("path", "not accepted for an upload-request link")
	}
	if meta["filename"] == "" {
		return nil, ShareUploadTarget{}, upBadMeta("filename", "a file name is required")
	}
	if e := strings.TrimSpace(meta["uploader_email"]); e != "" {
		if _, _, ok := sharesEmail(e); !ok {
			return nil, ShareUploadTarget{}, upBadMeta("uploader_email", "Enter a valid email address, or leave it empty.")
		}
	}
	nm, err := paths.ValidateName(meta["filename"])
	if err != nil {
		return nil, ShareUploadTarget{}, upErr(err)
	}
	var rel []string
	if rp := meta["relative_path"]; rp != "" {
		if strings.HasPrefix(rp, "/") || strings.Contains(rp, "\\") {
			return nil, ShareUploadTarget{}, upBadMeta("relative_path", "must be relative")
		}
		for _, seg := range strings.Split(strings.TrimSuffix(rp, "/"), "/") {
			if seg == "" || seg == "." || seg == ".." {
				return nil, ShareUploadTarget{}, upBadMeta("relative_path", "segments must not be empty, . or ..")
			}
			v, err := paths.ValidateName(seg)
			if err != nil {
				return nil, ShareUploadTarget{}, upErr(err)
			}
			rel = append(rel, v)
		}
	}
	srv := &Server{core: h.c}
	st, err := srv.ShareUploadTarget(ctx, token, strings.Join(rel, "/"))
	if err != nil {
		return nil, st, err
	}
	pid, err := ids.Parse(st.ProjectID)
	if err != nil {
		return nil, st, errNotFound()
	}
	t := &upTarget{project: pid, dir: st.Path, name: nm, full: paths.Join(st.Path, nm), conflict: files.ConflictKeepBoth}
	if t.dir == "/" {
		t.dirExists = true
	} else if n, err := svc.GetByPath(ctx, pid, t.dir); err == nil && n.Kind == "dir" {
		t.dirExists, t.dirID = true, n.ID
	} else {
		return nil, st, errNotFound() // anonymous uploaders cannot create folders
	}
	return t, st, nil
}

// upTarget is a validated upload destination.
type upTarget struct {
	project   pgtype.UUID
	dir       string // project path of the destination folder ("/" or "/a/b")
	dirID     pgtype.UUID
	dirExists bool
	name      string
	full      string
	conflict  files.Conflict
	perm      authz.PermSet
}

func upBadMeta(field, msg string) *ProblemError { return validation(field, "invalid", msg) }

func upConflictMode(v string) (files.Conflict, error) {
	switch v {
	case "", "keep_both":
		return files.ConflictKeepBoth, nil
	case "fail":
		return files.ConflictFail, nil
	case "replace":
		return files.ConflictReplace, nil
	case "skip":
		return files.ConflictSkip, nil
	}
	return "", upBadMeta("conflict", "must be fail, replace, keep_both or skip")
}

// upResolve validates the metadata of a creation request into a destination.
// It authorises (PermUpload, plus overwrite for replace, plus create_dirs when
// folders must be created) before it reads anything else about the project.
func (h *upHooks) upResolve(ctx context.Context, svc *files.Service, meta map[string]string) (*upTarget, error) {
	c := h.c
	pid, err := ids.Parse(meta["project_id"])
	if meta["project_id"] == "" || err != nil {
		return nil, upBadMeta("project_id", "a project id is required")
	}
	pidS := ids.String(pid)
	if _, err := c.authz.ForProject(ctx, pidS, "/"); err != nil {
		return nil, err
	}
	conflict, err := upConflictMode(meta["conflict"])
	if err != nil {
		return nil, err
	}
	t := &upTarget{project: pid, conflict: conflict, perm: authz.PermUpload}
	if conflict == files.ConflictReplace {
		t.perm |= authz.PermOverwrite
	}
	var rel []string
	if p := meta["path"]; p != "" {
		// Alternative form: the full project path of the file.
		cp, err := paths.Clean(p)
		if err != nil || cp == "/" {
			return nil, upBadMeta("path", "not a valid file path")
		}
		dir, name := paths.Split(cp)
		t.dir, t.name = dir, name
	} else {
		t.name = meta["filename"]
		if t.name == "" {
			return nil, upBadMeta("filename", "a file name is required")
		}
		t.dir = "/"
		if v := meta["parent_node_id"]; v != "" {
			nid, err := ids.Parse(v)
			if err != nil {
				return nil, upBadMeta("parent_node_id", "not a valid node id")
			}
			par, err := svc.Get(ctx, nid)
			if err != nil || par.ProjectID != pid || par.Kind != "dir" {
				return nil, errNotFound()
			}
			t.dir, t.dirID = par.Path, par.ID
		}
		if rp := meta["relative_path"]; rp != "" {
			if strings.HasPrefix(rp, "/") || strings.Contains(rp, "\\") {
				return nil, upBadMeta("relative_path", "must be relative")
			}
			for _, seg := range strings.Split(strings.TrimSuffix(rp, "/"), "/") {
				if seg == "" || seg == "." || seg == ".." {
					return nil, upBadMeta("relative_path", "segments must not be empty, . or ..")
				}
				v, err := paths.ValidateName(seg)
				if err != nil {
					return nil, upErr(err)
				}
				rel = append(rel, v)
			}
			t.dir = paths.Join(t.dir, strings.Join(rel, "/"))
		}
	}
	nm, err := paths.ValidateName(t.name)
	if err != nil {
		return nil, upErr(err)
	}
	t.name = nm
	t.full = paths.Join(t.dir, t.name)
	// Does the destination folder exist yet?
	if t.dir == "/" {
		t.dirExists = true
	} else if n, err := svc.GetByPath(ctx, pid, t.dir); err == nil && n.Kind == "dir" {
		t.dirExists, t.dirID = true, n.ID
	} else if err == nil {
		return nil, &ProblemError{Status: 409, Code: "parent_not_folder"}
	} else if files.Code(err) != files.CodeNotFound {
		return nil, upErr(err)
	}
	if !t.dirExists {
		t.perm |= authz.PermCreateDirs
	}
	if _, err := c.authz.RequireProject(ctx, pidS, t.dir, t.perm); err != nil {
		return nil, err
	}
	return t, nil
}

// upExtensionAllowed applies the allow and deny lists of the upload settings.
func upExtensionAllowed(name string, st upSettings) bool {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	for _, d := range st.DeniedExtensions {
		if ext == d {
			return false
		}
	}
	if len(st.AllowedExtensions) > 0 {
		for _, a := range st.AllowedExtensions {
			if ext == a {
				return true
			}
		}
		return false
	}
	return true
}

func upExtensionMessage(name string) string {
	if ext := strings.ToLower(path.Ext(name)); ext != "" {
		return "Files of type " + ext + " are not allowed here."
	}
	return "Files without a file extension are not allowed here."
}

func upHumanBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	f, exp := float64(n)/1024, 0
	for f >= 1024 && exp < 4 {
		f /= 1024
		exp++
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") + " " + string("KMGTP"[exp]) + "B"
}

// Create is the fail-closed pre-create hook.
func (h *upHooks) Create(r *http.Request, up *tusd.Upload) error {
	ctx := r.Context()
	c := h.c
	token := up.Meta["share_token"]
	var u *authn.User
	if token == "" {
		var err error
		if u, _, err = c.upCaller(ctx); err != nil {
			return err
		}
	}
	svc, err := c.upFiles()
	if err != nil {
		return err
	}
	if c.d.Ext.UploadStagingDir == "" {
		return unavailable()
	}
	if err := c.upKill(); err != nil {
		return err
	}
	var t *upTarget
	var share ShareUploadTarget
	if token != "" {
		t, share, err = h.upResolveShare(ctx, svc, token, up.Meta)
	} else {
		t, err = h.upResolve(ctx, svc, up.Meta)
	}
	if err != nil {
		return err
	}
	st, err := c.upLoadSettings(ctx)
	if err != nil {
		return err
	}
	if !upExtensionAllowed(t.name, st) {
		return &ProblemError{Status: 400, Code: "name_invalid", Detail: upExtensionMessage(t.name),
			Metadata: map[string]any{"rule": "extension_not_allowed"}}
	}
	if st.MaxFileBytes != nil && up.Length > *st.MaxFileBytes {
		return &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large",
			Detail:   "That file is too large. Files can be up to " + upHumanBytes(*st.MaxFileBytes) + ".",
			Metadata: map[string]any{"limit": *st.MaxFileBytes}}
	}
	if token != "" && share.MaxUploadBytes > 0 && up.Length > share.MaxUploadBytes {
		return &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large",
			Detail:   "That file is too large. This link accepts files up to " + upHumanBytes(share.MaxUploadBytes) + ".",
			Metadata: map[string]any{"limit": share.MaxUploadBytes}}
	}
	if ok, _ := c.upDiskFloor().Check(ctx, up.Length); !ok {
		return &ProblemError{Status: http.StatusInsufficientStorage, Code: "insufficient_storage",
			Detail: "The server is out of storage space. Please try again later.", RetryAfterSeconds: 60}
	}
	if t.dirExists {
		res, err := svc.NameCheck(ctx, t.project, t.dirID, []string{t.name})
		if err != nil {
			return upErr(err)
		}
		if len(res) == 1 && res[0].Exists {
			switch {
			case res[0].Kind == "dir":
				return &ProblemError{Status: 409, Code: "name_conflict"}
			case t.conflict == files.ConflictFail:
				return &ProblemError{Status: 409, Code: "name_conflict"}
			case t.conflict == files.ConflictSkip:
				return &ProblemError{Status: 409, Code: "skipped", Detail: "a file with this name exists and the conflict policy is skip"}
			}
		}
	}
	pr, err := svc.GetProject(ctx, t.project)
	if err != nil {
		return upErr(err)
	}
	if pr.Status == "deleted" { // authz hides deleted projects already; belt and braces
		return errNotFound()
	}
	var uid pgtype.UUID // stays NULL for an anonymous upload-request upload
	if u != nil {
		uid, _ = ids.Parse(u.ID)
	}
	ip := auditlog.FromContext(ctx).IP
	var evOpts []auditlog.Option
	if token != "" {
		evOpts = append(evOpts, sharesActor(share.ShareID))
	}
	err = c.tx(ctx, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.UploadsLockProject(ctx, ids.String(t.project)); err != nil {
			return err
		}
		qt, err := q.UploadsProjectQuota(ctx, t.project)
		if err != nil {
			return err
		}
		if qt.QuotaBytes.Valid && qt.UsedBytes+qt.ReservedBytes+up.Length > qt.QuotaBytes.Int64 {
			return &ProblemError{Status: 409, Code: "quota_exceeded",
				Detail: "This project has run out of storage quota, so the file can't be uploaded.", Metadata: map[string]any{
					"quota_bytes": qt.QuotaBytes.Int64, "used_bytes": qt.UsedBytes + qt.ReservedBytes}}
		}
		tid, _ := ids.Parse(up.ID)
		ins := sqlc.UploadsInsertTransferParams{ID: tid, Direction: "upload", Source: "web", UserID: uid, ProjectID: t.project,
			Path: t.full, BytesExpected: pgtype.Int8{Int64: up.Length, Valid: true},
			ExternalRef: pgtype.Text{String: up.ID, Valid: true}}
		if ip.IsValid() {
			ins.ClientIp = &ip
		}
		if err := q.UploadsInsertTransfer(ctx, ins); err != nil {
			return err
		}
		return c.writeAudit(ctx, tx, h.event(ctx, "file.upload.started", audit.OutcomeSuccess, pr, t.full, t.name, up.ID,
			map[string]any{"bytes": up.Length}, evOpts...))
	})
	if err != nil {
		return upErr(err)
	}
	up.Extra = map[string]string{"project_id": ids.String(t.project), "path": t.full, "conflict": string(t.conflict), "name": t.name}
	if token != "" {
		up.Owner = upShareOwner + share.ShareID
		up.Extra["share_token"], up.Extra["share_id"] = token, share.ShareID
	} else {
		up.Owner = u.ID
	}
	return nil
}

// event builds a file.upload.* audit event for project pr.
func (h *upHooks) event(ctx context.Context, typ string, outcome audit.Outcome, pr files.Project, fullPath, name, transfer string, meta map[string]any, extra ...auditlog.Option) *audit.Event {
	opts := []auditlog.Option{
		auditlog.Project(pr.IDString()), auditlog.Client(pr.ClientID), auditlog.Object("file", "", name),
		func(e *audit.Event) { e.ObjectPath, e.TransferID = fullPath, transfer },
	}
	for k, v := range meta {
		opts = append(opts, auditlog.Meta(k, v))
	}
	opts = append(opts, extra...)
	return auditlog.New(ctx, typ, outcome, opts...)
}

// Access binds an upload to its creator: everyone else sees 404 (I3).
func (h *upHooks) Access(r *http.Request, up *tusd.Upload) error {
	if upIsShare(up) {
		// Upload-request upload: the link must still be valid on every request.
		if _, err := h.shareTarget(r.Context(), up); err != nil {
			return err
		}
		return nil
	}
	u, _, err := h.c.upCaller(r.Context())
	if err != nil {
		return err
	}
	if up.Owner == "" || up.Owner != u.ID {
		return h.c.authz.deny(r.Context(), "upload_owner")
	}
	return nil
}

// Progress records the offset on the transfer row (best effort).
func (h *upHooks) Progress(r *http.Request, up *tusd.Upload, offset int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	tid, err := ids.Parse(up.ID)
	if err != nil {
		return
	}
	if err := h.c.q.UploadsTransferProgress(ctx, sqlc.UploadsTransferProgressParams{ID: tid, Bytes: pgtype.Int8{Int64: offset, Valid: true}}); err != nil {
		h.c.logger().Warn("upload progress", "err", err)
	}
}

func (h *upHooks) project(ctx context.Context, up *tusd.Upload) (files.Project, error) {
	svc, err := h.c.upFiles()
	if err != nil {
		return files.Project{}, err
	}
	pid, err := ids.Parse(up.Extra["project_id"])
	if err != nil {
		return files.Project{}, errNotFound()
	}
	return svc.GetProject(ctx, pid)
}

// Terminate is the client DELETE: file.upload.cancelled, then the files go.
func (h *upHooks) Terminate(r *http.Request, up *tusd.Upload, offset int64) error {
	ctx := r.Context()
	if !upIsShare(up) {
		if _, _, err := h.c.upCaller(ctx); err != nil {
			return err
		}
	}
	if err := h.c.upKill(); err != nil {
		return err
	}
	pr, err := h.project(ctx, up)
	if err != nil {
		return upErr(err)
	}
	tid, _ := ids.Parse(up.ID)
	return upErr(h.c.tx(ctx, func(tx pgx.Tx) error {
		if err := sqlc.New(tx).UploadsEndTransfer(ctx, sqlc.UploadsEndTransferParams{ID: tid, State: "cancelled",
			Bytes: pgtype.Int8{Int64: offset, Valid: true}}); err != nil {
			return err
		}
		return h.c.writeAudit(ctx, tx, h.event(ctx, "file.upload.cancelled", audit.OutcomeSuccess, pr, up.Extra["path"], up.Extra["name"], up.ID,
			map[string]any{"bytes": offset}, upShareOpts(up)...))
	}))
}

// upEnsureDirs creates the missing folders of dir (project path) and returns
// the id of the last one (invalid for the root).
func upEnsureDirs(ctx context.Context, svc *files.Service, a files.Actor, pid pgtype.UUID, dir string) error {
	if dir == "/" {
		return nil
	}
	var parent pgtype.UUID
	cur := "/"
	for _, seg := range paths.Segments(dir) {
		cur = paths.Join(cur, seg)
		n, err := svc.GetByPath(ctx, pid, cur)
		switch {
		case err == nil:
			if n.Kind != "dir" {
				return &files.Error{Code: files.CodeNotFolder}
			}
			parent = n.ID
		case files.Code(err) == files.CodeNotFound:
			n, err = svc.CreateFolder(ctx, a, pid, parent, seg)
			if files.Code(err) == files.CodeNameConflict {
				// A parallel upload of the same folder created it first: use that folder.
				if ex, gerr := svc.GetByPath(ctx, pid, cur); gerr == nil && ex.Kind == "dir" {
					n, err = ex, nil
				}
			}
			if err != nil {
				return err
			}
			parent = n.ID
		default:
			return err
		}
	}
	return nil
}

// Finish ingests the completed staging file (files.Service.IngestFromStaging).
func (h *upHooks) Finish(r *http.Request, up *tusd.Upload, dataPath string) (bool, error) {
	ctx := r.Context()
	c := h.c
	isShare := upIsShare(up)
	if !isShare {
		if _, _, err := c.upCaller(ctx); err != nil {
			return false, err
		}
	}
	svc, err := c.upFiles()
	if err != nil {
		return true, err
	}
	if err := c.upKill(); err != nil {
		return true, err
	}
	pr, err := h.project(ctx, up)
	if err != nil {
		return false, upErr(err)
	}
	mode := files.Conflict(up.Extra["conflict"])
	full := up.Extra["path"]
	dir, _ := paths.Split(full)
	tid := up.ID
	var a files.Actor
	var notifyShare *notify.Share
	if isShare {
		// The link may have been revoked, expired or changed since the upload began.
		st, err := h.shareTarget(ctx, up)
		if err == nil && st.MaxUploadBytes > 0 && up.Length > st.MaxUploadBytes {
			err = &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large",
				Detail: "That file is too large. This link accepts files up to " + upHumanBytes(st.MaxUploadBytes) + "."}
		}
		if err == nil && dir != st.Path && !strings.HasPrefix(dir, strings.TrimRight(st.Path, "/")+"/") {
			err = errNotFound()
		}
		if err != nil {
			return h.finishFailed(ctx, pr, up, err)
		}
		a = st.Actor
		n := st.Notify
		n.File, n.Count, n.EventID = up.Extra["name"], 1, up.ID
		notifyShare = &n
	} else {
		need := authz.PermUpload
		if mode == files.ConflictReplace {
			need |= authz.PermOverwrite
		}
		d, err := c.authz.ForProject(ctx, pr.IDString(), dir)
		if err != nil {
			return false, err
		}
		if !d.Has(need) { // the grant changed while the upload ran
			return false, c.authz.deny(ctx, "upload_finish")
		}
		a = upActor(ctx)
		if err := upEnsureDirs(ctx, svc, upActor(ctx), pr.ID, dir); err != nil {
			return h.finishFailed(ctx, pr, up, err)
		}
	}
	a.InTx = func(ctx context.Context, tx pgx.Tx) error {
		id, _ := ids.Parse(tid)
		if err := sqlc.New(tx).UploadsEndTransfer(ctx, sqlc.UploadsEndTransferParams{ID: id, State: "completed",
			Bytes: pgtype.Int8{Int64: up.Length, Valid: true}}); err != nil {
			return err
		}
		if notifyShare != nil {
			return notify.UploadRequestReceived(ctx, tx, *notifyShare, a.IP.String())
		}
		return nil
	}
	_, err = svc.IngestFromStaging(ctx, files.IngestParams{ProjectID: pr.ID, Path: full, StagingFile: dataPath, Actor: a,
		Conflict: mode, TransferID: tid})
	if err != nil {
		return h.finishFailed(ctx, pr, up, err)
	}
	return false, nil
}

// finishFailed records the failure (or the skip) and decides whether the staging file is kept.
func (h *upHooks) finishFailed(ctx context.Context, pr files.Project, up *tusd.Upload, err error) (bool, error) {
	c := h.c
	code := files.Code(err)
	pe := upErr(err)
	var prob *ProblemError
	if errors.As(pe, &prob) && code == files.CodeInternal {
		code = prob.Code // e.g. not_found: the upload-request link was revoked
	}
	transient := !errors.As(pe, &prob) || prob.Status >= 500
	if transient {
		return true, pe // audit store down or internal error: keep the staging file for a retry
	}
	typ, state, reason := "file.upload.failed", "failed", code
	outcome := audit.OutcomeFailure
	if code == files.CodeSkipped {
		typ, state, reason, outcome = "file.upload.cancelled", "cancelled", "skipped_conflict", audit.OutcomeSuccess
	}
	tid, _ := ids.Parse(up.ID)
	werr := c.tx(ctx, func(tx pgx.Tx) error {
		msg := pgtype.Text{String: reason, Valid: true}
		if err := sqlc.New(tx).UploadsEndTransfer(ctx, sqlc.UploadsEndTransferParams{ID: tid, State: state, Error: msg}); err != nil {
			return err
		}
		opts := []auditlog.Option{auditlog.Meta("reason", reason)}
		if outcome != audit.OutcomeSuccess {
			opts = append(opts, auditlog.Reason(reason))
		}
		ev := h.event(ctx, typ, outcome, pr, up.Extra["path"], up.Extra["name"], up.ID, map[string]any{"bytes": up.Length}, upShareOpts(up)...)
		for _, o := range opts {
			o(ev)
		}
		return c.writeAudit(ctx, tx, ev)
	})
	if werr != nil {
		c.logger().Warn("upload failure not audited", "err", werr)
	}
	return false, pe
}

// ------------------------------------------------------------- the handler

func (c *core) upTusHandler() *tusd.Handler {
	h := &upHooks{c: c}
	t := &tusd.Handler{Dir: c.d.Ext.UploadStagingDir, Base: "/uploads/", Hooks: h, WriteError: c.upWriteError}
	h.tus = t
	return t
}

// NewUploadHandler returns the tus endpoint. Mount it in the main mux at
// "/uploads/" (not under /api/v1):
//
//	mux.Handle("/uploads/", httpapi.NewUploadHandler(app))
//
// It runs the request id, real IP, session load and Origin/CSRF middleware of
// the API (not the JSON body limit and content-type check: chunks are large
// binary bodies). With no storage service or staging directory configured every
// request answers 503 `unavailable`.
func NewUploadHandler(app *App) http.Handler {
	c := app.API.core
	var inner http.Handler
	if c.d.Ext.Files == nil || c.d.Ext.UploadStagingDir == "" {
		inner = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { WriteProblem(w, r, unavailable()) })
	} else {
		inner = c.upTusHandler()
	}
	chain := []func(http.Handler) http.Handler{c.requestID, c.realIP, c.loadSession, upShareCookie, c.originAndCSRF}
	h := inner
	for i := len(chain) - 1; i >= 0; i-- {
		h = chain[i](h)
	}
	return h
}

// PurgeAbandonedUploads is the worker job of storage.md section 5.3: uploads
// idle for abandon_after_hours are removed from staging, their transfer row
// ends cancelled and file.upload.abandoned (bytes received) is audited. Orphan
// files without a transfer row are removed silently. It returns the number of
// uploads removed.
func PurgeAbandonedUploads(ctx context.Context, app *App) (int, error) {
	c := app.API.core
	if c.d.Ext.Files == nil || c.d.Ext.UploadStagingDir == "" {
		return 0, nil
	}
	st, err := c.upLoadSettings(ctx)
	if err != nil {
		return 0, err
	}
	svc := c.d.Ext.Files
	t := c.upTusHandler()
	return t.PurgeIdle(ctx, time.Duration(st.AbandonAfterHours)*time.Hour, func(ctx context.Context, in tusd.Info) error {
		tid, err := ids.Parse(in.ID)
		if err != nil {
			return nil
		}
		tr, err := c.q.UploadsGetTransfer(ctx, tid)
		if err != nil {
			return nil // no transfer row: an orphan, remove silently
		}
		if tr.State != "started" && tr.State != "in_progress" && tr.State != "finalizing" {
			return nil // already terminal
		}
		pr, err := svc.GetProject(ctx, tr.ProjectID)
		if err != nil {
			return nil // project gone
		}
		return c.tx(ctx, func(tx pgx.Tx) error {
			if err := sqlc.New(tx).UploadsEndTransfer(ctx, sqlc.UploadsEndTransferParams{ID: tid, State: "cancelled",
				Bytes: pgtype.Int8{Int64: in.Offset, Valid: true}, Error: pgtype.Text{String: "abandoned", Valid: true}}); err != nil {
				return err
			}
			now := time.Now().UTC()
			ev := &audit.Event{
				ID: audit.NewUUIDv7(now), OccurredAt: now, EventType: "file.upload.abandoned", Category: "file", Outcome: audit.OutcomeSuccess, Severity: audit.SevInfo,
				ActorType: audit.ActorSystem, Source: "worker", ClientID: pr.ClientID, ProjectID: pr.IDString(),
				ObjectType: "file", ObjectName: path.Base(tr.Path), ObjectPath: tr.Path, TransferID: in.ID,
				Metadata: map[string]any{"bytes": in.Offset},
			}
			return c.writeAudit(ctx, tx, ev)
		})
	})
}
