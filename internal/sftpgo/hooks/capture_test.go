// SPDX-License-Identifier: AGPL-3.0-only

package hooks

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

const (
	pkey = "0197a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	proj = "0197a1b2-0000-7000-8000-000000000001"
	cli  = "0197a1b2-0000-7000-8000-000000000002"
	usr  = "0197a1b2-0000-7000-8000-000000000003"
)

type fakeResolver struct {
	calls atomic.Int32
	err   error
}

func (f *fakeResolver) User(context.Context, string) (*capture.UserInfo, error) {
	f.calls.Add(1)
	return &capture.UserInfo{ID: usr, Username: "alice", Kind: "client", ClientID: cli}, f.err
}
func (f *fakeResolver) ProjectByStorageKey(context.Context, string) (*capture.ProjectInfo, error) {
	return &capture.ProjectInfo{ID: proj, ClientID: cli}, f.err
}

// noDB refuses every transaction: a denial must still deny when its audit
// event cannot be written, and an allow path needs the store (fail closed).
type noDB struct{ begins atomic.Int32 }

func (n *noDB) Begin(context.Context) (pgx.Tx, error) {
	n.begins.Add(1)
	return nil, errors.New("store down")
}
func (n *noDB) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

type fakeAuthz struct {
	perms authz.PermSet
	err   error
}

func (f fakeAuthz) Effective(_ context.Context, _, _, p string, _ time.Time) (authz.Decision, error) {
	return authz.Decision{Permissions: f.perms, Path: p}, f.err
}

type gate struct {
	ok  bool
	err error
}

func (g gate) Allowed(context.Context, string, string) (bool, error) { return g.ok, g.err }

func newCaptureHandler(kill killswitch.Checker, az Authorizer, sg ScanGate, res *fakeResolver, db *noDB) http.Handler {
	return New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Kill: kill, Authz: az, Scan: sg,
		Capture: &capture.Recorder{DB: db, Resolver: res}})
}

func preBody(action string) string {
	return `{"action":"` + action + `","username":"alice","path":"` + userdef.MappedPath(pkey) + `/a.txt","virtual_path":"/Acme/Alpha/a.txt","status":1,"protocol":"SFTP","ip":"10.0.0.1","session_id":"SFTP_1","timestamp":1796587601817516818}`
}

func healthy() killswitch.Checker { return killswitch.Static{Level: killswitch.Healthy} }

func TestPreHooksDenyWhenKillSwitchTripped(t *testing.T) {
	for _, a := range []string{"pre-upload", "pre-download", "pre-delete"} {
		res, db := &fakeResolver{}, &noDB{}
		h := newCaptureHandler(killswitch.Static{Level: killswitch.Tripped, Reason: "sealer lag"}, fakeAuthz{perms: authz.PermAll}, nil, res, db)
		if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody(a)); c != 403 {
			t.Errorf("%s: %d, want 403", a, c)
		}
		if res.calls.Load() != 0 || db.begins.Load() != 0 {
			t.Errorf("%s: a tripped kill switch must deny before touching anything", a)
		}
	}
}

func TestPreHooksFailClosedWithoutKillSwitch(t *testing.T) {
	h := newCaptureHandler(nil, fakeAuthz{perms: authz.PermAll}, nil, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c != 403 {
		t.Errorf("%d", c)
	}
}

func TestLegacyKillSwitchAdapter(t *testing.T) {
	h := New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), KillSwitch: denyAll{}, Authz: fakeAuthz{perms: authz.PermAll},
		Capture: &capture.Recorder{DB: &noDB{}, Resolver: &fakeResolver{}}})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-upload")); c != 403 {
		t.Errorf("%d", c)
	}
}

type denyAll struct{}

func (denyAll) Allow() bool { return false }

func TestRevokedPermissionDenied(t *testing.T) {
	cases := map[string]authz.PermSet{
		"pre-upload":   authz.PermAllFiles &^ authz.PermUpload,
		"pre-download": authz.PermAllFiles &^ authz.PermDownload,
		"pre-delete":   authz.PermAllFiles &^ authz.PermDelete,
	}
	for action, perms := range cases {
		db := &noDB{}
		h := newCaptureHandler(healthy(), fakeAuthz{perms: perms}, nil, &fakeResolver{}, db)
		if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody(action)); c != 403 {
			t.Errorf("%s with the permission revoked: %d, want 403", action, c)
		}
		if db.begins.Load() != 1 { // the denial is audited (the write fails here, still denied)
			t.Errorf("%s: denial was not audited (%d writes)", action, db.begins.Load())
		}
	}
}

func TestAuthzFailureAndResolverFailureAreNotAllowed(t *testing.T) {
	h := newCaptureHandler(healthy(), fakeAuthz{err: errors.New("db")}, nil, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c != 503 {
		t.Errorf("authz error: %d", c)
	}
	h = newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, nil, &fakeResolver{err: errors.New("db")}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c != 503 {
		t.Errorf("resolver error: %d", c)
	}
}

func TestScanGateDeniesDownloadOnly(t *testing.T) {
	h := newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, gate{ok: false}, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c != 403 {
		t.Errorf("unscanned download: %d", c)
	}
	h = newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, gate{err: errors.New("x")}, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c != 503 {
		t.Errorf("gate error: %d", c)
	}
	// pre-delete does not consult the gate: it reaches the allow path.
	h = newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, gate{ok: false}, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-delete")); c != 200 {
		t.Errorf("pre-delete: %d", c)
	}
}

func TestStartedEventFailureDeniesTransfer(t *testing.T) {
	db := &noDB{}
	h := newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, nil, &fakeResolver{}, db)
	for _, a := range []string{"pre-upload", "pre-download"} {
		if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody(a)); c != 503 {
			t.Errorf("%s with the audit store down: %d, want a non-2xx", a, c)
		}
	}
}

func TestPostActionAuditFailureIsNon2xx(t *testing.T) {
	h := newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, nil, &fakeResolver{}, &noDB{})
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("rename")); c != 503 {
		t.Errorf("%d", c)
	}
	if c := call(h, "POST", "/internal/sftpgo/action", "s", `{bad`); c != 400 {
		t.Errorf("bad payload: %d", c)
	}
}

// An out-of-range timestamp is a client error (4xx, never retried), not a 503.
func TestOutOfRangeTimestampIsA4xx(t *testing.T) {
	h := newCaptureHandler(healthy(), fakeAuthz{perms: authz.PermAll}, nil, &fakeResolver{}, &noDB{})
	for _, a := range []string{"upload", "pre-upload", "rename"} {
		body := strings.Replace(preBody(a), `"timestamp":`, `"timestamp":9,"x":`, 1)
		if !strings.Contains(body, `"timestamp":9`) {
			body = `{"action":"` + a + `","username":"alice","timestamp":9}`
		}
		if c := call(h, "POST", "/internal/sftpgo/action", "s", body); c != 400 {
			t.Errorf("%s with timestamp 9: %d, want 400", a, c)
		}
	}
}

func TestConnectDeniedWhenTrippedAndDisconnectParsesQuery(t *testing.T) {
	h := newCaptureHandler(killswitch.Static{Level: killswitch.Tripped}, fakeAuthz{}, nil, &fakeResolver{}, &noDB{})
	if c := call(h, "GET", "/internal/sftpgo/connect?ip=1.2.3.4&protocol=SSH", "s", ""); c != 403 {
		t.Errorf("connect while tripped: %d", c)
	}
	db := &noDB{}
	h = newCaptureHandler(healthy(), fakeAuthz{}, nil, &fakeResolver{}, db)
	req := httptest.NewRequest("GET", "/internal/sftpgo/disconnect?ip=1.2.3.4&protocol=SFTP&username=alice&connection_duration=1500", strings.NewReader(""))
	req.Header.Set(SecretHeader, "s")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 503 || db.begins.Load() != 1 { // store down: non-2xx, and it tried to write
		t.Errorf("disconnect: %d, begins %d", rec.Code, db.begins.Load())
	}
}

type fakeIndex struct {
	paths    []string
	projects []string
	trashed  []string
}

func (f *fakeIndex) SyncPath(_ context.Context, project, path, user, _, source string) error {
	f.paths = append(f.paths, project+"|"+path+"|"+user+"|"+source)
	return nil
}
func (f *fakeIndex) SyncProject(project, _, _, _ string) { f.projects = append(f.projects, project) }
func (f *fakeIndex) TrashPath(_ context.Context, project, path, _, _, _ string) error {
	f.trashed = append(f.trashed, project+"|"+path)
	return nil
}

// A successful protocol upload or mkdir indexes that path; rename/delete repair the
// project; failures and pre-hooks do nothing. Without this the web listing misses
// files uploaded over SFTP until the nightly reconciler.
func TestHookSyncsIndexAfterProtocolOps(t *testing.T) {
	idx := &fakeIndex{}
	h := &handler{d: Deps{Index: idx, Capture: &capture.Recorder{Resolver: &fakeResolver{}}}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mk := func(action string, status int) capture.Op {
		op, err := capture.ParseHook([]byte(`{"action":"` + action + `","username":"alice","path":"` + userdef.MappedPath(pkey) +
			`/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","status":` + string(rune('0'+status)) + `,"protocol":"SFTP","ip":"10.0.0.1","session_id":"SFTP_1","timestamp":1796587601817516818}`))
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	sync := func(op capture.Op) {
		tg, err := h.d.Capture.Resolve(context.Background(), op)
		if err != nil {
			t.Fatal(err)
		}
		h.syncIndex(context.Background(), op, tg)
	}
	sync(mk("upload", 1))
	sync(mk("upload", 2))
	sync(mk("download", 1))
	sync(mk("rename", 1))
	if len(idx.paths) != 1 || idx.paths[0] != proj+"|/docs/a.txt|"+usr+"|sftp" {
		t.Fatalf("paths %v", idx.paths)
	}
	if len(idx.projects) != 1 || idx.projects[0] != proj {
		t.Fatalf("projects %v", idx.projects)
	}
}

// pre-delete moves the file to the project trash through the index syncer, so a
// protocol delete is restorable; a trash failure refuses the delete.
func TestPreDeleteTrashesFile(t *testing.T) {
	idx := &fakeIndex{}
	h := New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Kill: healthy(), Index: idx,
		Authz:   fakeAuthz{perms: authz.PermDelete},
		Capture: &capture.Recorder{DB: &noDB{}, Resolver: &fakeResolver{}}})
	req := httptest.NewRequest("POST", "/internal/sftpgo/action", strings.NewReader(preBody("pre-delete")))
	req.Header.Set(SecretHeader, "s")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 || len(idx.trashed) != 1 || idx.trashed[0] != proj+"|/a.txt" {
		t.Fatalf("code %d trashed %v", rr.Code, idx.trashed)
	}
}

type fakeFloor struct {
	ok    bool
	calls atomic.Int32
}

func (f *fakeFloor) Check(context.Context, int64) (bool, error) { f.calls.Add(1); return f.ok, nil }

func TestPreUploadDiskFloor(t *testing.T) {
	mk := func(fl DiskFloor) (http.Handler, *noDB) {
		db := &noDB{}
		return New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Kill: healthy(),
			Authz: fakeAuthz{perms: authz.PermAll}, Capture: &capture.Recorder{DB: db, Resolver: &fakeResolver{}}, Floor: fl}), db
	}
	// Below the floor: denied (403) and the denial is audited.
	deny := &fakeFloor{ok: false}
	h, db := mk(deny)
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-upload")); c != 403 {
		t.Fatalf("pre-upload below the floor: %d, want 403", c)
	}
	if db.begins.Load() != 1 || deny.calls.Load() != 1 {
		t.Errorf("denial not audited or floor not consulted")
	}
	// Above the floor the hook goes on to the started event (store is down here: 503, not 403).
	allow := &fakeFloor{ok: true}
	h, _ = mk(allow)
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-upload")); c != 503 {
		t.Fatalf("pre-upload above the floor: %d, want to reach the audit write (503)", c)
	}
	// Downloads are never subject to the floor.
	h, _ = mk(deny)
	if c := call(h, "POST", "/internal/sftpgo/action", "s", preBody("pre-download")); c == 403 {
		t.Fatalf("pre-download must not be denied by the disk floor")
	}
}
