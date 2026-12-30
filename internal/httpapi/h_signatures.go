// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// PDF signing (internal/esign). The first half serves signed-in users. The
// operations from GetSigningRequest on are public: no session, the emailed
// token is the only credential, and every call re-checks the request, the file,
// the project and the creator's CURRENT permissions.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/esign"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	easymail "github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	signDefaultDays   = 14
	signMaxDays       = 90
	signMaxOpen       = 200 // open requests per creator
	signMaxPerHour    = 30  // e-mails per creator
	signMaxMessage    = 1000
	signMaxName       = 120
	signTimeoutStamp  = 2 * time.Minute
	signEmailTimeForm = "2006-01-02 15:04 UTC"
	// The public document download: at most this many at once, each cut off if
	// the reader has not taken it in time.
	signMaxDocs      = 32
	signWriteTimeout = 5 * time.Minute
)

func signPG(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func signText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func signField(r sqlc.AppSignatureRequest) (f gen.SignatureField) {
	_ = json.Unmarshal(r.Field, &f)
	return f
}

// signEvent is an audit event about a request; its object is the source file.
func signEvent(ctx context.Context, typ string, p files.Project, n files.Node, r sqlc.AppSignatureRequest, opts ...auditlog.Option) *audit.Event {
	if !n.ID.Valid { // the file is gone
		n = files.Node{ID: r.NodeID, Name: r.SourceName, Path: "/(deleted)/" + ids.String(r.NodeID)}
	}
	base := []auditlog.Option{auditlog.Meta("request_id", ids.String(r.ID)), auditlog.Meta("signer_email", r.RecipientEmail)}
	return filesEvent(ctx, typ, audit.OutcomeSuccess, p, n, "", append(base, opts...)...)
}

func (s *Server) signatureDTO(r sqlc.AppSignatureRequest, users *upUsers, p Principal) gen.SignatureRequest {
	status := esign.Effective(r.Status, r.ExpiresAt.Time, s.now())
	mine := ids.String(r.CreatedBy) == p.User.ID
	admin := p.User.Kind == string(authz.KindAdmin)
	out := gen.SignatureRequest{Id: upUUID(r.ID), NodeId: upUUID(r.NodeID), ProjectId: upUUID(r.ProjectID),
		DocumentTitle: r.SourceName, RecipientEmail: r.RecipientEmail, Field: signField(r),
		Status: gen.SignatureStatus(status), CreatedAt: upTS(r.CreatedAt), ExpiresAt: upTS(r.ExpiresAt),
		CreatedBy: users.ref(r.CreatedBy), ResultNodeId: filesUUIDPtr(r.ResultNodeID),
		CanCancel: esign.Open(status) && (mine || admin)}
	str := func(t pgtype.Text) *string {
		if !t.Valid {
			return nil
		}
		return &t.String
	}
	ts := func(t pgtype.Timestamptz) *time.Time {
		if !t.Valid {
			return nil
		}
		v := upTS(t)
		return &v
	}
	out.Message, out.SignerName, out.DeclineReason = str(r.Message), str(r.SignerName), str(r.DeclineReason)
	out.ViewedAt, out.SignedAt = ts(r.ViewedAt), ts(r.SignedAt)
	if mine || admin {
		out.SignerIp = str(r.SignerIp)
	}
	if r.SignatureKind.Valid {
		k := gen.SignatureRequestSignatureKind(r.SignatureKind.String)
		out.SignatureKind = &k
	}
	return out
}

func (s *Server) signList(ctx context.Context, p Principal, rows []sqlc.AppSignatureRequest) gen.SignatureRequestList {
	users := s.upNewUsers()
	var by []pgtype.UUID
	for _, r := range rows {
		by = append(by, r.CreatedBy)
	}
	users.load(ctx, by...)
	out := gen.SignatureRequestList{Items: []gen.SignatureRequest{}}
	for _, r := range rows {
		out.Items = append(out.Items, s.signatureDTO(r, users, p))
	}
	return out
}

func signRecipient(in string) (string, bool) {
	in = strings.TrimSpace(in)
	a, err := mail.ParseAddress(in)
	if err != nil || a.Address != in || len(in) > 254 || strings.ContainsAny(in, "\r\n") {
		return "", false
	}
	return strings.ToLower(in), true
}

// CreateSignatureRequest implements POST /files/{node_id}/signature-requests.
func (s *Server) CreateSignatureRequest(ctx context.Context, req gen.CreateSignatureRequestRequestObject) (gen.CreateSignatureRequestResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	svc, n, d, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	// The signed copy is written beside the source, in the creator's name.
	dir, _ := paths.Split(n.Path)
	if _, err := s.authz.RequireProject(ctx, ids.String(n.ProjectID), dir, authz.PermUpload); err != nil {
		return nil, err
	}
	// Sending a document outside is external sharing and follows its switches.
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
			return nil, mapErr(err)
		}
		if !cl.SharingEnabled {
			return nil, sharesConflict("sharing_disabled")
		}
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, validation("body", "required", "A body is required")
	}
	recipient, ok := signRecipient(b.RecipientEmail)
	if !ok {
		return nil, validation("recipient_email", "invalid", "Enter one email address")
	}
	var message string
	if b.Message != nil {
		message = strings.TrimSpace(*b.Message)
		if utf8.RuneCountInString(message) > signMaxMessage {
			return nil, validation("message", "too_long", "Use at most 1000 characters")
		}
	}
	pol, err := s.sharesPolicyLoad(ctx)
	if err != nil {
		return nil, err
	}
	// A signing link carries no password, so it cannot satisfy this policy.
	if pol.RequirePassword {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "signing_not_allowed",
			Detail: "Your organization requires a password on links sent outside. Signing links have none, so PDF signing is turned off."}
	}
	maxDays := signMaxDays
	if pol.MaxExpiryDays > 0 {
		maxDays = min(maxDays, pol.MaxExpiryDays)
	}
	days := min(signDefaultDays, maxDays)
	if b.ExpiresInDays != nil {
		if days = *b.ExpiresInDays; days < 1 || days > maxDays {
			return nil, validation("expires_in_days", "invalid", "Choose from 1 to "+strconv.Itoa(maxDays)+" days")
		}
	}
	if ok, err := s.emailConfigured(ctx); err != nil {
		return nil, mapErr(err)
	} else if !ok {
		return nil, emailNotConfigured("Email is not set up, so the signing link cannot be sent. An administrator can set it up under Settings.")
	}
	if !strings.EqualFold(filepath.Ext(n.Name), ".pdf") {
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "pdf_required"}
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	if n.SizeBytes.Int64 > esign.MaxSourceBytes {
		return nil, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "pdf_too_large"}
	}
	now := s.now()
	uid := pgtype.UUID{Bytes: mustUUIDBytes(p.User.ID), Valid: true}
	if ok, retry := s.limits.allow("signmail|"+p.User.ID, signMaxPerHour, time.Hour); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	open, err := s.q.CountOpenSignatureRequests(ctx, sqlc.CountOpenSignatureRequestsParams{CreatedBy: uid, Now: signPG(now)})
	if err != nil {
		return nil, mapErr(err)
	}
	if open >= signMaxOpen {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "signature_limit"}
	}
	field := esign.Field{Page: b.Field.Page, X: b.Field.X, Y: b.Field.Y, W: b.Field.W, H: b.Field.H}
	// Stamp once now, with stand-in signer details: a document that cannot be
	// processed (including one over the decode limit) is refused to the sender.
	err = esign.Preflight(ctx, func() ([]byte, error) {
		f, _, err := svc.OpenFile(ctx, n.ID)
		if err != nil {
			return nil, filesErr(err)
		}
		defer f.Close()
		data, err := esign.ReadLimited(f)
		if err != nil {
			return nil, err
		}
		if sum := sha256.Sum256(data); !bytes.Equal(sum[:], n.Sha256) {
			return nil, &ProblemError{Status: http.StatusConflict, Code: "version_conflict"}
		}
		return data, nil
	}, field, esign.Mark{Name: "Signer", Email: recipient, At: now, RequestID: ids.String(n.ID)})
	var fe *esign.FieldError
	if errors.As(err, &fe) {
		return nil, validation("field."+fe.Name, "invalid", fe.Msg)
	}
	if err != nil {
		return nil, signPDFErr(err)
	}
	fieldJSON, err := json.Marshal(field)
	if err != nil {
		return nil, err
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	me, err := s.q.GetUserWithRole(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	token, hash, err := esign.NewToken()
	if err != nil {
		return nil, err
	}
	expires := now.Add(time.Duration(days) * 24 * time.Hour)
	var row sqlc.AppSignatureRequest
	err = s.tx(ctx, func(tx pgx.Tx) error {
		row, err = sqlc.New(tx).InsertSignatureRequest(ctx, sqlc.InsertSignatureRequestParams{
			ID: ids.NewUUID(), ProjectID: n.ProjectID, NodeID: n.ID, SourceVersionNo: n.VersionNo, SourceSha256: n.Sha256,
			SourceName: n.Name, CreatedBy: uid, RecipientEmail: recipient, Message: signText(message),
			TokenHash: hash, Field: fieldJSON, ExpiresAt: signPG(expires), CreatedAt: signPG(now)})
		if err != nil {
			return err
		}
		if _, err := easymail.Enqueue(ctx, tx, easymail.Message{To: recipient, Template: easymail.TplSignatureRequest,
			Data: map[string]any{"sender": me.DisplayName, "document": n.Name, "message": message, "token": token,
				"expires": "on " + expires.UTC().Format(signEmailTimeForm)},
			DedupeKey: "signature-request:" + ids.String(row.ID)}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, signEvent(ctx, "file.signature.requested", proj, n, row, auditlog.Meta("page", field.Page)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	users := s.upNewUsers()
	users.load(ctx, uid)
	return gen.CreateSignatureRequest201JSONResponse(s.signatureDTO(row, users, p)), nil
}

func signPDFErr(err error) error {
	switch {
	case errors.Is(err, esign.ErrTooLarge):
		return &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "pdf_too_large"}
	case errors.Is(err, esign.ErrEncrypted):
		return &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "pdf_unsupported",
			Detail: "This PDF is password protected or restricted, so it cannot be signed."}
	case errors.Is(err, esign.ErrTooComplex):
		return &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "pdf_unsupported",
			Detail: "This PDF decompresses to more data than can be processed, so it cannot be signed."}
	case errors.Is(err, esign.ErrNotPDF):
		return &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "pdf_unsupported"}
	case errors.Is(err, esign.ErrBusy):
		return signBusyErr()
	}
	return err
}

func signBusyErr() error {
	return &ProblemError{Status: http.StatusServiceUnavailable, Code: "signing_busy", RetryAfterSeconds: 30}
}

// signListable returns who may see a request in a list. Lists carry recipient
// addresses, messages and signer details, so download on the file is not
// enough: only the sender, administrators and the master of the project's
// client see them.
func (s *Server) signListable(ctx context.Context, p Principal, projectClientID string) (func(sqlc.AppSignatureRequest) bool, error) {
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, err
	}
	all := subj.User.Kind == authz.KindAdmin || (subj.User.Kind == authz.KindClient && subj.User.ClientRole == authz.RoleMaster &&
		projectClientID != "" && subj.User.ClientID == projectClientID)
	return func(r sqlc.AppSignatureRequest) bool { return all || ids.String(r.CreatedBy) == p.User.ID }, nil
}

// ListFileSignatureRequests implements GET /files/{node_id}/signature-requests.
func (s *Server) ListFileSignatureRequests(ctx context.Context, req gen.ListFileSignatureRequestsRequestObject) (gen.ListFileSignatureRequestsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	svc, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	sees, err := s.signListable(ctx, p, proj.ClientID)
	if err != nil {
		return nil, err
	}
	all, err := s.q.ListSignatureRequestsByNode(ctx, sqlc.ListSignatureRequestsByNodeParams{NodeID: n.ID, ProjectID: n.ProjectID})
	if err != nil {
		return nil, mapErr(err)
	}
	rows := []sqlc.AppSignatureRequest{}
	for _, r := range all {
		if sees(r) {
			rows = append(rows, r)
		}
	}
	return gen.ListFileSignatureRequests200JSONResponse(s.signList(ctx, p, rows)), nil
}

// ListProjectSignatureRequests implements GET /projects/{project_id}/signature-requests.
func (s *Server) ListProjectSignatureRequests(ctx context.Context, req gen.ListProjectSignatureRequestsRequestObject) (gen.ListProjectSignatureRequestsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.ForProject(ctx, ids.String(pid), "/"); err != nil {
		return nil, err
	}
	rows, err := s.q.ListSignatureRequestsByProject(ctx, pid)
	if err != nil {
		return nil, mapErr(err)
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	proj, err := svc.GetProject(ctx, pid)
	if err != nil {
		return nil, filesErr(err)
	}
	sees, err := s.signListable(ctx, p, proj.ClientID)
	if err != nil {
		return nil, err
	}
	seen := []sqlc.AppSignatureRequest{}
	for _, r := range rows {
		if !sees(r) {
			continue
		}
		n, err := svc.Get(ctx, r.NodeID)
		if err != nil || n.ProjectID != pid {
			// The file is gone: only the creator and administrators still see it.
			if ids.String(r.CreatedBy) == p.User.ID || p.User.Kind == string(authz.KindAdmin) {
				seen = append(seen, r)
			}
			continue
		}
		d, err := ev.at(pid, n.Path)
		if err != nil {
			return nil, mapErr(err)
		}
		if d.Has(authz.PermDownload) {
			seen = append(seen, r)
		}
	}
	return gen.ListProjectSignatureRequests200JSONResponse(s.signList(ctx, p, seen)), nil
}

// CancelSignatureRequest implements POST /signature-requests/{request_id}/cancel.
func (s *Server) CancelSignatureRequest(ctx context.Context, req gen.CancelSignatureRequestRequestObject) (gen.CancelSignatureRequestResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.q.GetSignatureRequest(ctx, filesPG(req.RequestId))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound()
	}
	if err != nil {
		return nil, mapErr(err)
	}
	var n files.Node
	if got, err := svc.Get(ctx, row.NodeID); err == nil && got.ProjectID == row.ProjectID {
		n = got
	}
	if ids.String(row.CreatedBy) != p.User.ID {
		if p.User.Kind != string(authz.KindAdmin) {
			return nil, errNotFound()
		}
		// A request whose file is gone must still be cancelable.
		at := "/"
		if n.ID.Valid {
			at = n.Path
		}
		if _, err := s.authz.RequireProject(ctx, ids.String(row.ProjectID), at, authz.PermDownload); err != nil {
			return nil, err
		}
	}
	proj, err := svc.GetProject(ctx, row.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		done, err := q.CancelSignatureRequest(ctx, sqlc.CancelSignatureRequestParams{ID: row.ID, Now: signPG(s.now())})
		if err != nil {
			return err
		}
		if done != 1 {
			return &ProblemError{Status: http.StatusConflict, Code: "signature_closed"}
		}
		if row, err = q.GetSignatureRequest(ctx, row.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, signEvent(ctx, "file.signature.canceled", proj, n, row))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	users := s.upNewUsers()
	users.load(ctx, row.CreatedBy)
	return gen.CancelSignatureRequest200JSONResponse(s.signatureDTO(row, users, p)), nil
}

// ------------------------------------------------------------------ public

// signAccess is an open request whose link may be used right now.
type signAccess struct {
	row  sqlc.AppSignatureRequest
	node files.Node
	svc  *files.Service
}

func signGone(code string) *ProblemError {
	return &ProblemError{Status: http.StatusGone, Code: "signature_" + code}
}

// signResolve is the single entry of every public operation. An unknown token
// is a 404; the holder of a real link that no longer works learns why (410).
func (s *Server) signResolve(ctx context.Context, token string) (*signAccess, error) {
	Public(ctx)
	if err := s.publicLimit(ctx, "sign", 120, time.Minute); err != nil {
		return nil, err
	}
	unknown := func() error {
		if ok, _ := s.denials.allow("signunknown|"+clientIPFrom(ctx).String(), 10, time.Minute); ok {
			ev := auditlog.New(ctx, "security.access.denied", audit.OutcomeDenied, auditlog.Anonymous(""),
				auditlog.AtSource("share"), auditlog.Reason("unknown_signing_token"), auditlog.Meta("rule", "signing_token"))
			if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
				s.logger().Warn("signing denial audit failed", "err", err)
			}
		}
		return errNotFound()
	}
	if !esign.WellFormed(token) {
		return nil, unknown()
	}
	row, err := s.q.GetSignatureRequestByToken(ctx, esign.HashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unknown()
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if !esign.TokenMatches(token, row.TokenHash) {
		return nil, unknown()
	}
	if status := esign.Effective(row.Status, row.ExpiresAt.Time, s.now()); !esign.Open(status) {
		return nil, signGone(status)
	}
	// While audit writes are unhealthy nothing is shown or signed.
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	n, ok, err := s.signAllowed(ctx, svc, row)
	if err != nil {
		return nil, mapErr(err)
	}
	if !ok {
		return nil, signGone("unavailable")
	}
	return &signAccess{row: row, node: n, svc: svc}, nil
}

// signAllowed re-checks, as share links do (I6), that the file is still there
// and may be read, and that the creator could still send it and receive the
// signed copy.
func (s *Server) signAllowed(ctx context.Context, svc *files.Service, r sqlc.AppSignatureRequest) (files.Node, bool, error) {
	n, err := svc.Get(ctx, r.NodeID)
	if files.Code(err) == files.CodeNotFound {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	if n.Kind != "file" || n.ProjectID != r.ProjectID {
		return n, false, nil
	}
	creator, err := s.q.GetUser(ctx, r.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	if creator.ClientID.Valid {
		cl, err := s.q.GetClient(ctx, creator.ClientID)
		if err != nil {
			return n, false, err
		}
		if cl.Status != "active" || !cl.SharingEnabled {
			return n, false, nil
		}
	}
	uid, pid := ids.String(r.CreatedBy), ids.String(r.ProjectID)
	read, err := s.authz.a.Effective(ctx, uid, pid, n.Path, s.now())
	if err != nil {
		return n, false, err
	}
	dir, _ := paths.Split(n.Path)
	write, err := s.authz.a.Effective(ctx, uid, pid, dir, s.now())
	if err != nil {
		return n, false, err
	}
	if !read.Has(authz.PermShare|authz.PermDownload) || !write.Has(authz.PermUpload) {
		return n, false, nil
	}
	if s.d.Ext.Scan != nil {
		dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
		if err != nil {
			return n, false, err
		}
		if !dec.Allowed {
			return n, false, nil
		}
	}
	return n, true, nil
}

// GetSigningRequest implements GET /sign/{token}.
func (s *Server) GetSigningRequest(ctx context.Context, req gen.GetSigningRequestRequestObject) (gen.GetSigningRequestResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.signResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	row := a.row
	if row.Status == esign.StatusSent {
		if err := s.signAccessed(ctx, a, false); err != nil {
			return nil, err
		}
		row.Status = esign.StatusViewed
	}
	brand, err := easymail.LoadBranding(ctx, s.d.DB, "")
	if err != nil {
		return nil, mapErr(err)
	}
	sender := brand.CompanyName
	if u, err := s.q.GetUser(ctx, row.CreatedBy); err == nil {
		sender = u.DisplayName
	}
	out := gen.SigningRequest{SignerEmail: row.RecipientEmail, DocumentTitle: row.SourceName, Field: signField(row),
		Status: gen.SignatureStatus(row.Status), ExpiresAt: upTS(row.ExpiresAt), SenderName: sender, CompanyName: brand.CompanyName}
	if brand.LogoURL != "" {
		out.LogoUrl = &brand.LogoURL
	}
	if row.Message.Valid {
		out.Message = &row.Message.String
	}
	return gen.GetSigningRequest200JSONResponse(out), nil
}

// signAccessed records, before anything is served, that the signer opened the
// request (the first time only) and, with document, that they were sent the
// file. It fails closed: no audit record, no content.
func (s *Server) signAccessed(ctx context.Context, a *signAccess, document bool) error {
	row := a.row
	proj, err := a.svc.GetProject(ctx, row.ProjectID)
	if err != nil {
		return filesErr(err)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		first, err := sqlc.New(tx).MarkSignatureViewed(ctx, sqlc.MarkSignatureViewedParams{ID: row.ID, Now: signPG(s.now())})
		if err != nil {
			return err
		}
		anon := []auditlog.Option{auditlog.Anonymous(row.RecipientEmail), auditlog.AtSource("share")}
		var evs []*audit.Event
		if first == 1 {
			evs = append(evs, signEvent(ctx, "file.signature.viewed", proj, a.node, row, anon...))
		}
		if document {
			evs = append(evs, signEvent(ctx, "file.previewed", proj, a.node, row, anon...))
		}
		if len(evs) == 0 {
			return nil
		}
		return s.writeAudit(ctx, tx, evs...)
	})
	if err != nil {
		return mapErr(err)
	}
	return nil
}

// signDocumentResponse streams the verified file; it owns f and release.
type signDocumentResponse struct {
	f       *os.File
	size    int64
	release func()
}

func (r signDocumentResponse) VisitGetSigningDocumentResponse(w http.ResponseWriter) error {
	defer r.release()
	defer r.f.Close()
	// A slow reader must not hold the file and the slot for ever. (Not every
	// ResponseWriter supports deadlines; test recorders do not.)
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(signWriteTimeout))
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Content-Length", strconv.FormatInt(r.size, 10))
	h.Set("Content-Disposition", `inline; filename="document.pdf"`)
	filesHardeningHeaders(h)
	if _, err := io.CopyN(w, r.f, r.size); err != nil {
		return err
	}
	if err := rc.Flush(); err == nil {
		_ = rc.SetWriteDeadline(time.Time{}) // the connection may be reused
	}
	return nil
}

// GetSigningDocument implements GET /sign/{token}/document.
func (s *Server) GetSigningDocument(ctx context.Context, req gen.GetSigningDocumentRequestObject) (gen.GetSigningDocumentResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.signResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	if err := s.publicLimit(ctx, "signdoc", 30, time.Minute); err != nil {
		return nil, err
	}
	if s.signDocs.Add(1) > signMaxDocs {
		s.signDocs.Add(-1)
		return nil, tooMany("rate_limited", 10*time.Second)
	}
	release := func() { s.signDocs.Add(-1) }
	f, size, _, err := esign.OpenSource(ctx, a.svc, a.row)
	if err != nil {
		release()
		if errors.Is(err, esign.ErrSourceGone) {
			return nil, signGone("unavailable")
		}
		return nil, filesErr(err)
	}
	if err := s.signAccessed(ctx, a, true); err != nil {
		_ = f.Close()
		release()
		return nil, err
	}
	return signDocumentResponse{f: f, size: size, release: release}, nil
}

func signName(in string) (string, bool) {
	name := strings.Join(strings.Fields(in), " ")
	if name == "" || utf8.RuneCountInString(name) > signMaxName || !utf8.ValidString(name) {
		return "", false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", false
		}
	}
	return name, true
}

// SignDocument implements POST /sign/{token}.
func (s *Server) SignDocument(ctx context.Context, req gen.SignDocumentRequestObject) (gen.SignDocumentResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.signResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	if err := s.publicLimit(ctx, "signpost", 10, time.Minute); err != nil {
		return nil, err
	}
	// One attempt per request at a time: parallel posts must not each stamp the
	// document only for all but one to be turned away at the end.
	if _, busy := s.signBusy.LoadOrStore(a.row.ID.Bytes, struct{}{}); busy {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "signature_busy"}
	}
	defer s.signBusy.Delete(a.row.ID.Bytes)
	// Re-read: an earlier attempt may have finished since the link was resolved.
	cur, err := s.q.GetSignatureRequest(ctx, a.row.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if status := esign.Effective(cur.Status, cur.ExpiresAt.Time, s.now()); !esign.Open(status) {
		return nil, signGone(status)
	}
	b := req.Body
	if b == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if !b.Consent {
		return nil, validation("consent", "required", "Confirm that this is your signature")
	}
	name, ok := signName(b.SignerName)
	if !ok {
		return nil, validation("signer_name", "invalid", "Enter your name, at most 120 characters")
	}
	info := auditlog.FromContext(ctx)
	ip := ""
	if c := clientIPFrom(ctx); c.IsValid() {
		ip = c.String()
	}
	row := a.row
	who := esign.Signer{Kind: string(b.SignatureKind), UserAgent: info.UserAgent, Mark: esign.Mark{
		Name: name, Email: row.RecipientEmail, At: s.now().UTC().Truncate(time.Second), RequestID: ids.String(row.ID), IP: ip}}
	switch who.Kind {
	case "typed":
		if !esign.CanType(name) {
			return nil, validation("signer_name", "unsupported_characters", "This name cannot be typeset. Draw your signature instead.")
		}
	case "drawn":
		if b.SignatureImage == nil {
			return nil, validation("signature_image", "required", "Draw your signature")
		}
		png, err := esign.DecodeSignature(*b.SignatureImage)
		if err != nil {
			return nil, validation("signature_image", "invalid", "Draw your signature again")
		}
		who.PNG = png
	default:
		return nil, validation("signature_kind", "invalid", "Choose typed or drawn")
	}
	proj, err := a.svc.GetProject(ctx, row.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	floor := s.upDiskFloor()
	signing := esign.Signing{Files: a.svc, StagingDir: filepath.Join(a.svc.FS.Dir(), "staging", "esign"),
		Floor: func(ctx context.Context, size int64) (bool, error) { return floor.Check(ctx, size) }}
	// The file is stored on behalf of the creator, by an anonymous outsider.
	actor := files.Actor{Type: audit.ActorAnonymous, UserID: ids.String(row.CreatedBy), Source: "share",
		IP: clientIPFrom(ctx), UserAgent: info.UserAgent, RequestID: info.RequestID}
	// Once started, stamping and saving finish even if the signer disconnects.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signTimeoutStamp)
	defer cancel()
	_, err = signing.Complete(sctx, row, who, actor, func(ctx context.Context, tx pgx.Tx, res files.IngestResult) error {
		if err := s.signNotify(ctx, tx, row, easymail.TplSignatureSigned, map[string]any{"signer": who.Name,
			"email": row.RecipientEmail, "document": row.SourceName, "file": res.Node.Name, "ip": who.IP,
			"when": who.At.Format(signEmailTimeForm), "project": ids.String(row.ProjectID)}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, signEvent(ctx, "file.signature.signed", proj, a.node, row,
			auditlog.Anonymous(row.RecipientEmail), auditlog.AtSource("share"),
			auditlog.Meta("signer_name", who.Name), auditlog.Meta("signature_kind", who.Kind),
			auditlog.Meta("result_node_id", ids.String(res.Node.ID))))
	})
	switch {
	case err == nil:
	case errors.Is(err, esign.ErrNotOpen):
		return nil, s.signClosed(ctx, row.ID)
	case errors.Is(err, esign.ErrSourceGone), errors.Is(err, esign.ErrNotPDF), errors.Is(err, esign.ErrEncrypted),
		errors.Is(err, esign.ErrTooComplex), errors.Is(err, esign.ErrTooLarge):
		return nil, signGone("unavailable")
	case errors.Is(err, esign.ErrBusy):
		return nil, signBusyErr()
	case errors.Is(err, esign.ErrNoSpace):
		return nil, &ProblemError{Status: http.StatusInsufficientStorage, Code: "insufficient_storage",
			Detail: "The signed document cannot be saved right now. Contact the sender and try again later."}
	default:
		return nil, filesErr(err)
	}
	at := who.At
	return gen.SignDocument200JSONResponse{Status: gen.SignatureStatus(esign.StatusSigned), DocumentTitle: row.SourceName, SignedAt: &at}, nil
}

// signClosed reports what happened to a request that closed under the caller.
func (s *Server) signClosed(ctx context.Context, id pgtype.UUID) error {
	row, err := s.q.GetSignatureRequest(ctx, id)
	if err != nil {
		return mapErr(err)
	}
	return signGone(esign.Effective(row.Status, row.ExpiresAt.Time, s.now()))
}

// signNotify queues an e-mail to the request's creator, if they can get mail.
func (s *Server) signNotify(ctx context.Context, tx pgx.Tx, r sqlc.AppSignatureRequest, template string, data map[string]any) error {
	u, err := sqlc.New(tx).GetMailRecipient(ctx, r.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := signRecipient(u.Email); !ok {
		return nil
	}
	_, err = easymail.Enqueue(ctx, tx, easymail.Message{To: u.Email, Template: template, Data: data,
		DedupeKey: template + ":" + ids.String(r.ID)})
	return err
}

// DeclineSigning implements POST /sign/{token}/decline.
func (s *Server) DeclineSigning(ctx context.Context, req gen.DeclineSigningRequestObject) (gen.DeclineSigningResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.signResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	if err := s.publicLimit(ctx, "signpost", 10, time.Minute); err != nil {
		return nil, err
	}
	var reason string
	if req.Body != nil && req.Body.Reason != nil {
		reason = strings.TrimSpace(*req.Body.Reason)
		if utf8.RuneCountInString(reason) > signMaxMessage {
			return nil, validation("reason", "too_long", "Use at most 1000 characters")
		}
	}
	row := a.row
	proj, err := a.svc.GetProject(ctx, row.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	now := s.now()
	ip := ""
	if c := clientIPFrom(ctx); c.IsValid() {
		ip = c.String()
	}
	var closed bool
	err = s.tx(ctx, func(tx pgx.Tx) error {
		done, err := sqlc.New(tx).MarkSignatureDeclined(ctx, sqlc.MarkSignatureDeclinedParams{ID: row.ID, Now: signPG(now),
			Reason: signText(reason), SignerIp: signText(ip), SignerUserAgent: signText(auditlog.FromContext(ctx).UserAgent)})
		if err != nil || done != 1 {
			closed = err == nil
			return err
		}
		if err := s.signNotify(ctx, tx, row, easymail.TplSignatureDeclined, map[string]any{"email": row.RecipientEmail,
			"document": row.SourceName, "reason": reason, "when": now.UTC().Format(signEmailTimeForm),
			"project": ids.String(row.ProjectID)}); err != nil {
			return err
		}
		opts := []auditlog.Option{auditlog.Anonymous(row.RecipientEmail), auditlog.AtSource("share")}
		if reason != "" {
			opts = append(opts, auditlog.Meta("reason", reason))
		}
		return s.writeAudit(ctx, tx, signEvent(ctx, "file.signature.declined", proj, a.node, row, opts...))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if closed {
		return nil, s.signClosed(ctx, row.ID)
	}
	return gen.DeclineSigning200JSONResponse{Status: gen.SignatureStatus(esign.StatusDeclined), DocumentTitle: row.SourceName}, nil
}
