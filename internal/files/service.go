// SPDX-License-Identifier: AGPL-3.0-only

// Package files is EasyFTP's storage core: the file index (app.file_nodes), the
// safe filesystem operations, trash, versions, quarantine and ingest. It has no
// HTTP surface; API handlers, the tus finisher, the SFTPGo hooks and the worker
// call it with an already-authorised context (this package performs no
// permission checks: authz is the caller's job, see internal/authz).
//
// # Crash consistency
//
// The filesystem is authoritative for content and existence, the index for
// identity and attribution (storage.md section 2). A mutation therefore runs as:
//
//  1. begin a transaction and take the project's advisory lock (serialises
//     EasyFTP's own mutations of one project);
//  2. read and validate against the index;
//  3. perform the filesystem change (rename, link, copy into a hidden temp and
//     rename) while the transaction is still open and register its undo;
//  4. write the index rows and the audit event in the same transaction
//     (Pattern A, audit/writer: a failed audit write rolls the transaction back);
//  5. commit; if any step from 3 to 5 failed, the registered undos run in
//     reverse so disk and index agree again.
//
// Destructive filesystem steps (purge) run only after commit. The remaining
// windows are a crash between step 3 and the commit (disk ahead of the index:
// the reconciler indexes the new entry or detects the rename by inode) and a
// crash between the commit and a post-commit purge (an orphan in trash/,
// versions/ or quarantine/, which the reconciler and purge jobs report). Every
// window converges because the reconciler trusts the filesystem.
package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Conflict is the policy for a name that is already taken.
type Conflict string

// Conflict policies (ConflictPolicy in the API).
const (
	ConflictFail     Conflict = "fail"
	ConflictKeepBoth Conflict = "keep_both"
	ConflictReplace  Conflict = "replace"
	ConflictSkip     Conflict = "skip"
)

// Error codes (problem codes of the API).
const (
	CodeNotFound       = "not_found"
	CodeNameConflict   = "name_conflict"
	CodeNameInvalid    = "name_invalid"
	CodeParentMissing  = "restore_parent_missing"
	CodeNotFolder      = "parent_not_folder"
	CodeInvalidMove    = "invalid_move"
	CodeSymlink        = "symlink_refused"
	CodeScanHold       = "scan_hold"
	CodeInvalidRequest = "invalid_request"
	CodeSkipped        = "skipped"
	CodeInternal       = "internal"
)

// Error carries a problem code.
type Error struct {
	Code string
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	switch {
	case e.Err != nil && e.Msg != "":
		return e.Code + ": " + e.Msg + ": " + e.Err.Error()
	case e.Err != nil:
		return e.Code + ": " + e.Err.Error()
	case e.Msg != "":
		return e.Code + ": " + e.Msg
	}
	return e.Code
}
func (e *Error) Unwrap() error { return e.Err }

func errf(code, format string, a ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// Sentinels for errors.Is.
var (
	ErrNotFound      = &Error{Code: CodeNotFound}
	ErrConflict      = &Error{Code: CodeNameConflict}
	ErrParentMissing = &Error{Code: CodeParentMissing}
)

func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Msg == "" && t.Err == nil && t.Code == e.Code
}

// Code maps any error to a problem code.
func Code(err error) string {
	var fe *Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &fe):
		return fe.Code
	case errors.Is(err, paths.ErrInvalid):
		return CodeNameInvalid
	case errors.Is(err, ErrSymlink):
		return CodeSymlink
	case errors.Is(err, ErrExists):
		return CodeNameConflict
	case errors.Is(err, pgx.ErrNoRows):
		return CodeNotFound
	}
	return CodeInternal
}

// Actor identifies who performs an operation; it becomes the audit actor and the
// created_by / modified_by / *_via attribution.
type Actor struct {
	Type          audit.ActorType // default user
	UserID        string
	Username      string
	Role          string
	Source        audit.Source // web, api, share, sftp, ftp, ftps, webdav, worker, reconciler, system
	IP            netip.Addr
	UserAgent     string
	SessionRef    string
	RequestID     string
	CorrelationID string
	// Quiet suppresses audit events: the caller already audited the operation (SFTPGo hook
	// index sync) and only the file index is brought in line.
	Quiet bool
	// InTx, when set, runs inside the operation's transaction just before the
	// commit (e.g. mark the tus transfer completed). Its error aborts the operation.
	InTx func(ctx context.Context, tx pgx.Tx) error
}

// SystemActor is the actor of worker and reconciler operations.
func SystemActor(src audit.Source) Actor { return Actor{Type: audit.ActorSystem, Source: src} }

func (a Actor) actorType() audit.ActorType {
	if a.Type == "" {
		if a.UserID != "" {
			return audit.ActorUser
		}
		return audit.ActorSystem
	}
	return a.Type
}

func (a Actor) source() audit.Source {
	if a.Source == "" {
		return "api"
	}
	return a.Source
}

func (a Actor) uuid() pgtype.UUID {
	if a.UserID == "" {
		return pgtype.UUID{}
	}
	u, err := ids.Parse(a.UserID)
	if err != nil {
		return pgtype.UUID{}
	}
	return u
}

func (a Actor) via() pgtype.Text { return pgtype.Text{String: string(a.source()), Valid: true} }

// Project is the storage view of a project.
type Project struct {
	ID       pgtype.UUID
	Key      string // storage_key (directory name on disk)
	ClientID string // primary client, required by file audit events
	Status   string
}

// IDString is the project id as text.
func (p Project) IDString() string { return ids.String(p.ID) }

// DB is what Service needs from *pgxpool.Pool.
type DB interface {
	sqlc.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Service is the storage core.
type Service struct {
	DB       DB
	FS       *FS
	Settings SettingsSource
	Log      *slog.Logger
	Now      func() time.Time
	// AuditWrite writes an event in the operation's transaction (default
	// writer.Write). Tests inject failures here.
	AuditWrite func(ctx context.Context, tx pgx.Tx, ev *audit.Event) error
}

// New builds a Service.
func New(db DB, fs *FS, settings SettingsSource, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{DB: db, FS: fs, Settings: settings, Log: log, Now: time.Now, AuditWrite: writer.Write}
}

// txc is the per-operation context: the open transaction, queries bound to it,
// the undo stack and the post-commit actions.
type txc struct {
	s    *Service
	ctx  context.Context
	tx   pgx.Tx
	q    *sqlc.Queries
	a    Actor
	undo []func()
	post []func()
	set  Settings
}

func (c *txc) onUndo(f func())   { c.undo = append(c.undo, f) }
func (c *txc) onCommit(f func()) { c.post = append(c.post, f) }

func (c *txc) emit(ev *audit.Event) error {
	if c.a.Quiet {
		return nil
	}
	return c.s.AuditWrite(c.ctx, c.tx, ev)
}

// run executes fn in a transaction with the undo/post-commit machinery described
// in the package comment. The caller's Actor.InTx hook runs before the commit.
func (s *Service) run(ctx context.Context, a Actor, fn func(c *txc) error) (err error) {
	set, err := s.Settings.Load(ctx)
	if err != nil {
		return fmt.Errorf("files: settings: %w", err)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return fmt.Errorf("files: begin: %w", err)
	}
	c := &txc{s: s, ctx: ctx, tx: tx, q: sqlc.New(tx), a: a, set: set}
	committed := false
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("files: panic: %v", r)
		}
		if !committed {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			for i := len(c.undo) - 1; i >= 0; i-- {
				c.undo[i]()
			}
		}
	}()
	if err = fn(c); err != nil {
		return err
	}
	if a.InTx != nil {
		if err = a.InTx(ctx, tx); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("files: commit: %w", err)
	}
	committed = true
	for _, f := range c.post {
		f()
	}
	return nil
}

// lockProjects takes the per-project advisory locks (sorted, so no deadlocks).
func (c *txc) lockProjects(keys ...string) error {
	if len(keys) == 2 && keys[0] == keys[1] {
		keys = keys[:1]
	}
	if len(keys) == 2 && keys[0] > keys[1] {
		keys[0], keys[1] = keys[1], keys[0]
	}
	for _, k := range keys {
		if err := c.q.LockProjectFiles(c.ctx, k); err != nil {
			return err
		}
	}
	return nil
}

func (c *txc) project(id pgtype.UUID) (Project, error) {
	return c.s.projectQ(c.ctx, c.q, id)
}

func (s *Service) projectQ(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (Project, error) {
	r, err := q.GetProjectStorage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, &Error{Code: CodeNotFound, Msg: "project"}
	}
	if err != nil {
		return Project{}, err
	}
	p := Project{ID: r.ID, Key: ids.String(r.StorageKey), Status: r.Status}
	if r.PrimaryClientID.Valid {
		p.ClientID = ids.String(r.PrimaryClientID)
	}
	return p, nil
}

// GetProject loads a project's storage view.
func (s *Service) GetProject(ctx context.Context, id pgtype.UUID) (Project, error) {
	return s.projectQ(ctx, sqlc.New(s.DB), id)
}

// EnsureProjectDirs creates projects/<key>/files, trash/<key> and versions/<key>
// (storage.md section 11). Idempotent.
func (s *Service) EnsureProjectDirs(key string) error {
	for _, d := range []string{liveRel(key, "/"), "trash/" + key, "versions/" + key} {
		if err := s.FS.MkdirAll(d); err != nil {
			return err
		}
	}
	return nil
}

// ---- audit helpers ---------------------------------------------------------

func objType(kind string) string {
	if kind == "dir" {
		return "folder"
	}
	return "file"
}

// eventType picks the file.* or folder.* type for a node kind.
func eventType(kind, verb string) string {
	if kind == "dir" {
		return "folder." + verb
	}
	return "file." + verb
}

func category(t string) string { return t[:strings.IndexByte(t, '.')] }

// newEvent builds a success event for project p. The caller sets object/target details.
func (c *txc) newEvent(p Project, typ string) *audit.Event {
	a := c.a
	ev := &audit.Event{
		EventType: typ, Category: category(typ), Outcome: audit.OutcomeSuccess, Severity: audit.SevInfo,
		ActorType: a.actorType(), ActorUserID: a.UserID, ActorUsername: a.Username, ActorRole: a.Role,
		ClientID: p.ClientID, ProjectID: p.IDString(), Source: a.source(), SourceIP: a.IP,
		UserAgent: a.UserAgent, SessionRef: a.SessionRef, RequestID: a.RequestID, CorrelationID: a.CorrelationID,
	}
	switch ev.ActorType {
	case audit.ActorUser:
	case audit.ActorShareLink: // keep "share:<id>" so the event names the link
		ev.ActorUserID, ev.ActorRole = "", ""
	default:
		ev.ActorUserID, ev.ActorUsername, ev.ActorRole = "", "", ""
	}
	return ev
}

// nodeEvent is newEvent for a node: type file.x / folder.x with object details filled in.
func (c *txc) nodeEvent(p Project, n sqlc.AppFileNode, verb string) *audit.Event {
	ev := c.newEvent(p, eventType(n.Kind, verb))
	ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = objType(n.Kind), ids.String(n.ID), n.Name, n.Path
	return ev
}

// ---- small shared helpers ---------------------------------------------------

func tsNow(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func txt(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func i8(n int64) pgtype.Int8 { return pgtype.Int8{Int64: n, Valid: true} }

func nsTime(ns int64) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Unix(0, ns).UTC(), Valid: true}
}

func hexSHA(b []byte) string {
	const hx = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, hx[c>>4], hx[c&15])
	}
	return string(out)
}

// escapeLike escapes LIKE metacharacters (the queries use ESCAPE '\').
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func subtreeLike(path string) string { return escapeLike(path) + "/%" }

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// ScanInitial is the scan status of newly indexed content.
func (s Settings) scanInitial() string {
	if s.ClamEnabled {
		return "pending"
	}
	return "skipped"
}

// SameMTime compares a stored timestamptz (microsecond precision) with a
// filesystem mtime in nanoseconds.
func SameMTime(t pgtype.Timestamptz, ns int64) bool {
	return t.Valid && t.Time.UnixMicro() == ns/1000
}
