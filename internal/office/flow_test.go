// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// fake is in-memory storage, session store, job queue and audit log.
type fake struct {
	nodes    map[pgtype.UUID]files.Node
	content  map[pgtype.UUID]string
	versions map[pgtype.UUID][]string
	ses      sqlc.AppOfficeEditSession
	job      sqlc.AppConversionJob
	perms    map[string]authz.PermSet // by user id
	events   []*audit.Event
	download string
	dlErr    error
	convErr  error
	converts []ConvertRequest
	writes   int
	quota    pgtype.Int8 // project quota; used bytes are the content held
}

func (f *fake) Get(_ context.Context, id pgtype.UUID) (files.Node, error) {
	n, ok := f.nodes[id]
	if !ok {
		return n, files.ErrNotFound
	}
	return n, nil
}

func (f *fake) GetProject(_ context.Context, id pgtype.UUID) (files.Project, error) {
	return files.Project{ID: id, ClientID: ids.String(ids.NewUUID())}, nil
}

func (f *fake) put(n files.Node, body string) files.Node {
	sum := sha256.Sum256([]byte(body))
	n.Sha256, n.SizeBytes = sum[:], pgtype.Int8{Int64: int64(len(body)), Valid: true}
	f.nodes[n.ID], f.content[n.ID] = n, body
	return n
}

func (f *fake) IngestFromStaging(ctx context.Context, p files.IngestParams) (files.IngestResult, error) {
	b, err := os.ReadFile(p.StagingFile)
	if err != nil {
		return files.IngestResult{}, err
	}
	n := f.put(files.Node{ID: ids.NewUUID(), ProjectID: p.ProjectID, Kind: "file", Name: path.Base(p.Path), Path: p.Path, VersionNo: 1}, string(b))
	f.writes++
	res := files.IngestResult{Node: n, Created: true}
	return res, p.OnIngested(ctx, nil, res)
}

func (f *fake) ReplaceFromStaging(ctx context.Context, id pgtype.UUID, p files.IngestParams) (files.IngestResult, error) {
	b, err := os.ReadFile(p.StagingFile)
	if err != nil {
		return files.IngestResult{}, err
	}
	n := f.nodes[id]
	res := files.IngestResult{Node: n, Unchanged: f.content[id] == string(b)}
	if !res.Unchanged {
		f.versions[id] = append(f.versions[id], f.content[id])
		n.VersionNo++
		res.Node, res.Replaced = f.put(n, string(b)), true
		f.writes++
	}
	return res, p.OnIngested(ctx, nil, res)
}

func (f *fake) Convert(_ context.Context, r ConvertRequest) (string, error) {
	f.converts = append(f.converts, r)
	return "http://documentserver/cache/converted", f.convErr
}

func (f *fake) Download(context.Context, string) (io.ReadCloser, int64, error) {
	if f.dlErr != nil {
		return nil, 0, f.dlErr
	}
	return io.NopCloser(strings.NewReader(f.download)), int64(len(f.download)), nil
}

func (f *fake) Internal(u string) (string, error) { return RewriteURL(u, "http://documentserver") }

func (f *fake) GetOfficeSession(_ context.Context, id pgtype.UUID) (sqlc.AppOfficeEditSession, error) {
	if id != f.ses.ID {
		return sqlc.AppOfficeEditSession{}, pgx.ErrNoRows
	}
	return f.ses, nil
}

func (f *fake) TouchOfficeSession(_ context.Context, p sqlc.TouchOfficeSessionParams) error {
	f.ses.Connected = p.Connected
	return nil
}

func (f *fake) EndOfficeSession(_ context.Context, p sqlc.EndOfficeSessionParams) error {
	f.ses.Status, f.ses.Connected = p.Status, nil
	return nil
}

func (f *fake) SetOfficeSessionContent(_ context.Context, p sqlc.SetOfficeSessionContentParams) error {
	f.ses.ContentSha256, f.ses.OutputNodeID = p.ContentSha256, p.OutputNodeID
	return nil
}

func (f *fake) SucceedConversionJob(_ context.Context, p sqlc.SucceedConversionJobParams) (int64, error) {
	if f.job.Status != JobRunning || f.job.Attempts != p.Attempts {
		return 0, nil
	}
	f.job.Status, f.job.ResultNodeID = JobSucceeded, p.ResultNodeID
	return 1, nil
}
func (f *fake) UploadsLockProject(context.Context, string) error { return nil }
func (f *fake) UploadsProjectQuota(context.Context, pgtype.UUID) (sqlc.UploadsProjectQuotaRow, error) {
	q := sqlc.UploadsProjectQuotaRow{QuotaBytes: f.quota}
	for _, c := range f.content {
		q.UsedBytes += int64(len(c))
	}
	return q, nil
}
func (f *fake) InsertTransfer(context.Context, Transfer) error { return nil }
func (f *fake) Audit(_ context.Context, ev *audit.Event) error {
	full := *ev // the writer fills these
	full.ID, full.OccurredAt, full.SchemaVer = ids.String(ids.NewUUID()), time.Now(), 1
	if err := full.Validate(); err != nil {
		return err
	}
	f.events = append(f.events, ev)
	return nil
}

func (f *fake) ClaimConversionJob(context.Context, int32) (sqlc.AppConversionJob, error) {
	if f.job.Status != JobQueued {
		return sqlc.AppConversionJob{}, pgx.ErrNoRows
	}
	f.job.Status, f.job.Attempts = JobRunning, f.job.Attempts+1
	return f.job, nil
}

func (f *fake) RequeueConversionJob(_ context.Context, p sqlc.RequeueConversionJobParams) error {
	f.job.Status, f.job.Attempts = JobQueued, p.Attempts
	return nil
}

func (f *fake) FailConversionJob(_ context.Context, p sqlc.FailConversionJobParams) error {
	f.job.Status, f.job.ErrorCode = JobFailed, p.ErrorCode
	return nil
}

func (f *fake) grant(_ context.Context, user, _, _ string) (Grant, error) {
	return Grant{Perms: f.perms[user], Username: "someone"}, nil
}

func (f *fake) types() string {
	var s []string
	for _, e := range f.events {
		s = append(s, e.EventType)
	}
	return strings.Join(s, " ")
}

func newFake() *fake {
	return &fake{nodes: map[pgtype.UUID]files.Node{}, content: map[pgtype.UUID]string{}, versions: map[pgtype.UUID][]string{}, perms: map[string]authz.PermSet{}}
}

// editing sets up a file with an open session of one user with full rights.
func editing(t *testing.T, name string) (*fake, *Saver, files.Node, pgtype.UUID) {
	f := newFake()
	user, pid := ids.NewUUID(), ids.NewUUID()
	n := f.put(files.Node{ID: ids.NewUUID(), ProjectID: pid, Kind: "file", Name: name, Path: "/dir/" + name, VersionNo: 1}, "original")
	f.perms[ids.String(user)] = authz.PermAllFiles
	f.ses = sqlc.AppOfficeEditSession{ID: ids.NewUUID(), ProjectID: pid, NodeID: n.ID, DocKey: "key", Status: SessionActive,
		OpenedBy: user, Participants: []pgtype.UUID{user}, ContentSha256: n.Sha256}
	s := &Saver{Sessions: f, Files: f, DS: f, Perms: f.grant, Tx: func(pgx.Tx) TxOps { return f }, Record: f.Audit, StagingDir: t.TempDir()}
	return f, s, n, user
}

func cbk(status int, filetype string) Callback {
	return Callback{Key: "key", Status: status, FileType: filetype, URL: "http://172.16.0.45/onlyoffice/cache/x"}
}

func TestSaveBack(t *testing.T) {
	ctx := context.Background()
	f, s, n, user := editing(t, "a.docx")

	c := cbk(StatusEditing, "")
	c.Users = []string{ids.String(user)}
	if err := s.Handle(ctx, f.ses.ID, c); err != nil || len(f.ses.Connected) != 1 {
		t.Fatalf("editing: %v %v", err, f.ses.Connected)
	}

	f.download = "forced"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusForceSave, "docx")); err != nil {
		t.Fatal(err)
	}
	if f.content[n.ID] != "forced" || f.ses.Status != SessionActive || string(f.ses.ContentSha256) != string(f.nodes[n.ID].Sha256) {
		t.Fatalf("forcesave: %q %s", f.content[n.ID], f.ses.Status)
	}
	// A repeated callback with the same content makes no second version.
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusForceSave, "docx")); err != nil || f.writes != 1 {
		t.Fatalf("replayed forcesave: %v, %d writes", err, f.writes)
	}

	f.download = "final"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err != nil {
		t.Fatal(err)
	}
	if f.content[n.ID] != "final" || strings.Join(f.versions[n.ID], ",") != "original,forced" || f.ses.Status != SessionSaved {
		t.Fatalf("save: %q %v %s", f.content[n.ID], f.versions[n.ID], f.ses.Status)
	}
	if f.types() != "file.office.saved file.office.saved" {
		t.Fatalf("events: %s", f.types())
	}
	// After the final save, a late or repeated callback writes nothing.
	f.download = "stale"
	for _, st := range []int{StatusSave, StatusForceSave, StatusEditing, StatusClosed} {
		if err := s.Handle(ctx, f.ses.ID, cbk(st, "docx")); err != nil {
			t.Fatal(err)
		}
	}
	if f.content[n.ID] != "final" || f.ses.Status != SessionSaved {
		t.Fatal("a closed session was changed")
	}
}

func TestSaveBackFailures(t *testing.T) {
	ctx := context.Background()

	f, s, n, _ := editing(t, "a.docx")
	f.dlErr = errors.New("boom")
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err == nil || f.ses.Status != SessionActive {
		t.Fatalf("a failed download must be retried: %v %s", err, f.ses.Status)
	}
	f.dlErr, f.download = nil, "new"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err != nil || f.content[n.ID] != "new" {
		t.Fatalf("retry: %v", err)
	}

	// Access revoked (or view only) since the editor was opened: nothing is written.
	f, s, n, user := editing(t, "a.docx")
	f.perms[ids.String(user)] = authz.PermList | authz.PermDownload
	f.download = "new"
	// A user who never got an edit config does not count, whatever their rights.
	viewer := ids.NewUUID()
	f.perms[ids.String(viewer)] = authz.PermAllFiles
	c := cbk(StatusSave, "docx")
	c.Users = []string{ids.String(viewer)}
	if err := s.Handle(ctx, f.ses.ID, c); err != nil || f.writes != 0 || f.content[n.ID] != "original" || f.ses.Status != SessionError {
		t.Fatalf("denied save: %v %d %s", err, f.writes, f.ses.Status)
	}
	if f.events[0].Outcome != audit.OutcomeDenied {
		t.Fatalf("events: %s", f.types())
	}

	f, s, _, _ = editing(t, "a.docx")
	if err := s.Handle(ctx, ids.NewUUID(), cbk(StatusSave, "docx")); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("unknown session: %v", err)
	}
	c = cbk(StatusSave, "docx")
	c.Key = "other"
	if err := s.Handle(ctx, f.ses.ID, c); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("wrong key: %v", err)
	}
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusForceSaveError, "")); err != nil || f.ses.Status != SessionActive {
		t.Fatal("a forcesave error keeps the lock")
	}
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSaveError, "")); err != nil || f.ses.Status != SessionError {
		t.Fatal("a save error releases the lock")
	}
	f, s, _, _ = editing(t, "a.docx")
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusClosed, "")); err != nil || f.ses.Status != SessionClosed || f.writes != 0 {
		t.Fatal("closed without changes")
	}
	f, s, _, _ = editing(t, "a.docx")
	s.Writable = func() bool { return false }
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err == nil || f.writes != 0 {
		t.Fatal("nothing may be written while the audit log is down")
	}
}

func TestSaveBackOtherFormat(t *testing.T) {
	ctx := context.Background()

	// odt comes back as docx: converted back and saved in place.
	f, s, n, _ := editing(t, "a.odt")
	f.download = "as odt"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err != nil {
		t.Fatal(err)
	}
	if len(f.converts) != 1 || f.converts[0].To != "odt" || f.converts[0].URL != "http://documentserver/cache/x" || f.content[n.ID] != "as odt" {
		t.Fatalf("convert back: %+v %q", f.converts, f.content[n.ID])
	}

	// .doc cannot be written: a .docx sibling, then updated; the original stays.
	f, s, n, _ = editing(t, "old.doc")
	f.download = "v1"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusForceSave, "docx")); err != nil {
		t.Fatal(err)
	}
	out := f.nodes[f.ses.OutputNodeID]
	if out.Path != "/dir/old.docx" || f.content[out.ID] != "v1" || f.content[n.ID] != "original" {
		t.Fatalf("sibling: %+v", out)
	}
	f.download = "v2"
	if err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx")); err != nil {
		t.Fatal(err)
	}
	if f.content[out.ID] != "v2" || f.content[n.ID] != "original" || len(f.nodes) != 2 {
		t.Fatalf("sibling update: %d nodes", len(f.nodes))
	}
}

func queued(t *testing.T, name, target string) (*fake, *Runner, files.Node) {
	f := newFake()
	user, pid := ids.NewUUID(), ids.NewUUID()
	n := f.put(files.Node{ID: ids.NewUUID(), ProjectID: pid, Kind: "file", Name: name, Path: "/dir/" + name, VersionNo: 1}, "source")
	f.perms[ids.String(user)] = authz.PermAllFiles
	f.job = sqlc.AppConversionJob{ID: ids.NewUUID(), ProjectID: pid, SourceNodeID: n.ID, SourceName: name, Target: target,
		Status: JobQueued, RequestedBy: user, CreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}
	r := &Runner{Jobs: f, Files: f, DS: f, Perms: f.grant, Tx: func(pgx.Tx) TxOps { return f }, Record: f.Audit,
		LinkKey: secret, AppURL: "http://app:8080", StagingDir: t.TempDir()}
	return f, r, n
}

func run(t *testing.T, r *Runner) bool {
	t.Helper()
	ran, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ran
}

func TestConversionJobStates(t *testing.T) {
	f, r, _ := queued(t, "a.docx", "pdf")
	f.download = "%PDF"
	if !run(t, r) || f.job.Status != JobSucceeded {
		t.Fatalf("job %s %s", f.job.Status, f.job.ErrorCode.String)
	}
	out := f.nodes[f.job.ResultNodeID]
	if out.Path != "/dir/a.pdf" || f.content[out.ID] != "%PDF" || f.types() != "file.conversion.completed" {
		t.Fatalf("output %+v, events %s", out, f.types())
	}
	if !strings.HasPrefix(f.converts[0].URL, "http://app:8080/api/v1/office/content/") || f.converts[0].From != "docx" {
		t.Fatalf("request %+v", f.converts[0])
	}
	if run(t, r) {
		t.Fatal("queue must be empty")
	}

	// A transient error is retried, then gives up.
	f, r, _ = queued(t, "a.docx", "pdf")
	f.convErr = errors.New("connection refused")
	for i := 1; i < maxAttempts; i++ {
		run(t, r)
		if f.job.Status != JobQueued {
			t.Fatalf("attempt %d: %s", i, f.job.Status)
		}
	}
	run(t, r)
	if f.job.Status != JobFailed || f.job.ErrorCode.String != "conversion_failed" || f.types() != "file.conversion.failed" {
		t.Fatalf("%s %s %s", f.job.Status, f.job.ErrorCode.String, f.types())
	}

	// Permanent errors fail at once.
	for want, setup := range map[string]func(f *fake, r *Runner){
		"conversion_failed": func(f *fake, _ *Runner) { f.convErr = &ConversionError{Code: -3} },
		"not_permitted": func(f *fake, _ *Runner) {
			f.perms[ids.String(f.job.RequestedBy)] = authz.PermList | authz.PermDownload
		},
		"source_missing":      func(f *fake, _ *Runner) { delete(f.nodes, f.job.SourceNodeID) },
		"convert_unsupported": func(f *fake, _ *Runner) { f.job.Target = "xlsx" },
		"quota_exceeded": func(_ *fake, r *Runner) {
			r.Quota = func(context.Context, pgtype.UUID, int64) (bool, error) { return false, nil }
		},
		"quarantined": func(_ *fake, r *Runner) {
			r.Scan = func(context.Context, files.Node) (string, error) { return "quarantined", nil }
		},
	} {
		f, r, _ := queued(t, "a.docx", "pdf")
		setup(f, r)
		run(t, r)
		if f.job.Status != JobFailed || f.job.ErrorCode.String != want || f.writes != 0 {
			t.Errorf("%s: %s %s", want, f.job.Status, f.job.ErrorCode.String)
		}
	}

	// Waiting for the virus scan costs no attempt, but not for ever.
	f, r, _ = queued(t, "a.docx", "pdf")
	r.Scan = func(context.Context, files.Node) (string, error) { return "scan_pending", nil }
	run(t, r)
	if f.job.Status != JobQueued || f.job.Attempts != 0 {
		t.Fatalf("waiting: %s %d", f.job.Status, f.job.Attempts)
	}
	r.Now = func() time.Time { return time.Now().Add(2 * scanWaitMax) }
	run(t, r)
	if f.job.Status != JobFailed || f.job.ErrorCode.String != "scan_pending" {
		t.Fatalf("waited too long: %s %s", f.job.Status, f.job.ErrorCode.String)
	}
}

// Only the users the callback names may authorise a save: another user's rights
// are never borrowed for their edits.
func TestSaveBackActor(t *testing.T) {
	ctx := context.Background()
	setup := func() (f *fake, s *Saver, n files.Node, a, b string) {
		f, s, n, ua := editing(t, "a.docx")
		ub := ids.NewUUID()
		f.ses.Participants = append(f.ses.Participants, ub)
		a, b = ids.String(ua), ids.String(ub)
		f.perms[b] = authz.PermList | authz.PermDownload // B's write access was revoked
		f.download = "B's edits"
		return f, s, n, a, b
	}
	action := func(c Callback, user string) Callback {
		_ = json.Unmarshal([]byte(`{"actions":[{"type":0,"userid":"`+user+`"}]}`), &c)
		return c
	}
	for name, mk := range map[string]func(b string) Callback{
		"users":   func(b string) Callback { c := cbk(StatusSave, "docx"); c.Users = []string{b}; return c },
		"actions": func(b string) Callback { return action(cbk(StatusSave, "docx"), b) },
		"unnamed": func(string) Callback { return cbk(StatusSave, "docx") },
	} {
		f, s, n, _, b := setup()
		if err := s.Handle(ctx, f.ses.ID, mk(b)); err != nil {
			t.Fatal(name, err)
		}
		if f.writes != 0 || f.content[n.ID] != "original" || f.ses.Status != SessionError {
			t.Fatalf("%s: saved on another user's permission: %d %q %s", name, f.writes, f.content[n.ID], f.ses.Status)
		}
		if len(f.events) != 1 || f.events[0].Outcome != audit.OutcomeDenied || f.events[0].ActorUserID != b {
			t.Fatalf("%s: denial not recorded against B: %+v", name, f.events)
		}
	}

	// `users` wins over the actions, and the save is A's when A is named.
	f, s, n, a, b := setup()
	c := action(cbk(StatusSave, "docx"), b)
	c.Users = []string{a}
	if err := s.Handle(ctx, f.ses.ID, c); err != nil || f.content[n.ID] != "B's edits" || f.events[0].ActorUserID != a {
		t.Fatalf("named user with rights: %v %+v", err, f.events)
	}

	// A refusal that cannot be audited is not final.
	f, s, _, _, b = setup()
	s.Record = func(context.Context, *audit.Event) error { return errors.New("audit store down") }
	c = cbk(StatusSave, "docx")
	c.Users = []string{b}
	if err := s.Handle(ctx, f.ses.ID, c); err == nil || IsPermanent(err) || f.ses.Status != SessionActive {
		t.Fatalf("unaudited refusal: %v %s", err, f.ses.Status)
	}
}

func TestSaveBackTransientOrPermanent(t *testing.T) {
	ctx := context.Background()
	type setup func(f *fake, s *Saver)
	transient := map[string]setup{
		"disk floor": func(_ *fake, s *Saver) { s.Floor = func(context.Context, int64) (bool, error) { return false, nil } },
		"audit down": func(_ *fake, s *Saver) { s.Writable = func() bool { return false } },
		"database": func(f *fake, s *Saver) {
			s.Perms = func(context.Context, string, string, string) (Grant, error) {
				return Grant{}, errors.New("connection refused")
			}
		},
		"download": func(f *fake, _ *Saver) { f.dlErr = context.DeadlineExceeded },
	}
	for name, fn := range transient {
		f, s, _, _ := editing(t, "a.docx")
		f.download = "new"
		fn(f, s)
		err := s.Handle(ctx, f.ses.ID, cbk(StatusSave, "docx"))
		if err == nil || IsPermanent(err) || f.ses.Status != SessionActive || f.writes != 0 {
			t.Errorf("%s: want a retry: %v %s", name, err, f.ses.Status)
		}
	}
	permanentCases := map[string]struct {
		set setup
		cb  Callback
	}{
		"file gone":   {func(f *fake, _ *Saver) { delete(f.nodes, f.ses.NodeID) }, cbk(StatusSave, "docx")},
		"bad type":    {func(*fake, *Saver) {}, cbk(StatusSave, "exe")},
		"too large":   {func(f *fake, _ *Saver) { f.dlErr = errTooLarge }, cbk(StatusSave, "docx")},
		"foreign url": {func(f *fake, _ *Saver) { f.dlErr = errNotDocServerURL }, cbk(StatusSave, "docx")},
	}
	for name, c := range permanentCases {
		f, s, _, _ := editing(t, "a.docx")
		c.set(f, s)
		err := s.Handle(ctx, f.ses.ID, c.cb)
		if !IsPermanent(err) || f.ses.Status != SessionError || f.types() != "file.office.save_failed" {
			t.Errorf("%s: want a final, audited discard: %v %s %q", name, err, f.ses.Status, f.types())
		}
	}
}

func TestConversionOutputChecks(t *testing.T) {
	// The source fits, the result does not.
	f, r, _ := queued(t, "a.docx", "pdf")
	f.quota = pgtype.Int8{Int64: 20, Valid: true}
	f.download = strings.Repeat("x", 100)
	run(t, r)
	if f.job.Status != JobFailed || f.job.ErrorCode.String != "quota_exceeded" || f.types() != "file.conversion.failed" {
		t.Fatalf("quota: %s %s %s", f.job.Status, f.job.ErrorCode.String, f.types())
	}

	// The floor is checked again with the output on disk.
	f, r, _ = queued(t, "a.docx", "pdf")
	calls := 0
	r.Floor = func(context.Context, int64) (bool, error) { calls++; return calls < 3, nil }
	f.download = "%PDF"
	run(t, r)
	if f.job.Status != JobQueued || calls != 3 || f.types() != "" {
		t.Fatalf("floor: %s %d %s", f.job.Status, calls, f.types())
	}

	// A runner whose job was taken over completes nothing.
	f, r, _ = queued(t, "a.docx", "pdf")
	f.download = "%PDF"
	r.Tx = func(pgx.Tx) TxOps {
		f.job.Attempts++ // another runner claimed it meanwhile
		return f
	}
	run(t, r)
	if f.job.Status != JobRunning || f.types() != "" {
		t.Fatalf("stale: %s %s", f.job.Status, f.types())
	}
}
