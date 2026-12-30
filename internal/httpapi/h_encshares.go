// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// "Email Encrypted" (internal/encshare). The first half serves signed-in users.
// The operations from GetEncryptedShare on are public: the share id finds the
// share, the one-time code releases the ciphertext, and every call re-checks the
// share, the file, the project and the creator's CURRENT permissions. The AES
// key exists only here while a share is created and in the link that is sent:
// it must never reach the database, a log or an error.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/encshare"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	easymail "github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	encDefaultDays  = 7
	encMaxDays      = 30
	encDefaultOpens = 5
	encMaxOpens     = 100
	encMaxMessage   = 1000
	encMaxActive    = 100 // live shares per creator
	encMaxPerHour   = 30  // e-mails per creator
	encMaxAttempts  = 5   // wrong codes before a lock
	encLockFor      = 15 * time.Minute
	encMailTimeout  = 45 * time.Second
	// Each encryption reads and writes a whole file; each download holds one.
	encMaxEncrypting = 2
	encMaxDownloads  = 16
	// A download is cut off when the reader takes nothing for this long.
	encStallTimeout = 2 * time.Minute
	// Ciphertext one creator may keep on disk in live shares.
	encMaxStoredBytes = 20 << 30
)

func encPG(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// encEvent is an audit event about a share; its object is the source file.
func encEvent(ctx context.Context, typ string, out audit.Outcome, p files.Project, n files.Node, r sqlc.AppEncryptedShare, opts ...auditlog.Option) *audit.Event {
	if !n.ID.Valid { // the file is gone
		n = files.Node{ID: r.NodeID, Name: "(deleted)", Path: "/(deleted)/" + ids.String(r.NodeID)}
	}
	base := []auditlog.Option{auditlog.Meta("request_id", ids.String(r.ID)), auditlog.Meta("recipient_email", r.RecipientEmail)}
	return filesEvent(ctx, typ, out, p, n, "", append(base, opts...)...)
}

func (s *Server) encDTO(r sqlc.AppEncryptedShare, users *upUsers, p Principal) gen.EncryptedShare {
	status := encshare.Effective(r.Status, r.ExpiresAt.Time, s.now())
	mine := ids.String(r.CreatedBy) == p.User.ID
	out := gen.EncryptedShare{Id: upUUID(r.ID), NodeId: upUUID(r.NodeID), ProjectId: upUUID(r.ProjectID),
		RecipientEmail: r.RecipientEmail, Status: gen.EncryptedShareStatus(status), EmailSent: r.EmailSent,
		ExpiresAt: upTS(r.ExpiresAt), MaxOpens: int(r.MaxOpens), OpenCount: int(r.OpenCount), SizeBytes: r.SizeBytes,
		CreatedAt: upTS(r.CreatedAt), CreatedBy: users.ref(r.CreatedBy),
		CanRevoke: (status == encshare.StatusSent || status == encshare.StatusOpened) && (mine || p.User.Kind == string(authz.KindAdmin))}
	if r.Message.Valid {
		out.Message = &r.Message.String
	}
	if r.OpenedAt.Valid {
		t := upTS(r.OpenedAt)
		out.OpenedAt = &t
	}
	return out
}

type encCreatedResponse struct{ body gen.EncryptedShareCreated }

func (r encCreatedResponse) VisitCreateEncryptedShareResponse(w http.ResponseWriter) error {
	// The only response that ever holds the key and the code.
	w.Header().Set("Cache-Control", "no-store")
	return gen.CreateEncryptedShare201JSONResponse(r.body).VisitCreateEncryptedShareResponse(w)
}

// CreateEncryptedShare implements POST /files/{node_id}/encrypted-shares.
func (s *Server) CreateEncryptedShare(ctx context.Context, req gen.CreateEncryptedShareRequestObject) (gen.CreateEncryptedShareResponseObject, error) {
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
	// Sending a file outside is external sharing and follows its switches.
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
		if utf8.RuneCountInString(message) > encMaxMessage {
			return nil, validation("message", "too_long", "Use at most 1000 characters")
		}
	}
	// The sharing policy's password rule is met by the one-time code.
	pol, err := s.sharesPolicyLoad(ctx)
	if err != nil {
		return nil, err
	}
	maxDays := encMaxDays
	if pol.MaxExpiryDays > 0 {
		maxDays = min(maxDays, pol.MaxExpiryDays)
	}
	days := min(encDefaultDays, maxDays)
	if b.ExpiresInDays != nil {
		if days = *b.ExpiresInDays; days < 1 || days > maxDays {
			return nil, validation("expires_in_days", "invalid", "Choose from 1 to "+strconv.Itoa(maxDays)+" days")
		}
	}
	opens := encDefaultOpens
	if b.MaxOpens != nil {
		if opens = *b.MaxOpens; opens < 1 || opens > encMaxOpens {
			return nil, validation("max_opens", "invalid", "Choose from 1 to "+strconv.Itoa(encMaxOpens))
		}
	}
	if ok, err := s.emailConfigured(ctx); err != nil {
		return nil, mapErr(err)
	} else if !ok {
		return nil, emailNotConfigured("Email is not set up, so the link cannot be sent. An administrator can set it up under Settings.")
	}
	if s.d.Ext.Mail == nil {
		return nil, unavailable()
	}
	if _, err := s.filesGate(ctx, n, false); err != nil {
		return nil, err
	}
	if n.SizeBytes.Int64 > encshare.MaxPlaintext {
		return nil, encTooLarge()
	}
	now := s.now()
	uid := pgtype.UUID{Bytes: mustUUIDBytes(p.User.ID), Valid: true}
	if ok, retry := s.limits.allow("encmail|"+p.User.ID, encMaxPerHour, time.Hour); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	// Checked here to refuse before encrypting; the insert checks again, under a lock.
	if err := encQuota(ctx, s.q, uid, now, n.SizeBytes.Int64); err != nil {
		return nil, mapErr(err)
	}
	proj, err := svc.GetProject(ctx, n.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	me, err := s.q.GetUserWithRole(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	if s.encSealing.Add(1) > encMaxEncrypting {
		s.encSealing.Add(-1)
		return nil, &ProblemError{Status: http.StatusServiceUnavailable, Code: "encryption_busy", RetryAfterSeconds: 15}
	}
	// The slot covers hashing and encrypting only, not the slow email below.
	releaseSealing := sync.OnceFunc(func() { s.encSealing.Add(-1) })
	defer releaseSealing()

	code, err := encshare.NewCode()
	if err != nil {
		return nil, err
	}
	plainCode, _ := encshare.NormalizeCode(code)
	codeHash, err := s.d.Hasher.Hash(ctx, plainCode)
	if errors.Is(err, authn.ErrBusy) {
		return nil, &ProblemError{Status: http.StatusServiceUnavailable, Code: "encryption_busy", RetryAfterSeconds: 5}
	}
	if err != nil {
		return nil, err
	}
	key, err := encshare.NewKey()
	if err != nil {
		return nil, err
	}
	defer clear(key)

	id := pgtype.UUID{Bytes: uuid.New(), Valid: true} // random: the id is in a public URL
	root := svc.FS.Root()
	size, cipherBytes, sum, err := s.encSeal(ctx, svc, n, id, key)
	releaseSealing()
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = encshare.RemoveBlob(root, id)
		}
	}()
	var row sqlc.AppEncryptedShare
	expires := now.Add(time.Duration(days) * 24 * time.Hour)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// One insert at a time per creator, so parallel sends cannot pass the limits together.
		if err := q.LockEncryptedShareQuota(ctx, p.User.ID); err != nil {
			return err
		}
		if err := encQuota(ctx, q, uid, now, cipherBytes); err != nil {
			return err
		}
		row, err = q.InsertEncryptedShare(ctx, sqlc.InsertEncryptedShareParams{
			ID: id, ProjectID: n.ProjectID, NodeID: n.ID, SourceVersionNo: n.VersionNo, SourceSha256: sum, CreatedBy: uid,
			RecipientEmail: recipient, Message: pgtype.Text{String: message, Valid: message != ""}, CodeHash: codeHash,
			ExpiresAt: encPG(expires), MaxOpens: int32(opens), SizeBytes: size, CipherBytes: cipherBytes, CreatedAt: encPG(now)})
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, encEvent(ctx, "file.encrypted_share.requested", audit.OutcomeSuccess, proj, n, row,
			auditlog.Meta("bytes", size)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	committed = true

	// Sent directly, never through the outbox: the outbox would store the key.
	secret := encshare.EncodeKey(key)
	link := strings.TrimRight(s.d.PublicURL, "/") + "/enc/" + ids.String(id) + "#k=" + secret
	until := "on " + expires.UTC().Format(signEmailTimeForm)
	send := func(template string, data map[string]any) bool {
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), encMailTimeout)
		defer cancel()
		if err := s.d.Ext.Mail.SendNow(mctx, recipient, template, data); err != nil {
			msg := strings.ReplaceAll(strings.ReplaceAll(err.Error(), secret, "***"), code, "***")
			s.logger().Warn("encrypted share email failed", "template", template,
				"recipient_domain", easymail.Domain(recipient), "err", msg[:min(len(msg), 300)])
			return false
		}
		return true
	}
	sent := send(easymail.TplEncryptedShare, map[string]any{"sender": me.DisplayName, "message": message, "link": link, "expires": until})
	codeSent := false
	if sent && b.EmailCode != nil && *b.EmailCode {
		codeSent = send(easymail.TplEncryptedShareCode, map[string]any{"sender": me.DisplayName, "code": code, "expires": until})
	}
	if sent {
		if err := s.q.MarkEncryptedShareEmailed(context.WithoutCancel(ctx), id); err != nil {
			s.logger().Warn("encrypted share: recording the email failed", "err", err)
		} else {
			row.EmailSent = true
		}
	}
	users := s.upNewUsers()
	users.load(ctx, uid)
	return encCreatedResponse{gen.EncryptedShareCreated{Id: upUUID(id), Link: link, Code: code, EmailSent: sent,
		CodeEmailed: codeSent, Share: s.encDTO(row, users, p)}}, nil
}

// encQuota refuses a new share of add bytes when the creator's live shares are
// too many, or would hold too much ciphertext.
func encQuota(ctx context.Context, q sqlc.Querier, creator pgtype.UUID, now time.Time, add int64) error {
	active, err := q.CountActiveEncryptedShares(ctx, sqlc.CountActiveEncryptedSharesParams{CreatedBy: creator, Now: encPG(now)})
	if err != nil {
		return err
	}
	if active >= encMaxActive {
		return &ProblemError{Status: http.StatusConflict, Code: "encrypted_share_limit"}
	}
	stored, err := q.SumLiveEncryptedShareBytes(ctx, sqlc.SumLiveEncryptedShareBytesParams{CreatedBy: creator, Now: encPG(now)})
	if err != nil {
		return err
	}
	if stored+add > encMaxStoredBytes {
		return &ProblemError{Status: http.StatusConflict, Code: "encrypted_storage_limit",
			Detail: "Your encrypted sends may hold 20 GiB at most. Revoke some first."}
	}
	return nil
}

func encTooLarge() *ProblemError {
	return &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large",
		Detail: "Encrypted sending is limited to files of 2 GiB."}
}

type encHashReader struct {
	r io.Reader
	h hash.Hash
}

func (h encHashReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.h.Write(p[:n])
	return n, err
}

// encSeal encrypts the current content of n into the blob of share id and
// returns its plaintext size, blob size and plaintext SHA-256.
func (s *Server) encSeal(ctx context.Context, svc *files.Service, n files.Node, id pgtype.UUID, key []byte) (int64, int64, []byte, error) {
	f, _, err := svc.OpenFile(ctx, n.ID)
	if err != nil {
		return 0, 0, nil, filesErr(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, 0, nil, err
	}
	size := st.Size()
	if size > encshare.MaxPlaintext {
		return 0, 0, nil, encTooLarge()
	}
	meta := encshare.Meta{Name: n.Name, Type: n.MimeType.String}
	if meta.Type == "" {
		meta.Type = mime.TypeByExtension(filepath.Ext(n.Name))
	}
	if meta.Type == "" {
		meta.Type = "application/octet-stream"
	}
	need, err := encshare.CipherSize(size, meta)
	if err != nil {
		return 0, 0, nil, err
	}
	noSpace := &ProblemError{Status: http.StatusInsufficientStorage, Code: "insufficient_storage"}
	if ok, err := s.upDiskFloor().Check(ctx, need); err != nil {
		return 0, 0, nil, err
	} else if !ok {
		return 0, 0, nil, noSpace
	}
	sum := sha256.New()
	written, err := encshare.WriteBlob(svc.FS.Root(), id, encHashReader{r: f, h: sum}, size, meta, key)
	switch {
	case errors.Is(err, encshare.ErrSizeChanged):
		return 0, 0, nil, versionConflict()
	case errors.Is(err, os.ErrPermission):
		return 0, 0, nil, err
	case err != nil:
		return 0, 0, nil, filesErr(err)
	}
	got := sum.Sum(nil)
	if len(n.Sha256) > 0 && !bytes.Equal(got, n.Sha256) {
		_ = encshare.RemoveBlob(svc.FS.Root(), id)
		return 0, 0, nil, versionConflict()
	}
	return size, written, got, nil
}

// ListEncryptedShares implements GET /files/{node_id}/encrypted-shares.
func (s *Server) ListEncryptedShares(ctx context.Context, req gen.ListEncryptedSharesRequestObject) (gen.ListEncryptedSharesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	_, n, _, err := s.upFileNode(ctx, req.NodeId, authz.PermDownload)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListEncryptedSharesByNode(ctx, sqlc.ListEncryptedSharesByNodeParams{NodeID: n.ID, ProjectID: n.ProjectID})
	if err != nil {
		return nil, mapErr(err)
	}
	users := s.upNewUsers()
	var by []pgtype.UUID
	for _, r := range rows {
		by = append(by, r.CreatedBy)
	}
	users.load(ctx, by...)
	out := gen.EncryptedShareList{Items: []gen.EncryptedShare{}}
	for _, r := range rows {
		if ids.String(r.CreatedBy) == p.User.ID || p.User.Kind == string(authz.KindAdmin) {
			out.Items = append(out.Items, s.encDTO(r, users, p))
		}
	}
	return gen.ListEncryptedShares200JSONResponse(out), nil
}

// RevokeEncryptedShare implements POST /encrypted-shares/{share_id}/revoke.
func (s *Server) RevokeEncryptedShare(ctx context.Context, req gen.RevokeEncryptedShareRequestObject) (gen.RevokeEncryptedShareResponseObject, error) {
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
	row, err := s.q.GetEncryptedShare(ctx, filesPG(req.ShareId))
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
		// A share whose file is gone must still be revocable.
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
		done, err := q.RevokeEncryptedShare(ctx, sqlc.RevokeEncryptedShareParams{ID: row.ID, Now: encPG(s.now())})
		if err != nil {
			return err
		}
		if done != 1 {
			return &ProblemError{Status: http.StatusConflict, Code: "encrypted_share_closed"}
		}
		if row, err = q.GetEncryptedShare(ctx, row.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, encEvent(ctx, "file.encrypted_share.revoked", audit.OutcomeSuccess, proj, n, row))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	// The sweep retries if this fails.
	if err := encshare.RemoveBlob(svc.FS.Root(), row.ID); err != nil {
		s.logger().Warn("encrypted share: removing the blob failed", "err", err)
	} else if err := s.q.MarkEncryptedBlobDeleted(ctx, row.ID); err != nil {
		s.logger().Warn("encrypted share: recording the removal failed", "err", err)
	}
	users := s.upNewUsers()
	users.load(ctx, row.CreatedBy)
	return gen.RevokeEncryptedShare200JSONResponse(s.encDTO(row, users, p)), nil
}

// ------------------------------------------------------------------ public

// encAccess is a share whose link may be used right now.
type encAccess struct {
	row  sqlc.AppEncryptedShare
	node files.Node
	svc  *files.Service
}

func encGone(code string) *ProblemError {
	return &ProblemError{Status: http.StatusGone, Code: "enc_" + code}
}

// encClosed says why a share can no longer be opened, or nil.
func (s *Server) encClosed(r sqlc.AppEncryptedShare) error {
	switch status := encshare.Effective(r.Status, r.ExpiresAt.Time, s.now()); {
	case status == encshare.StatusRevoked || status == encshare.StatusExpired:
		return encGone(status)
	case r.OpenCount >= r.MaxOpens:
		return encGone("used_up")
	case r.BlobDeletedAt.Valid:
		return encGone("unavailable")
	}
	return nil
}

// encResolve is the single entry of every public operation. An unknown id is a
// 404; the holder of a real link that no longer works learns why (410).
func (s *Server) encResolve(ctx context.Context, shareID gen.Uuid) (*encAccess, error) {
	Public(ctx)
	if err := s.publicLimit(ctx, "enc", 60, time.Minute); err != nil {
		return nil, err
	}
	row, err := s.q.GetEncryptedShare(ctx, filesPG(shareID))
	if errors.Is(err, pgx.ErrNoRows) {
		if ok, _ := s.denials.allow("encunknown|"+clientIPFrom(ctx).String(), 10, time.Minute); ok {
			ev := auditlog.New(ctx, "security.access.denied", audit.OutcomeDenied, auditlog.Anonymous(""),
				auditlog.AtSource("share"), auditlog.Reason("unknown_encrypted_share"), auditlog.Meta("rule", "encrypted_share_id"))
			if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
				s.logger().Warn("encrypted share denial audit failed", "err", err)
			}
		}
		return nil, errNotFound()
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.encClosed(row); err != nil {
		return nil, err
	}
	// While audit writes are unhealthy nothing is shown or served.
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	n, ok, err := s.encAllowed(ctx, svc, row)
	if err != nil {
		return nil, mapErr(err)
	}
	if !ok {
		return nil, encGone("unavailable")
	}
	return &encAccess{row: row, node: n, svc: svc}, nil
}

// encAllowed re-checks, as share links do (I6), that the file is still there and
// may be read, and that the creator could still send it.
func (s *Server) encAllowed(ctx context.Context, svc *files.Service, r sqlc.AppEncryptedShare) (files.Node, bool, error) {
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
	read, err := s.authz.a.Effective(ctx, ids.String(r.CreatedBy), ids.String(r.ProjectID), n.Path, s.now())
	if err != nil {
		return n, false, err
	}
	if !read.Has(authz.PermShare | authz.PermDownload) {
		return n, false, nil
	}
	if s.d.Ext.Scan != nil {
		// What is served is the version that was sent. Scan results are kept for
		// current content only, so once the file holds other bytes the sent ones
		// count as unscanned: closed where unscanned files are held.
		sent := n
		if !bytes.Equal(n.Sha256, r.SourceSha256) {
			sent.ScanStatus = "pending"
		}
		dec, err := s.d.Ext.Scan.CheckNode(ctx, sent)
		if err != nil {
			return n, false, err
		}
		if !dec.Allowed {
			return n, false, nil
		}
	}
	return n, true, nil
}

// GetEncryptedShare implements GET /enc/{share_id}.
func (s *Server) GetEncryptedShare(ctx context.Context, req gen.GetEncryptedShareRequestObject) (gen.GetEncryptedShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.encResolve(ctx, req.ShareId)
	if err != nil {
		return nil, err
	}
	row := a.row
	brand, err := easymail.LoadBranding(ctx, s.d.DB, "")
	if err != nil {
		return nil, mapErr(err)
	}
	sender := brand.CompanyName
	if u, err := s.q.GetUser(ctx, row.CreatedBy); err == nil {
		sender = u.DisplayName
	}
	out := gen.PublicEncryptedShare{Status: gen.EncryptedShareStatus(row.Status), FilenameKnown: false, Size: row.SizeBytes,
		DownloadSize: row.CipherBytes, SenderName: sender, CompanyName: brand.CompanyName, ExpiresAt: upTS(row.ExpiresAt),
		NeedsCode: true, OpensLeft: int(row.MaxOpens - row.OpenCount)}
	if brand.LogoURL != "" {
		out.LogoUrl = &brand.LogoURL
	}
	if row.Message.Valid {
		out.Message = &row.Message.String
	}
	return gen.GetEncryptedShare200JSONResponse(out), nil
}

// encBlobResponse streams the ciphertext; it owns f and release.
type encBlobResponse struct {
	f       *os.File
	size    int64
	release func()
}

func (r encBlobResponse) VisitUnlockEncryptedShareResponse(w http.ResponseWriter) error {
	defer r.release()
	defer r.f.Close()
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(r.size, 10))
	h.Set("Content-Disposition", `attachment; filename="encrypted.bin"`)
	filesHardeningHeaders(h)
	for left := r.size; left > 0; {
		// The deadline moves with the reader, so a large file on a slow line
		// finishes and a stalled one is dropped. Recorders have no deadlines.
		_ = rc.SetWriteDeadline(time.Now().Add(encStallTimeout))
		n, err := io.CopyN(w, r.f, min(left, 256<<10))
		if err != nil {
			return err
		}
		left -= n
	}
	if err := rc.Flush(); err == nil {
		_ = rc.SetWriteDeadline(time.Time{}) // the connection may be reused
	}
	return nil
}

// UnlockEncryptedShare implements POST /enc/{share_id}/unlock.
func (s *Server) UnlockEncryptedShare(ctx context.Context, req gen.UnlockEncryptedShareRequestObject) (gen.UnlockEncryptedShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.encResolve(ctx, req.ShareId)
	if err != nil {
		return nil, err
	}
	if err := s.publicLimit(ctx, "encunlock", 20, 10*time.Minute); err != nil {
		return nil, err
	}
	// Across all addresses: bounds argon2 work and guessing from many sources.
	if ok, retry := s.limits.allow("encunlock-all", 120, time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	if req.Body == nil {
		return nil, validation("code", "required", "Enter the code")
	}
	code, ok := encshare.NormalizeCode(req.Body.Code)
	if !ok {
		return nil, validation("code", "invalid", "The code has 8 letters and digits")
	}
	if s.encSending.Add(1) > encMaxDownloads {
		s.encSending.Add(-1)
		return nil, tooMany("rate_limited", 10*time.Second)
	}
	release := func() { s.encSending.Add(-1) }
	handedOver := false
	defer func() {
		if !handedOver {
			release()
		}
	}()

	now := s.now()
	row, err := s.q.ReserveEncryptedShareAttempt(ctx, sqlc.ReserveEncryptedShareAttemptParams{
		ID: a.row.ID, Now: encPG(now), MaxAttempts: encMaxAttempts, LockUntil: encPG(now.Add(encLockFor))})
	if errors.Is(err, pgx.ErrNoRows) {
		retry := encLockFor
		if cur, err := s.q.GetEncryptedShare(ctx, a.row.ID); err == nil && cur.LockedUntil.Valid {
			retry = cur.LockedUntil.Time.Sub(now)
		}
		return nil, tooMany("enc_locked", retry)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	match, _, err := s.d.Hasher.Verify(ctx, code, row.CodeHash)
	if err != nil {
		if rerr := s.q.ReleaseEncryptedShareAttempt(context.WithoutCancel(ctx), row.ID); rerr != nil {
			s.logger().Warn("encrypted share: releasing an attempt failed", "err", rerr)
		}
		if errors.Is(err, authn.ErrBusy) {
			return nil, tooMany("rate_limited", 2*time.Second)
		}
		return nil, err
	}
	proj, err := a.svc.GetProject(ctx, row.ProjectID)
	if err != nil {
		return nil, filesErr(err)
	}
	if !match {
		locked := row.LockedUntil.Valid
		reason := "wrong_code"
		if locked {
			reason = "too_many_attempts"
		}
		err := s.tx(ctx, func(tx pgx.Tx) error {
			return s.writeAudit(ctx, tx, encEvent(ctx, "file.encrypted_share.failed", audit.OutcomeDenied, proj, a.node, row,
				auditlog.Anonymous(""), auditlog.AtSource("share"), auditlog.Reason(reason)))
		})
		if err != nil {
			return nil, mapErr(err)
		}
		if locked {
			return nil, tooMany("enc_locked", encLockFor)
		}
		return nil, &ProblemError{Status: http.StatusBadRequest, Code: "enc_wrong_code",
			Metadata: map[string]any{"attempts_left": encMaxAttempts - int(row.FailedAttempts)}}
	}

	f, err := a.svc.FS.Root().Open(encshare.BlobPath(row.ID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, encGone("unavailable")
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if !handedOver {
			_ = f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Counted and audited before any byte leaves: no record, no content.
	err = s.tx(ctx, func(tx pgx.Tx) error {
		opened, err := sqlc.New(tx).ConsumeEncryptedShareOpen(ctx, sqlc.ConsumeEncryptedShareOpenParams{ID: row.ID, Now: encPG(s.now())})
		if errors.Is(err, pgx.ErrNoRows) {
			cur, err := sqlc.New(tx).GetEncryptedShare(ctx, row.ID)
			if err != nil {
				return err
			}
			if err := s.encClosed(cur); err != nil {
				return err
			}
			return encGone("unavailable")
		}
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, encEvent(ctx, "file.encrypted_share.opened", audit.OutcomeSuccess, proj, a.node, opened,
			auditlog.Anonymous(opened.RecipientEmail), auditlog.AtSource("share")))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	handedOver = true
	return encBlobResponse{f: f, size: st.Size(), release: release}, nil
}
