// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// Share links, authenticated side (Phase 7): create, list, get, update, revoke,
// accesses and the administration list. The public side is in h_publicshares.go.
//
// Spec gaps (see the report): ShareCreate has no recipient list, so
// notify.ShareLinkCreated is not called; ShareUpdate cannot tell an absent
// field from null, so updateShare clears with sentinels (empty string,
// 0, or a timestamp at or before the Unix epoch).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	sharesLockWindow  = 15 * time.Minute
	sharesMaxAttempts = 5
	sharesPageDefault = 50
	sharesPageMax     = 200
)

type sharesView = sqlc.ListShareViewsRow

func sharesLockSeconds() int32 { return int32(sharesLockWindow / time.Second) }

func sharesConflict(code string) *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: code}
}

// ------------------------------------------------------------------ policy

type sharesPolicy struct {
	RequireExpiry       bool `json:"require_expiry"`
	MaxExpiryDays       int  `json:"max_expiry_days"`
	RequirePassword     bool `json:"require_password"`
	AllowUploadRequests bool `json:"allow_upload_requests"`
}

// sharesPolicyLoad reads the 'sharing' settings section (defaults when absent).
func (s *Server) sharesPolicyLoad(ctx context.Context) (sharesPolicy, error) {
	p := sharesPolicy{MaxExpiryDays: 90, AllowUploadRequests: true}
	row, err := s.q.GetSettingsSection(ctx, "sharing")
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(row.Value, &p); err != nil {
		return sharesPolicy{MaxExpiryDays: 90, AllowUploadRequests: true}, nil
	}
	if p.MaxExpiryDays <= 0 {
		p.MaxExpiryDays = 90
	}
	return p, nil
}

// ------------------------------------------------------------- view mapping

func sharesUUID(u pgtype.UUID) gen.Uuid { return gen.Uuid(u.Bytes) }

func sharesTimePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// sharesClientOf is the client recorded on share audit events: the project's
// primary client, else the creator's.
func sharesClientOf(v sharesView) string {
	switch {
	case v.PrimaryClientID.Valid:
		return ids.String(v.PrimaryClientID)
	case v.CreatorClientID.Valid:
		return ids.String(v.CreatorClientID)
	}
	return ""
}

func sharesLabel(v sharesView) string {
	if v.Label.Valid && v.Label.String != "" {
		return v.Label.String
	}
	return v.NodeName.String
}

// sharesBlock explains why the link's policy or its creator's permissions
// block it right now ("" = fine). Every access re-evaluates this (I6, T16).
func (s *Server) sharesBlock(ctx context.Context, v sharesView) (string, error) {
	if !v.NodeKind.Valid {
		return "node_missing", nil
	}
	if v.CreatorKind == "client" {
		switch {
		case !v.ClientStatus.Valid || v.ClientStatus.String != "active":
			return "client_inactive", nil
		case !v.ClientSharingEnabled.Bool:
			return "sharing_disabled_client", nil
		case v.Kind == "upload_request" && !v.ClientUploadRequestsEnabled.Bool:
			return "upload_requests_disabled_client", nil
		}
	}
	if v.Kind == "upload_request" {
		pol, err := s.sharesPolicyLoad(ctx)
		if err != nil {
			return "", err
		}
		if !pol.AllowUploadRequests {
			return "upload_requests_disabled", nil
		}
	}
	need := authz.PermShare | authz.PermDownload
	if v.Kind == "upload_request" {
		need = authz.PermShare | authz.PermUpload
	}
	d, err := s.authz.a.Effective(ctx, ids.String(v.CreatedBy), ids.String(v.ProjectID), v.NodePath.String, s.now())
	if err != nil {
		return "", err
	}
	if d.Has(need) {
		return "", nil
	}
	switch {
	case d.HasReason(authz.ReasonUserInactive):
		return "creator_suspended", nil
	case d.HasReason(authz.ReasonClientInactive):
		return "client_inactive", nil
	case d.HasReason(authz.ReasonShareGlobalOff):
		return "sharing_disabled_global", nil
	case d.HasReason(authz.ReasonShareProjectOff):
		return "sharing_disabled_project", nil
	case d.HasReason(authz.ReasonShareWithheld):
		return "sharing_withheld_by_grant", nil
	}
	return "creator_permission_lost", nil
}

func (s *Server) sharesStatus(ctx context.Context, v sharesView) (gen.ShareStatus, error) {
	switch {
	case v.RevokedAt.Valid:
		return gen.ShareStatusRevoked, nil
	case v.IsExpired:
		return gen.ShareStatusExpired, nil
	case v.IsLocked:
		return gen.ShareStatusLocked, nil
	}
	why, err := s.sharesBlock(ctx, v)
	if err != nil {
		return "", err
	}
	if why != "" {
		return gen.ShareStatusDisabled, nil
	}
	return gen.ShareStatusActive, nil
}

func (s *Server) sharesLink(ctx context.Context, v sharesView, totals bool) (gen.ShareLink, error) {
	st, err := s.sharesStatus(ctx, v)
	if err != nil {
		return gen.ShareLink{}, err
	}
	ref := gen.ShareNodeRef{Id: sharesUUID(v.NodeID), Name: v.NodeName.String, Kind: gen.NodeKind(v.NodeKind.String)}
	if v.NodePath.Valid {
		p := v.NodePath.String
		ref.Path = &p
	}
	if totals && v.NodeKind.Valid {
		c, b, err := s.sharesTotals(ctx, v)
		if err != nil {
			return gen.ShareLink{}, err
		}
		ref.FileCount, ref.TotalBytes = &c, &b
	}
	code := v.ProjectCode
	username := v.CreatorUsername
	notify, otp := v.NotifyOnDownload, v.RequireEmailOtp
	l := gen.ShareLink{
		Id: sharesUUID(v.ID), Kind: gen.ShareKind(v.Kind), Status: st,
		Project:   gen.ProjectRef{Id: sharesUUID(v.ProjectID), Name: v.ProjectName, Code: &code},
		Node:      ref,
		CreatedBy: gen.UserRef{Id: sharesUUID(v.CreatedBy), DisplayName: v.CreatorName, Username: &username},
		CreatedAt: v.CreatedAt.Time, PasswordProtected: v.PasswordHash.Valid, RequireEmailOtp: &otp,
		DownloadCount: int(v.DownloadCount), NotifyOnDownload: &notify,
		ExpiresAt: sharesTimePtr(v.ExpiresAt), LastAccessedAt: sharesTimePtr(v.LastAccessedAt), RevokedAt: sharesTimePtr(v.RevokedAt),
	}
	if v.Label.Valid {
		l.Label = &v.Label.String
	}
	if v.RevokeReason.Valid {
		l.RevokeReason = &v.RevokeReason.String
	}
	domains := append([]string{}, v.AllowedEmailDomains...)
	l.AllowedEmailDomains = &domains
	if v.MaxDownloads.Valid {
		n := int(v.MaxDownloads.Int32)
		l.MaxDownloads = &n
	}
	if v.MaxUploadBytes.Valid {
		n := v.MaxUploadBytes.Int64
		l.MaxUploadBytes = &n
	}
	return l, nil
}

// sharesTotals counts the files and bytes the link covers.
func (s *Server) sharesTotals(ctx context.Context, v sharesView) (int, int64, error) {
	if v.NodeKind.String == "file" {
		n, err := s.q.GetNode(ctx, v.NodeID)
		if err != nil {
			return 0, 0, err
		}
		return 1, n.SizeBytes.Int64, nil
	}
	t, err := s.q.ShareSubtreeTotals(ctx, sqlc.ShareSubtreeTotalsParams{ProjectID: v.ProjectID, Prefix: strings.TrimRight(v.NodePath.String, "/") + "/"})
	if err != nil {
		return 0, 0, err
	}
	return int(t.FileCount), t.TotalBytes, nil
}

func (s *Server) sharesGet(ctx context.Context, id pgtype.UUID) (sharesView, error) {
	rows, err := s.q.ListShareViews(ctx, sqlc.ListShareViewsParams{LockSeconds: sharesLockSeconds(), ID: id, Lim: 1})
	if err != nil {
		return sharesView{}, err
	}
	if len(rows) == 0 {
		return sharesView{}, store.ErrNotFound
	}
	return rows[0], nil
}

// ------------------------------------------------------------- audit helpers

// sharesActor makes the event's actor the link, whatever session the caller
// may also hold.
func sharesActor(shareID string) auditlog.Option {
	return func(e *audit.Event) {
		e.ActorType, e.ActorUserID, e.ActorUsername, e.ActorKind, e.ActorRole = audit.ActorShareLink, "", "share:"+shareID, "", ""
		e.Source = "share"
	}
}

func sharesObject(v sharesView) auditlog.Option {
	return auditlog.Object("share", ids.String(v.ID), sharesLabel(v))
}

// sharesMgmtEvent builds a management event (created, updated, revoked) by a signed-in user.
func sharesMgmtEvent(ctx context.Context, typ string, v sharesView, opts ...auditlog.Option) *audit.Event {
	base := []auditlog.Option{sharesObject(v), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v))}
	return auditlog.New(ctx, typ, audit.OutcomeSuccess, append(base, opts...)...)
}

// --------------------------------------------------------------- pagination

func sharesLimit(l *int) int {
	switch {
	case l == nil || *l <= 0:
		return sharesPageDefault
	case *l > sharesPageMax:
		return sharesPageMax
	}
	return *l
}

// sharesPage lists views newest first. The database narrows revoked, expired
// and locked; "active" and "disabled" depend on live permission evaluation
// and are filtered here.
func (s *Server) sharesPage(ctx context.Context, base sqlc.ListShareViewsParams, cursor *string, limitIn *int, filter *gen.ShareStatus) (gen.ShareLinkPage, error) {
	limit := sharesLimit(limitIn)
	base.LockSeconds = sharesLockSeconds()
	if cursor != nil && *cursor != "" {
		after, err := store.DecodeCursor(*cursor)
		if err != nil {
			return gen.ShareLinkPage{}, &ProblemError{Status: 400, Code: "validation_failed", Errors: []gen.FieldError{{Field: "cursor", Code: "invalid"}}}
		}
		base.After = after
	}
	if filter != nil {
		switch *filter {
		case gen.ShareStatusRevoked, gen.ShareStatusExpired, gen.ShareStatusLocked:
			base.DbStatus = pgtype.Text{String: string(*filter), Valid: true}
		default:
			base.DbStatus = pgtype.Text{String: "live", Valid: true}
		}
	}
	batch := int32(limit + 1)
	out := gen.ShareLinkPage{Items: []gen.ShareLink{}}
	var last pgtype.UUID
loop:
	for iter := 0; iter < 20; iter++ {
		base.Lim = batch
		rows, err := s.q.ListShareViews(ctx, base)
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			if len(out.Items) == limit {
				c := store.EncodeCursor(last)
				out.NextCursor = &c
				break loop
			}
			base.After = r.ID
			l, err := s.sharesLink(ctx, r, false)
			if err != nil {
				return out, err
			}
			if filter != nil && l.Status != *filter {
				continue
			}
			out.Items = append(out.Items, l)
			last = r.ID
		}
		if int32(len(rows)) < batch {
			break
		}
	}
	return out, nil
}

// ------------------------------------------------------------------- create

func sharesNewToken() (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, sharesHashToken(token), nil
}

func sharesHashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func sharesDomains(in *[]string) ([]string, *ProblemError) {
	if in == nil {
		return []string{}, nil
	}
	out := make([]string, 0, len(*in))
	for _, d := range *in {
		d = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
		if d == "" || len(d) > 253 || !strings.Contains(d, ".") || strings.ContainsAny(d, " @/") {
			return nil, validation("allowed_email_domains", "invalid", "Enter domains such as example.com")
		}
		out = append(out, d)
	}
	return out, nil
}

func sharesPassword(pw string) *ProblemError {
	if len(pw) < 8 || len(pw) > 256 {
		return validation("password", "invalid", "Use a password of 8 to 256 characters")
	}
	return nil
}

// CreateShare implements POST /shares.
func (s *Server) CreateShare(ctx context.Context, req gen.CreateShareRequestObject) (gen.CreateShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	if b.Kind != gen.ShareKindDownload && b.Kind != gen.ShareKindUploadRequest {
		return nil, validation("kind", "invalid", "Unknown link kind")
	}
	node, err := s.q.GetNode(ctx, pgtype.UUID{Bytes: b.NodeId, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, s.authz.deny(ctx, "share_node")
		}
		return nil, err
	}
	projectID := ids.String(node.ProjectID)
	d, err := s.authz.ForProject(ctx, projectID, node.Path)
	if err != nil {
		return nil, err
	}
	need := authz.PermDownload
	if b.Kind == gen.ShareKindUploadRequest {
		need = authz.PermUpload
	}
	if !d.Has(need) {
		return nil, s.authz.deny(ctx, "share_permission")
	}
	if !d.CanShare() {
		if d.HasReason(authz.ReasonShareGlobalOff) || d.HasReason(authz.ReasonShareProjectOff) {
			return nil, sharesConflict("sharing_disabled")
		}
		return nil, s.authz.deny(ctx, "share_withheld")
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, err
	}
	if subj.User.Kind == authz.KindClient {
		cl, err := s.q.GetClient(ctx, pgtype.UUID{Bytes: mustUUIDBytes(subj.User.ClientID), Valid: true})
		if err != nil {
			return nil, err
		}
		if !cl.SharingEnabled || (b.Kind == gen.ShareKindUploadRequest && !cl.UploadRequestsEnabled) {
			return nil, sharesConflict("sharing_disabled")
		}
	}
	if b.RequireEmailOtp != nil && *b.RequireEmailOtp {
		if ok, err := s.emailConfigured(ctx); err != nil {
			return nil, err
		} else if !ok {
			return nil, validation("require_email_otp", "email_not_configured", emailOffShareCode)
		}
	}
	pol, err := s.sharesPolicyLoad(ctx)
	if err != nil {
		return nil, err
	}
	if b.Kind == gen.ShareKindUploadRequest {
		if !pol.AllowUploadRequests {
			return nil, sharesConflict("sharing_disabled")
		}
		if node.Kind != "dir" {
			return nil, validation("node_id", "folder_required", "Upload-request links accept only folders")
		}
	}
	if b.Kind == gen.ShareKindDownload && node.Kind == "file" && s.d.Ext.Scan != nil {
		dec, err := s.d.Ext.Scan.CheckNode(ctx, node)
		if err != nil {
			return nil, err
		}
		if !dec.Allowed {
			return nil, sharesConflict("scan_hold")
		}
	}
	now := s.now()
	var expires pgtype.Timestamptz
	switch {
	case b.ExpiresAt != nil:
		if !b.ExpiresAt.After(now) {
			return nil, validation("expires_at", "invalid", "The expiry must be in the future")
		}
		if b.ExpiresAt.After(now.Add(time.Duration(pol.MaxExpiryDays) * 24 * time.Hour)) {
			return nil, validation("expires_at", "too_far", "The expiry exceeds the sharing policy maximum")
		}
		expires = pgtype.Timestamptz{Time: *b.ExpiresAt, Valid: true}
	case pol.RequireExpiry:
		return nil, validation("expires_at", "required", "Links must have an expiry date. Choose when this link should stop working.")
	}
	prm := sqlc.InsertShareLinkParams{ID: ids.NewUUID(), Kind: string(b.Kind), ProjectID: node.ProjectID, NodeID: node.ID,
		CreatedBy: pgtype.UUID{Bytes: mustUUIDBytes(p.User.ID), Valid: true}, ExpiresAt: expires,
		NotifyOnDownload: b.NotifyOnDownload != nil && *b.NotifyOnDownload,
		RequireEmailOtp:  b.RequireEmailOtp != nil && *b.RequireEmailOtp}
	if b.Label != nil && strings.TrimSpace(*b.Label) != "" {
		l := strings.TrimSpace(*b.Label)
		if len(l) > 200 {
			return nil, validation("label", "too_long", "Use at most 200 characters")
		}
		prm.Label = pgtype.Text{String: l, Valid: true}
	}
	if b.Password != nil && *b.Password != "" {
		if pe := sharesPassword(*b.Password); pe != nil {
			return nil, pe
		}
		h, err := s.d.Hasher.Hash(ctx, *b.Password)
		if err != nil {
			return nil, err
		}
		prm.PasswordHash = pgtype.Text{String: h, Valid: true}
	} else if pol.RequirePassword {
		return nil, validation("password", "required", "A password is required")
	}
	if prm.AllowedEmailDomains, err = sharesDomainsOrErr(b.AllowedEmailDomains); err != nil {
		return nil, err
	}
	if b.MaxDownloads != nil {
		if *b.MaxDownloads < 1 {
			return nil, validation("max_downloads", "invalid", "Use at least 1")
		}
		prm.MaxDownloads = pgtype.Int4{Int32: int32(*b.MaxDownloads), Valid: true}
	}
	if b.MaxUploadBytes != nil {
		if *b.MaxUploadBytes < 1 || b.Kind != gen.ShareKindUploadRequest {
			return nil, validation("max_upload_bytes", "invalid", "Only upload-request links take an upload limit")
		}
		prm.MaxUploadBytes = pgtype.Int8{Int64: *b.MaxUploadBytes, Valid: true}
	}
	token, hash, err := sharesNewToken()
	if err != nil {
		return nil, err
	}
	prm.TokenHash = hash
	var view sharesView
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if err := q.InsertShareLink(ctx, prm); err != nil {
			return err
		}
		rows, err := q.ListShareViews(ctx, sqlc.ListShareViewsParams{LockSeconds: sharesLockSeconds(), ID: prm.ID, Lim: 1})
		if err != nil || len(rows) == 0 {
			return errors.Join(err, store.ErrNotFound)
		}
		view = rows[0]
		meta := []auditlog.Option{auditlog.Meta("permissions", string(b.Kind))}
		if expires.Valid {
			meta = append(meta, auditlog.Meta("expires_at", expires.Time.UTC().Format(time.RFC3339)))
		}
		return s.writeAudit(ctx, tx, sharesMgmtEvent(ctx, "share.link.created", view, meta...))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	link, err := s.sharesLink(ctx, view, true)
	if err != nil {
		return nil, err
	}
	return gen.CreateShare201JSONResponse{Share: link, Token: token,
		Url: strings.TrimRight(s.d.PublicURL, "/") + "/s/" + token}, nil
}

func sharesDomainsOrErr(in *[]string) ([]string, error) {
	d, pe := sharesDomains(in)
	if pe != nil {
		return nil, pe
	}
	return d, nil
}

func mustUUIDBytes(s string) [16]byte {
	u, _ := ids.Parse(s)
	return u.Bytes
}

// -------------------------------------------------------------------- lists

// ListShares implements GET /shares (own links, or the client master's team).
func (s *Server) ListShares(ctx context.Context, req gen.ListSharesRequestObject) (gen.ListSharesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	base := sqlc.ListShareViewsParams{}
	if req.Params.ProjectId != nil {
		base.ProjectID = pgtype.UUID{Bytes: *req.Params.ProjectId, Valid: true}
	}
	if req.Params.Scope != nil && *req.Params.Scope == "team" {
		subj, err := s.subject(ctx)
		if err != nil {
			return nil, err
		}
		if subj.Client == nil {
			return nil, s.authz.deny(ctx, "share_scope")
		}
		if _, err := s.requireClientScope(ctx, subj.Client.ID, authz.CapTeamManage); err != nil {
			return nil, err
		}
		base.CreatorClientID = pgtype.UUID{Bytes: mustUUIDBytes(subj.Client.ID), Valid: true}
	} else {
		base.CreatedBy = pgtype.UUID{Bytes: mustUUIDBytes(p.User.ID), Valid: true}
	}
	page, err := s.sharesPage(ctx, base, req.Params.Cursor, req.Params.Limit, req.Params.Status)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ListShares200JSONResponse(page), nil
}

// ListAllShares implements GET /admin/shares.
func (s *Server) ListAllShares(ctx context.Context, req gen.ListAllSharesRequestObject) (gen.ListAllSharesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSharesManageAll); err != nil {
		return nil, err
	}
	base := sqlc.ListShareViewsParams{}
	if req.Params.ProjectId != nil {
		base.ProjectID = pgtype.UUID{Bytes: *req.Params.ProjectId, Valid: true}
	}
	if req.Params.ClientId != nil {
		base.ClientID = pgtype.UUID{Bytes: *req.Params.ClientId, Valid: true}
	}
	if req.Params.Q != nil && strings.TrimSpace(*req.Params.Q) != "" {
		base.Q = pgtype.Text{String: strings.TrimSpace(*req.Params.Q), Valid: true}
	}
	page, err := s.sharesPage(ctx, base, req.Params.Cursor, req.Params.Limit, req.Params.Status)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ListAllShares200JSONResponse(page), nil
}

// -------------------------------------------------------- single-link access

// sharesAccess loads a link and checks the caller may manage it: the creator,
// shares.manage_all, or (master) the client master of the creator's client.
func (s *Server) sharesAccess(ctx context.Context, id gen.Uuid, allowMaster, allowManageAll bool) (Principal, sharesView, error) {
	p, err := s.requireSession(ctx)
	if err != nil {
		return p, sharesView{}, err
	}
	v, err := s.sharesGet(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return p, v, s.authz.deny(ctx, "share")
		}
		return p, v, err
	}
	if ids.String(v.CreatedBy) == p.User.ID {
		return p, v, nil
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return p, v, err
	}
	if allowManageAll && authz.Can(subj, authz.CapSharesManageAll) {
		return p, v, nil
	}
	if allowMaster && subj.Client != nil && v.CreatorClientID.Valid && ids.String(v.CreatorClientID) == subj.Client.ID &&
		authz.Can(subj, authz.CapTeamManage) {
		return p, v, nil
	}
	return p, v, s.authz.deny(ctx, "share")
}

// GetShare implements GET /shares/{share_id}.
func (s *Server) GetShare(ctx context.Context, req gen.GetShareRequestObject) (gen.GetShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, v, err := s.sharesAccess(ctx, req.ShareId, true, true)
	if err != nil {
		return nil, err
	}
	l, err := s.sharesLink(ctx, v, true)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetShare200JSONResponse(l), nil
}

// UpdateShare implements PATCH /shares/{share_id}.
func (s *Server) UpdateShare(ctx context.Context, req gen.UpdateShareRequestObject) (gen.UpdateShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, v, err := s.sharesAccess(ctx, req.ShareId, false, true)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if v.RevokedAt.Valid {
		return nil, sharesConflict("share_revoked")
	}
	b := req.Body
	prm := sqlc.UpdateShareLinkParams{ID: v.ID}
	var fields []any
	if b.Label != nil {
		prm.SetLabel = true
		if l := strings.TrimSpace(*b.Label); l != "" {
			if len(l) > 200 {
				return nil, validation("label", "too_long", "Use at most 200 characters")
			}
			prm.Label = pgtype.Text{String: l, Valid: true}
		}
		fields = append(fields, "label")
	}
	if b.ExpiresAt != nil {
		prm.SetExpires = true
		if b.ExpiresAt.Unix() > 0 {
			pol, err := s.sharesPolicyLoad(ctx)
			if err != nil {
				return nil, err
			}
			if !b.ExpiresAt.After(s.now()) {
				return nil, validation("expires_at", "invalid", "The expiry must be in the future")
			}
			if b.ExpiresAt.After(s.now().Add(time.Duration(pol.MaxExpiryDays) * 24 * time.Hour)) {
				return nil, validation("expires_at", "too_far", "The expiry exceeds the sharing policy maximum")
			}
			prm.ExpiresAt = pgtype.Timestamptz{Time: *b.ExpiresAt, Valid: true}
		} else if pol, err := s.sharesPolicyLoad(ctx); err != nil {
			return nil, err
		} else if pol.RequireExpiry {
			return nil, validation("expires_at", "required", "Links must have an expiry date. Choose when this link should stop working.")
		}
		fields = append(fields, "expires_at")
	}
	if b.Password != nil {
		prm.SetPassword = true
		if *b.Password != "" {
			if pe := sharesPassword(*b.Password); pe != nil {
				return nil, pe
			}
			h, err := s.d.Hasher.Hash(ctx, *b.Password)
			if err != nil {
				return nil, err
			}
			prm.PasswordHash = pgtype.Text{String: h, Valid: true}
		}
		fields = append(fields, "password")
	}
	if b.RequireEmailOtp != nil {
		prm.RequireEmailOtp = pgtype.Bool{Bool: *b.RequireEmailOtp, Valid: true}
		fields = append(fields, "require_email_otp")
	}
	if b.AllowedEmailDomains != nil {
		prm.SetDomains = true
		if prm.AllowedEmailDomains, err = sharesDomainsOrErr(b.AllowedEmailDomains); err != nil {
			return nil, err
		}
		fields = append(fields, "allowed_email_domains")
	}
	if b.MaxDownloads != nil {
		prm.SetMaxDownloads = true
		if *b.MaxDownloads < 0 {
			return nil, validation("max_downloads", "invalid", "Use 1 or more, or 0 to remove the limit")
		}
		if *b.MaxDownloads > 0 {
			prm.MaxDownloads = pgtype.Int4{Int32: int32(*b.MaxDownloads), Valid: true}
		}
		fields = append(fields, "max_downloads")
	}
	if b.MaxUploadBytes != nil {
		if v.Kind != "upload_request" || *b.MaxUploadBytes < 0 {
			return nil, validation("max_upload_bytes", "invalid", "Only upload-request links take an upload limit")
		}
		prm.SetMaxUpload = true
		if *b.MaxUploadBytes > 0 {
			prm.MaxUploadBytes = pgtype.Int8{Int64: *b.MaxUploadBytes, Valid: true}
		}
		fields = append(fields, "max_upload_bytes")
	}
	if b.NotifyOnDownload != nil {
		prm.NotifyOnDownload = pgtype.Bool{Bool: *b.NotifyOnDownload, Valid: true}
		fields = append(fields, "notify_on_download")
	}
	var out sharesView
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if len(fields) > 0 {
			if err := q.UpdateShareLink(ctx, prm); err != nil {
				return err
			}
		}
		rows, err := q.ListShareViews(ctx, sqlc.ListShareViewsParams{LockSeconds: sharesLockSeconds(), ID: v.ID, Lim: 1})
		if err != nil || len(rows) == 0 {
			return errors.Join(err, store.ErrNotFound)
		}
		out = rows[0]
		return s.writeAudit(ctx, tx, sharesMgmtEvent(ctx, "share.link.updated", out,
			auditlog.NewValue(map[string]any{"fields": fields})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	l, err := s.sharesLink(ctx, out, true)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateShare200JSONResponse(l), nil
}

func (s *Server) sharesRevoke(ctx context.Context, p Principal, v sharesView, reason string) (gen.ShareLink, error) {
	var out sharesView
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		prm := sqlc.RevokeShareLinkParams{ID: v.ID, RevokedBy: pgtype.UUID{Bytes: mustUUIDBytes(p.User.ID), Valid: true}}
		if reason != "" {
			prm.Reason = pgtype.Text{String: reason, Valid: true}
		}
		n, err := q.RevokeShareLink(ctx, prm)
		if err != nil {
			return err
		}
		rows, err := q.ListShareViews(ctx, sqlc.ListShareViewsParams{LockSeconds: sharesLockSeconds(), ID: v.ID, Lim: 1})
		if err != nil || len(rows) == 0 {
			return errors.Join(err, store.ErrNotFound)
		}
		out = rows[0]
		if n == 0 { // already revoked: idempotent, no second event
			return nil
		}
		var opts []auditlog.Option
		if reason != "" {
			opts = append(opts, auditlog.Meta("reason", reason))
		}
		return s.writeAudit(ctx, tx, sharesMgmtEvent(ctx, "share.link.revoked", out, opts...))
	})
	if err != nil {
		return gen.ShareLink{}, mapErr(err)
	}
	l, err := s.sharesLink(ctx, out, true)
	return l, mapErr(err)
}

func sharesReason(b *gen.RevokeShareRequest) (string, error) {
	if b == nil || b.Reason == nil {
		return "", nil
	}
	r := strings.TrimSpace(*b.Reason)
	if len(r) > 500 {
		return "", validation("reason", "too_long", "Use at most 500 characters")
	}
	return r, nil
}

// RevokeShare implements POST /shares/{share_id}/revoke.
func (s *Server) RevokeShare(ctx context.Context, req gen.RevokeShareRequestObject) (gen.RevokeShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, v, err := s.sharesAccess(ctx, req.ShareId, true, true)
	if err != nil {
		return nil, err
	}
	reason, err := sharesReason(req.Body)
	if err != nil {
		return nil, err
	}
	l, err := s.sharesRevoke(ctx, p, v, reason)
	if err != nil {
		return nil, err
	}
	return gen.RevokeShare200JSONResponse(l), nil
}

// AdminRevokeShare implements POST /admin/shares/{share_id}/revoke.
func (s *Server) AdminRevokeShare(ctx context.Context, req gen.AdminRevokeShareRequestObject) (gen.AdminRevokeShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapSharesManageAll); err != nil {
		return nil, err
	}
	p, _ := s.requireSession(ctx)
	v, err := s.sharesGet(ctx, pgtype.UUID{Bytes: req.ShareId, Valid: true})
	if err != nil {
		return nil, mapErr(err)
	}
	reason, err := sharesReason(req.Body)
	if err != nil {
		return nil, err
	}
	l, err := s.sharesRevoke(ctx, p, v, reason)
	if err != nil {
		return nil, err
	}
	return gen.AdminRevokeShare200JSONResponse(l), nil
}

// ------------------------------------------------------------------ accesses

// ListShareAccesses implements GET /shares/{share_id}/accesses. Entries come
// from the audit log (object = the link); no IP or user agent is returned.
func (s *Server) ListShareAccesses(ctx context.Context, req gen.ListShareAccessesRequestObject) (gen.ListShareAccessesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, v, err := s.sharesAccess(ctx, req.ShareId, false, true)
	if err != nil {
		return nil, err
	}
	limit := sharesLimit(req.Params.Limit)
	var after pgtype.UUID
	if req.Params.Cursor != nil && *req.Params.Cursor != "" {
		if after, err = store.DecodeCursor(*req.Params.Cursor); err != nil {
			return nil, validation("cursor", "invalid", "Invalid cursor")
		}
	}
	rows, err := s.d.DB.Query(ctx, `SELECT e.id, e.occurred_at, e.event_type, e.outcome, e.new_value->>'file', e.new_value->>'email'
		FROM audit.events e
		WHERE e.object_type = 'share' AND e.object_id = $1
		  AND e.event_type NOT IN ('share.link.created','share.link.updated','share.link.revoked')
		  AND ($2::uuid IS NULL OR e.id < $2::uuid)
		ORDER BY e.id DESC LIMIT $3`, v.ID, after, limit+1)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := gen.ShareAccessPage{Items: []gen.ShareAccess{}}
	var last pgtype.UUID
	for rows.Next() {
		var (
			id         pgtype.UUID
			at         time.Time
			typ, oc    string
			name, mail pgtype.Text
		)
		if err := rows.Scan(&id, &at, &typ, &oc, &name, &mail); err != nil {
			return nil, mapErr(err)
		}
		if len(out.Items) == limit {
			c := store.EncodeCursor(last)
			out.NextCursor = &c
			break
		}
		a := gen.ShareAccess{Id: sharesUUID(id), OccurredAt: at, EventType: typ, Outcome: gen.Outcome(oc)}
		if name.Valid {
			a.FileName = &name.String
		}
		if mail.Valid {
			a.Email = &mail.String
		}
		out.Items = append(out.Items, a)
		last = id
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return gen.ListShareAccesses200JSONResponse(out), nil
}
