// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Callback statuses of the Document Server.
const (
	StatusEditing        = 1
	StatusSave           = 2
	StatusSaveError      = 3
	StatusClosed         = 4
	StatusForceSave      = 6
	StatusForceSaveError = 7
)

// Session statuses (app.office_edit_sessions.status).
const (
	SessionActive  = "active"
	SessionSaved   = "saved"
	SessionClosed  = "closed"
	SessionExpired = "expired"
	SessionError   = "error"
)

// EditPerms is what editing needs: a save replaces a file, like an upload with
// conflict replace.
const EditPerms = authz.PermUpload | authz.PermOverwrite

// Callback is the body the Document Server posts.
type Callback struct {
	Key      string   `json:"key"`
	Status   int      `json:"status"`
	URL      string   `json:"url"`
	FileType string   `json:"filetype"`
	Users    []string `json:"users"`
	Actions  []struct {
		Type   int    `json:"type"`
		UserID string `json:"userid"`
	} `json:"actions"`
	Token string `json:"token"`
}

// ParseCallback verifies the Document Server's signature and returns the signed
// content; the unsigned body is used only to find a token inside it. The
// token may come in the Authorization header (claims {payload: body}) or in the
// body (claims are the body).
func ParseCallback(secret []byte, authorization string, body []byte, now time.Time) (Callback, error) {
	var out Callback
	if t := bearer(authorization); t != "" {
		claims, err := VerifyJWT(secret, t, now)
		if err != nil {
			return out, err
		}
		var c struct {
			Payload *Callback `json:"payload"`
		}
		if json.Unmarshal(claims, &c) != nil || c.Payload == nil {
			return out, ErrToken
		}
		return *c.Payload, nil
	}
	if json.Unmarshal(body, &out) != nil || out.Token == "" {
		return Callback{}, ErrToken
	}
	claims, err := VerifyJWT(secret, out.Token, now)
	if err != nil {
		return Callback{}, err
	}
	out = Callback{}
	if json.Unmarshal(claims, &out) != nil {
		return Callback{}, ErrToken
	}
	return out, nil
}

// Callback errors that are the sender's fault.
var (
	ErrUnknownSession = errors.New("office: unknown edit session")
	ErrKeyMismatch    = errors.New("office: document key does not match the session")
)

// Sessions is the session store (sqlc.Queries).
type Sessions interface {
	GetOfficeSession(ctx context.Context, id pgtype.UUID) (sqlc.AppOfficeEditSession, error)
	TouchOfficeSession(ctx context.Context, p sqlc.TouchOfficeSessionParams) error
	EndOfficeSession(ctx context.Context, p sqlc.EndOfficeSessionParams) error
}

// Saver handles the callbacks of edit sessions.
type Saver struct {
	Sessions Sessions
	Files    Storage
	DS       DocServer
	Perms    PermsFunc
	Floor    FloorCheck
	// Writable reports whether files may change now (audit kill switch); nil means yes.
	Writable func() bool
	Tx       func(pgx.Tx) TxOps
	// Record writes an audit event in its own transaction.
	Record     func(ctx context.Context, ev *audit.Event) error
	StagingDir string
	Log        *slog.Logger

	mu    sync.Mutex
	locks map[pgtype.UUID]*sync.Mutex
}

// lock serialises the callbacks of one session (one app process).
func (s *Saver) lock(id pgtype.UUID) func() {
	s.mu.Lock()
	if s.locks == nil || len(s.locks) > 10000 {
		s.locks = map[pgtype.UUID]*sync.Mutex{}
	}
	m := s.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		s.locks[id] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

func parseIDs(in []string) []pgtype.UUID {
	out := []pgtype.UUID{}
	for _, v := range in {
		if u, err := ids.Parse(v); err == nil && !slices.Contains(out, pgtype.UUID(u)) {
			out = append(out, u)
		}
	}
	return out
}

// permanentError marks a save that no retry can complete.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// IsPermanent reports whether an error of Handle is final. The content was not
// persisted either way; a final failure is answered {"error":1}, anything else
// (disk floor, audit unavailable, database, timeout, I/O) with a 5xx status so
// the Document Server keeps the document and posts the callback again.
func IsPermanent(err error) bool {
	var pe *permanentError
	return errors.As(err, &pe)
}

var errResultType = errors.New("office: unexpected result type")

// finalSave reports whether repeating the same callback cannot succeed.
// Unrecognised errors count as transient: retrying is the safe side.
func finalSave(err error) bool {
	var ce *ConversionError
	switch {
	case errors.Is(err, errTooLarge), errors.Is(err, errResultType), errors.Is(err, errNotDocServerURL):
		return true
	case errors.As(err, &ce):
		return ce.Permanent()
	}
	switch files.Code(err) {
	case files.CodeNotFound, files.CodeNameInvalid:
		return true
	}
	return false
}

// Handle processes a verified callback for a session. A nil result answers the
// Document Server {"error":0}; an error means the content was not persisted (or
// the callback is not acceptable), see IsPermanent.
func (s *Saver) Handle(ctx context.Context, sessionID pgtype.UUID, cb Callback) error {
	defer s.lock(sessionID)()
	ses, err := s.Sessions.GetOfficeSession(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknownSession
	}
	if err != nil {
		return err
	}
	if cb.Key != ses.DocKey {
		return ErrKeyMismatch
	}
	end := func(status string) error {
		return s.Sessions.EndOfficeSession(ctx, sqlc.EndOfficeSessionParams{ID: ses.ID, Status: status})
	}
	open := ses.Status == SessionActive || ses.Status == SessionExpired
	switch cb.Status {
	case StatusEditing:
		if !open {
			return nil
		}
		return s.Sessions.TouchOfficeSession(ctx, sqlc.TouchOfficeSessionParams{ID: ses.ID, Connected: parseIDs(cb.Users)})
	case StatusClosed:
		if !open {
			return nil
		}
		return end(SessionClosed)
	case StatusSaveError:
		if !open {
			return nil
		}
		_ = s.failed(ctx, ses, blame(ses, cb), audit.OutcomeFailure, "document_server_save_error")
		return end(SessionError)
	case StatusForceSaveError: // the editors are still connected: keep the lock
		_ = s.failed(ctx, ses, blame(ses, cb), audit.OutcomeFailure, "document_server_save_error")
		return nil
	case StatusSave, StatusForceSave:
		if ses.Status == SessionSaved {
			return nil // already persisted: a repeated callback
		}
		saved, err := s.save(ctx, ses, cb)
		if err != nil {
			aerr := s.failed(ctx, ses, blame(ses, cb), audit.OutcomeFailure, saveReason(err))
			// A discard must be on record: while it cannot be audited, the
			// Document Server is asked to keep the content and try again.
			if !finalSave(err) || aerr != nil {
				return err // the session stays as it is for the retry
			}
			if cb.Status == StatusSave {
				if err := end(SessionError); err != nil {
					return err
				}
			}
			return &permanentError{err}
		}
		if cb.Status != StatusSave {
			return nil
		}
		if !saved {
			return end(SessionError)
		}
		return end(SessionSaved)
	}
	return nil
}

func saveReason(err error) string {
	switch {
	case errors.Is(err, errDiskFull):
		return "disk_full"
	case errors.Is(err, errTooLarge):
		return "too_large"
	case files.Code(err) == files.CodeNotFound:
		return "file_gone"
	}
	return "save_failed"
}

// failed audits a save that did not happen, naming userID ("" for the system
// when no one user is responsible). Failures to audit are logged and returned.
func (s *Saver) failed(ctx context.Context, ses sqlc.AppOfficeEditSession, userID string, out audit.Outcome, reason string) error {
	n := files.Node{ID: ses.NodeID, ProjectID: ses.ProjectID}
	if got, err := s.Files.Get(ctx, ses.NodeID); err == nil {
		n = got
	} else {
		n.Path = "/(deleted)/" + ids.String(ses.NodeID)
	}
	p, err := s.Files.GetProject(ctx, ses.ProjectID)
	if err == nil {
		g := Grant{}
		if s.Perms != nil && userID != "" {
			g, _ = s.Perms(ctx, userID, p.IDString(), n.Path)
		}
		ev := fileEvent("file.office.save_failed", out, p, n, userID, g.Username)
		ev.FailureReason = reason
		ev.Metadata = map[string]any{"session_id": ids.String(ses.ID)}
		err = s.Record(ctx, ev)
	}
	if err != nil && s.Log != nil {
		s.Log.Error("office: save failure not audited", "session", ids.String(ses.ID), "reason", reason, "err", err)
	}
	return err
}

// namedUsers are the users the callback attributes the changes to: `users`,
// else the users of its actions.
func namedUsers(cb Callback) []string {
	if len(cb.Users) > 0 {
		return cb.Users
	}
	var out []string
	for _, a := range cb.Actions {
		out = append(out, a.UserID)
	}
	return out
}

// blame is who a failed save is recorded against: never a user the callback
// does not name, unless only one user ever had the document open for editing.
func blame(ses sqlc.AppOfficeEditSession, cb Callback) string {
	if n := parseIDs(namedUsers(cb)); len(n) > 0 {
		return ids.String(n[0])
	}
	if len(ses.Participants) == 1 {
		return ids.String(ses.Participants[0])
	}
	return ""
}

// actor picks who the save is authorised by and attributed to. When the
// callback names users, only they count (each must have been given an edit
// config for this session and still have the permission): another user's rights
// are never borrowed. When it names nobody, the edits could be anybody's, so
// every participant must still have the permission. ok=false refuses the save;
// uid is then the user to record the refusal against (may be invalid).
func (s *Saver) actor(ctx context.Context, ses sqlc.AppOfficeEditSession, cb Callback, projectID, path string, need authz.PermSet) (uid pgtype.UUID, g Grant, ok bool, err error) {
	may := func(u pgtype.UUID) (Grant, bool, error) {
		g, err := s.Perms(ctx, ids.String(u), projectID, path)
		return g, err == nil && g.Perms.Has(need), err
	}
	if raw := namedUsers(cb); len(raw) > 0 {
		named := parseIDs(raw)
		for _, u := range named {
			if !slices.Contains(ses.Participants, u) {
				continue
			}
			g, ok, err := may(u)
			if err != nil || ok {
				return u, g, ok, err
			}
		}
		if len(named) > 0 {
			uid = named[0]
		}
		return uid, Grant{}, false, nil
	}
	for _, u := range ses.Participants {
		_, ok, err := may(u)
		if err != nil || !ok {
			return u, Grant{}, false, err
		}
	}
	if !slices.Contains(ses.Participants, ses.OpenedBy) {
		return uid, Grant{}, false, nil
	}
	g, ok, err = may(ses.OpenedBy)
	return ses.OpenedBy, g, ok, err
}

// save persists the edited document. saved=false with a nil error means it was
// refused for good and the refusal audited (no user responsible for it may write
// the file any more).
//
// Project quota is deliberately not enforced here, so that edits are never lost:
// instead no new edit session starts in a project that is at its quota. The
// disk floor does apply (a transient failure, retried by the Document Server).
func (s *Saver) save(ctx context.Context, ses sqlc.AppOfficeEditSession, cb Callback) (saved bool, err error) {
	if s.Writable != nil && !s.Writable() {
		return false, errors.New("office: audit is unavailable, files are read only")
	}
	targetID := ses.NodeID
	if ses.OutputNodeID.Valid {
		targetID = ses.OutputNodeID
	}
	node, err := s.Files.Get(ctx, targetID)
	sibling := false
	if ses.OutputNodeID.Valid && files.Code(err) == files.CodeNotFound {
		// The converted copy was removed: make a new one next to the original.
		node, err = s.Files.Get(ctx, ses.NodeID)
		sibling = true
	}
	if err != nil {
		return false, err
	}
	proj, err := s.Files.GetProject(ctx, node.ProjectID)
	if err != nil {
		return false, err
	}
	ext := Ext(node.Name)
	got := strings.ToLower(cb.FileType)
	if got == "" {
		got = ext
	}
	if _, ok := formats[got]; !ok {
		return false, fmt.Errorf("%w %q", errResultType, got)
	}
	url, outExt := cb.URL, ext
	if got != ext {
		if convertibleBack(got, ext) { // e.g. saved as docx, the file is odt
			if url, err = s.DS.Internal(cb.URL); err != nil {
				return false, err
			}
			url, err = s.DS.Convert(ctx, ConvertRequest{Key: DocKey(ids.String(node.ID), node.VersionNo, []byte(cb.URL), ext),
				Title: node.Name, URL: url, From: got, To: ext})
			if err != nil {
				return false, err
			}
		} else {
			sibling, outExt = true, got // legacy .doc, .xls, .ppt: the Document Server cannot write them
		}
	}
	dir, name := paths.Split(node.Path)
	need, permPath := EditPerms, node.Path
	if sibling {
		need, permPath = authz.PermUpload, dir
	}
	uid, grant, ok, err := s.actor(ctx, ses, cb, proj.IDString(), permPath, need)
	if err != nil {
		return false, err
	}
	if !ok {
		who := ""
		if uid.Valid {
			who = ids.String(uid)
		}
		return false, s.failed(ctx, ses, who, audit.OutcomeDenied, "not_permitted")
	}
	tmp, err := stageDownload(ctx, s.DS, s.Floor, s.StagingDir, url)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)

	transfer := ids.NewUUID()
	in := files.IngestParams{
		ProjectID: node.ProjectID, StagingFile: tmp, TransferID: ids.String(transfer), Conflict: files.ConflictKeepBoth,
		Actor: files.Actor{UserID: ids.String(uid), Username: grant.Username, Source: "web"},
		OnIngested: func(ctx context.Context, tx pgx.Tx, r files.IngestResult) error {
			t := s.Tx(tx)
			content, output := ses.ContentSha256, ses.OutputNodeID
			switch {
			case sibling:
				output = r.Node.ID
			case r.Node.ID == ses.NodeID:
				content = r.Node.Sha256
			}
			if err := t.SetOfficeSessionContent(ctx, sqlc.SetOfficeSessionContentParams{ID: ses.ID, ContentSha256: content, OutputNodeID: output}); err != nil {
				return err
			}
			if r.Unchanged {
				return nil
			}
			if err := t.InsertTransfer(ctx, Transfer{ID: transfer, UserID: uid, ProjectID: node.ProjectID, NodeID: r.Node.ID,
				Path: r.Node.Path, Bytes: r.Node.SizeBytes.Int64}); err != nil {
				return err
			}
			ev := fileEvent("file.office.saved", audit.OutcomeSuccess, proj, r.Node, ids.String(uid), grant.Username)
			ev.Metadata = map[string]any{"session_id": ids.String(ses.ID), "bytes": r.Node.SizeBytes.Int64}
			// The outside change is kept as a version; say so in the record.
			if r.Replaced && r.Node.ID == ses.NodeID && !slices.Equal(node.Sha256, ses.ContentSha256) {
				ev.Metadata["note"] = "the file had changed outside the editor; that content is kept as a version"
			}
			return t.Audit(ctx, ev)
		},
	}
	if sibling {
		in.Path = paths.Join(dir, outputName(name, outExt))
		_, err = s.Files.IngestFromStaging(ctx, in)
	} else {
		_, err = s.Files.ReplaceFromStaging(ctx, node.ID, in)
	}
	return err == nil, err
}

// outputName replaces the extension, keeping the result within the name limit.
func outputName(name, ext string) string {
	base := name
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base = name[:i]
	}
	limit := paths.MaxNameBytes - len(ext) - 1
	for len(base) > limit {
		r := []rune(base)
		base = string(r[:len(r)-1])
	}
	return strings.TrimRight(base, " .") + "." + ext
}
