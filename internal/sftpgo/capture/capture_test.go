// SPDX-License-Identifier: AGPL-3.0-only

package capture

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

const (
	key      = "0197a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	projID   = "0197a1b2-0000-7000-8000-000000000001"
	clientID = "0197a1b2-0000-7000-8000-000000000002"
	testUser = "0197a1b2-0000-7000-8000-000000000003"
	root     = userdef.ProjectsRoot + "/" + key + "/files"
)

func tgt(src audit.Source) Target {
	return Target{User: &UserInfo{ID: testUser, Username: "alice", Kind: "client", ClientID: clientID, Role: "client_master"},
		Proj: &ProjectInfo{ID: projID, ClientID: clientID}, Rel: "/docs/a.txt", RelTarget: "/docs/b.txt", Source: src}
}

// Golden payloads: the shape SFTPGo v2.7.6 sends (dev/research/sftpgo-spike q2 and
// the integration capture), with the project path adapted to a storage key.
var goldenHook = map[string]string{
	"pre-upload":   `{"action":"pre-upload","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","fs_provider":0,"status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_abc_1","timestamp":1796587601817516818}`,
	"upload":       `{"action":"upload","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","file_size":10,"fs_provider":0,"status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_abc_1","timestamp":1796587601823312233,"elapsed":4}`,
	"upload-fail":  `{"action":"upload","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","file_size":3,"status":2,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_abc_1","timestamp":1796587601823312233}`,
	"upload-ftp":   `{"action":"upload","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","file_size":10,"status":1,"protocol":"FTP","ip":"172.20.0.1","session_id":"FTP_0_3","timestamp":1796587601823312233}`,
	"pre-download": `{"action":"pre-download","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","status":1,"protocol":"DAV","ip":"172.20.0.1","session_id":"DAV_x","timestamp":1796587602160258636}`,
	"download":     `{"action":"download","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","file_size":10,"status":1,"protocol":"DAV","ip":"172.20.0.1","session_id":"DAV_x","timestamp":1796587602166426819,"elapsed":16}`,
	"download-cut": `{"action":"download","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","file_size":4,"status":2,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602166426819}`,
	"delete":       `{"action":"delete","username":"alice","path":"` + root + `/docs/a.txt","virtual_path":"/Acme/Alpha/docs/a.txt","status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602470000000}`,
	"rename":       `{"action":"rename","username":"alice","path":"` + root + `/docs/a.txt","target_path":"` + root + `/docs/b.txt","virtual_path":"/Acme/Alpha/docs/a.txt","virtual_target_path":"/Acme/Alpha/docs/b.txt","status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602480000000}`,
	"move":         `{"action":"rename","username":"alice","path":"` + root + `/docs/a.txt","target_path":"` + root + `/other/b.txt","status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602480000000}`,
	"mkdir":        `{"action":"mkdir","username":"alice","path":"` + root + `/new","virtual_path":"/Acme/Alpha/new","status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602490000000}`,
	"rmdir":        `{"action":"rmdir","username":"alice","path":"` + root + `/new","virtual_path":"/Acme/Alpha/new","status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_x","timestamp":1796587602500000000}`,
	"copy":         `{"action":"copy","username":"alice","path":"` + root + `/docs/a.txt","target_path":"` + root + `/docs/b.txt","status":1,"protocol":"SSH","ip":"172.20.0.1","session_id":"SSH_x","timestamp":1796587602510000000}`,
	"ssh-hash":     `{"action":"ssh_cmd","username":"alice","path":"` + root + `/docs/a.txt","ssh_cmd":"sha256sum \"/Acme/Alpha/docs/a.txt\"","status":1,"protocol":"SSH","ip":"172.20.0.1","session_id":"SSH_x","timestamp":1796587602520000000}`,
	"ssh-pwd":      `{"action":"ssh_cmd","username":"alice","ssh_cmd":"pwd","status":1,"protocol":"SSH","ip":"172.20.0.1","session_id":"SSH_x","timestamp":1796587602520000000}`,
	"ssh-unknown":  `{"action":"ssh_cmd","username":"alice","path":"` + root + `/docs/a.txt","ssh_cmd":"rm -rf x","status":1,"protocol":"SSH","ip":"172.20.0.1","session_id":"SSH_x","timestamp":1796587602520000000}`,
}

func mustHook(t *testing.T, name string) Op {
	t.Helper()
	op, err := ParseHook([]byte(goldenHook[name]))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return op
}

func TestProjectOfIsInverseOfMappedPath(t *testing.T) {
	k, rel, ok := ProjectOf(userdef.MappedPath(key) + "/docs/a.txt")
	if !ok || k != key || rel != "/docs/a.txt" {
		t.Fatalf("got %q %q %v", k, rel, ok)
	}
	if k, rel, ok = ProjectOf(userdef.MappedPath(key)); !ok || k != key || rel != "/" {
		t.Fatalf("root: %q %q %v", k, rel, ok)
	}
	for _, bad := range []string{"/etc/passwd", userdef.ProjectsRoot + "/nope/files/x", userdef.ProjectsRoot + "/" + key + "/trash/x",
		userdef.ProjectsRoot + "/" + key + "/files/../../x", userdef.ProjectsRoot + "/" + key + "/files\x00"} {
		if _, _, ok := ProjectOf(bad); ok {
			t.Errorf("%q resolved", bad)
		}
	}
}

func TestMappings(t *testing.T) {
	cases := []struct {
		golden   string
		src      audit.Source
		mod      func(*Target)
		wantType string
		outcome  audit.Outcome
		check    func(t *testing.T, ev *audit.Event)
	}{
		{"pre-upload", "sftp", nil, "file.upload.started", audit.OutcomeSuccess, nil},
		{"upload", "sftp", nil, "file.upload.completed", audit.OutcomeSuccess, func(t *testing.T, ev *audit.Event) {
			if fmt.Sprint(ev.Metadata["bytes"]) != "10" || fmt.Sprint(ev.Metadata["duration_ms"]) != "4" || ev.SessionRef != "SFTP_abc_1" || ev.SourceIP.String() != "172.20.0.1" {
				t.Errorf("metadata %v session %q ip %v", ev.Metadata, ev.SessionRef, ev.SourceIP)
			}
		}},
		{"upload-fail", "sftp", nil, "file.upload.failed", audit.OutcomeFailure, nil},
		{"upload-ftp", "ftps", nil, "file.upload.completed", audit.OutcomeSuccess, func(t *testing.T, ev *audit.Event) {
			if ev.Metadata["completeness"] != "unverifiable" {
				t.Errorf("ftp completion must be flagged unverifiable: %v", ev.Metadata)
			}
		}},
		{"pre-download", "webdav", nil, "file.download.started", audit.OutcomeSuccess, nil},
		{"download", "webdav", nil, "file.download.completed", audit.OutcomeSuccess, nil},
		{"download-cut", "sftp", nil, "file.download.interrupted", audit.OutcomePartial, nil},
		{"delete", "sftp", nil, "file.deleted", audit.OutcomeSuccess, nil},
		{"rename", "sftp", nil, "file.renamed", audit.OutcomeSuccess, func(t *testing.T, ev *audit.Event) {
			if ev.TargetPath != "/docs/b.txt" {
				t.Errorf("target %q", ev.TargetPath)
			}
		}},
		{"move", "sftp", func(x *Target) { x.RelTarget = "/other/b.txt" }, "file.moved", audit.OutcomeSuccess, nil},
		{"rename", "sftp", func(x *Target) { x.IsDir = true }, "folder.renamed", audit.OutcomeSuccess, nil},
		{"mkdir", "sftp", func(x *Target) { x.Rel = "/new" }, "folder.created", audit.OutcomeSuccess, nil},
		{"rmdir", "sftp", func(x *Target) { x.Rel = "/new" }, "folder.deleted", audit.OutcomeSuccess, nil},
		{"copy", "sftp", nil, "file.copied", audit.OutcomeSuccess, nil},
		{"ssh-hash", "sftp", nil, "file.previewed", audit.OutcomeSuccess, nil},
		{"ssh-unknown", "sftp", nil, FallbackType, audit.OutcomeUnknown, nil},
		{"upload", "", nil, FallbackType, audit.OutcomeUnknown, nil}, // unknown protocol
	}
	for _, tc := range cases {
		t.Run(tc.golden+"/"+tc.wantType, func(t *testing.T) {
			op := mustHook(t, tc.golden)
			x := tgt(tc.src)
			x.TransferID = "0197a1b2-0000-7000-8000-0000000000aa"
			if tc.mod != nil {
				tc.mod(&x)
			}
			ev, err := BuildEvent(op, x)
			if err != nil {
				t.Fatal(err)
			}
			if ev.EventType != tc.wantType || ev.Outcome != tc.outcome {
				t.Fatalf("got %s/%s, want %s/%s", ev.EventType, ev.Outcome, tc.wantType, tc.outcome)
			}
			if ev.ID == "" || ev.OccurredAt.UnixNano() != op.HookNS/1000*1000 && ev.OccurredAt.Sub(op.TS).Abs() > time.Microsecond {
				t.Errorf("occurred_at %v, op ts %v", ev.OccurredAt, op.TS)
			}
			// The event must satisfy the catalogue contract (required fields, actors, metadata keys).
			ev.Metadata = withDefault(ev.Metadata)
			if err := ev.Prepare(); err != nil {
				t.Fatalf("event invalid: %v", err)
			}
			if tc.check != nil {
				tc.check(t, ev)
			}
		})
	}
}

func withDefault(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func TestNoEventByDesign(t *testing.T) {
	if _, err := BuildEvent(mustHook(t, "ssh-pwd"), Target{Source: "sftp"}); !errors.Is(err, ErrNoEvent) {
		t.Fatalf("pwd: %v", err)
	}
	x := tgt("sftp")
	for _, cmd := range []string{"scp -t /x", "sftpgo-copy a b", "sftpgo-remove a", "cd /x"} {
		op := mustHook(t, "ssh-hash")
		op.SSHCmd = cmd
		if _, err := BuildEvent(op, x); !errors.Is(err, ErrNoEvent) {
			t.Errorf("%q: %v", cmd, err)
		}
	}
}

func TestUnresolvedPathBecomesFallbackNotDropped(t *testing.T) {
	x := tgt("sftp")
	x.Proj = nil
	ev, err := BuildEvent(mustHook(t, "upload"), x)
	if err != nil || ev.EventType != FallbackType || ev.FailureReason != "path_outside_project" {
		t.Fatalf("%v %+v", err, ev)
	}
	if err := ev.Prepare(); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownUserIsAnonymousActor(t *testing.T) {
	x := tgt("sftp")
	x.User = nil
	ev, err := BuildEvent(mustHook(t, "delete"), x)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ActorType != audit.ActorAnonymous || ev.ActorUsername != "alice" || ev.ActorUserID != "" {
		t.Fatalf("%+v", ev)
	}
	if err := ev.Prepare(); err != nil {
		t.Fatal(err)
	}
}

func TestDeniedEvent(t *testing.T) {
	ev := Denied(mustHook(t, "pre-download"), tgt("webdav"), "permission_revoked")
	if ev.EventType != "security.access.denied" || ev.Outcome != audit.OutcomeDenied || ev.ProjectID != projID {
		t.Fatalf("%+v", ev)
	}
	if err := ev.Prepare(); err != nil {
		t.Fatal(err)
	}
}

func TestSourceFor(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		proto string
		plain bool
		enc   *bool
		want  audit.Source
		ok    bool
	}{{"SFTP", false, nil, "sftp", true}, {"SSH", false, nil, "sftp", true}, {"SCP", false, nil, "scp", true}, {"DAV", false, nil, "webdav", true},
		{"FTP", false, nil, "ftps", true}, {"FTP", true, nil, "ftp", true}, {"FTP", true, &yes, "ftps", true}, {"FTP", false, &no, "ftp", true},
		{"HTTP", false, nil, "", false}} {
		got, ok := SourceFor(c.proto, c.plain, c.enc)
		if got != c.want || ok != c.ok {
			t.Errorf("%+v: %q %v", c, got, ok)
		}
	}
}

// Every SFTPGo action we enable maps to catalogue event types (CI rule: no
// operation without an audit event type).
func TestEveryEnabledActionMapsToCatalogueTypes(t *testing.T) {
	enabled := map[string]bool{}
	for _, a := range EnabledActions() {
		enabled[a] = true
		types := ActionTypes[a]
		if len(types) == 0 {
			t.Errorf("action %s has no event type", a)
		}
		for _, ty := range types {
			if _, ok := audit.Lookup(ty); !ok {
				t.Errorf("action %s maps to %s, which is not in the catalogue", a, ty)
			}
		}
	}
	for a := range ActionTypes {
		if !enabled[a] {
			t.Errorf("ActionTypes has %s which is not enabled", a)
		}
	}
	for _, a := range SyncActions() {
		if !enabled[a] || isPreName(a) {
			t.Errorf("sync action %s is not an enabled post-action", a)
		}
	}
	for _, ty := range []string{FallbackType, SessionStarted, SessionEnded} {
		if _, ok := audit.Lookup(ty); !ok {
			t.Errorf("%s missing from catalogue", ty)
		}
	}
}

func isPreName(a string) bool { return strings.HasPrefix(a, "pre-") }

func TestLogLineParsing(t *testing.T) {
	up := `{"level":"info","time":"2026-12-06T20:06:41.830","sender":"Upload","local_addr":"172.20.0.3:8090","remote_addr":"172.20.0.1:60782","elapsed_ms":7,"size_bytes":10,"username":"wd1","file_path":"` + root + `/x.txt","virtual_path":"/P/x.txt","connection_id":"DAV_dcas0kc3re70008lffa0","protocol":"DAV"}`
	op, kind, err := ParseLogLine([]byte(up), "9:100")
	if err != nil || kind != LogOperation || op.Action != ActUpload || op.Size != 10 || op.ElapsedMS != 7 || op.SessionID != "DAV_dcas0kc3re70008lffa0" || op.IP != "172.20.0.1" || op.LogPos != "9:100:1796587601830" {
		t.Fatalf("%v %v %+v", err, kind, op)
	}
	if !op.TS.Equal(time.Date(2026, 12, 6, 20, 6, 41, 830e6, time.UTC)) {
		t.Errorf("ts %v", op.TS)
	}
	// Hook and log of one operation share the base key.
	hk, _ := ParseHook([]byte(`{"action":"upload","username":"wd1","path":"` + root + `/x.txt","file_size":10,"status":1,"protocol":"DAV","ip":"172.20.0.1","session_id":"DAV_dcas0kc3re70008lffa0","timestamp":1796587601823312233}`))
	if hk.BaseKey() != op.BaseKey() {
		t.Error("hook and log base keys differ")
	}
	for _, c := range []struct {
		line string
		kind LogKind
	}{
		{`{"level":"info","time":"2026-12-06T20:05:23.858","sender":"login","ip":"172.20.0.1","username":"bob","method":"password","protocol":"SSH","connection_id":"64f6","encrypted":true}`, LogLogin},
		{`{"level":"debug","time":"2026-12-06T20:05:10.973","sender":"connection_failed","username":"alice"}`, LogIgnore},
		{`{"level":"info","time":"2026-12-06T20:05:10.973","sender":"httpd","message":"x"}`, LogIgnore},
		{`{"level":"info","time":"2026-12-06T20:09:38.725","sender":"Rmdir","username":"alice","file_path":"` + root + `/d","protocol":"SFTP","connection_id":"SFTP_x_1"}`, LogOperation},
	} {
		if _, k, err := ParseLogLine([]byte(c.line), "1:1"); err != nil || k != c.kind {
			t.Errorf("%s: %v %v", c.line[:60], k, err)
		}
	}
	if _, _, err := ParseLogLine([]byte(`not json`), "1:1"); err == nil {
		t.Error("garbage parsed")
	}
}

func TestTransferUUIDIsValidAndStable(t *testing.T) {
	a, b := TransferUUID("k", 1), TransferUUID("k", 1)
	if a != b || a == TransferUUID("k", 2) {
		t.Fatal("not stable")
	}
	if !audit.IsUUIDv7(a) {
		t.Fatalf("%s is not accepted as a UUIDv7", a)
	}
}

// Real payloads and log lines captured from SFTPGo v2.7.6 (SFTP, one session:
// put, get, rename, rm, mkdir). testdata/v2.7.6/*.
func TestRealSFTPGoPayloads(t *testing.T) {
	hooks := map[string]Op{}
	for _, n := range []string{"pre-upload", "upload", "pre-download", "download", "rename", "pre-delete", "delete", "mkdir"} {
		b, err := os.ReadFile("testdata/v2.7.6/hook-" + n + ".json")
		if err != nil {
			t.Fatal(err)
		}
		op, err := ParseHook(b)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		hooks[n] = op
		k, rel, ok := ProjectOf(op.FSPath)
		if !ok || !isUUID(k) || !strings.HasPrefix(rel, "/p1") {
			t.Fatalf("%s: real path %q does not map to a project (%q %q %v)", n, op.FSPath, k, rel, ok)
		}
		x := tgt("sftp")
		x.Rel, x.RelTarget = rel, ""
		if op.FSTarget != "" {
			_, x.RelTarget, _ = ProjectOf(op.FSTarget)
		}
		x.TransferID = "0197a1b2-0000-7000-8000-0000000000aa"
		ev, err := BuildEvent(op, x)
		if n == "pre-delete" {
			if err == nil && ev.EventType != "" {
				// pre-delete is decided by the hook handler, never mapped to an event
				t.Logf("pre-delete maps to %s (unused: the handler only authorises it)", ev.EventType)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if perr := ev.Prepare(); perr != nil {
			t.Fatalf("%s: %s invalid: %v", n, ev.EventType, perr)
		}
	}
	// Each real log line has the same base key as the real hook of that operation.
	f, err := os.Open("testdata/v2.7.6/log-p1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	byAction := map[string]string{"upload": "upload", "download": "download", "rename": "rename", "delete": "delete", "mkdir": "mkdir"}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	matched := 0
	for sc.Scan() {
		op, kind, err := ParseLogLine(sc.Bytes(), "1:1")
		if err != nil {
			t.Fatal(err)
		}
		if kind != LogOperation {
			continue
		}
		h, ok := hooks[byAction[op.Action]]
		if !ok {
			t.Fatalf("no hook for %s", op.Action)
		}
		if h.BaseKey() != op.BaseKey() {
			t.Errorf("%s: real hook and real log line have different base keys (session %q vs %q)", op.Action, h.SessionID, op.SessionID)
		}
		if d := op.TS.Sub(h.TS); d < -PairWindow || d > PairWindow {
			t.Errorf("%s: log is %v after the hook, outside the pairing window", op.Action, d)
		}
		matched++
	}
	if matched != 5 {
		t.Fatalf("matched %d operations, want 5", matched)
	}
}
