package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

const (
	uid   = "0198c5a0-0000-7000-8000-000000000001"
	pwOK  = "correct horse battery"
	stamp = "0198c5a0-0000-7000-8000-0000000000aa"
)

type fakeVerifier struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeVerifier) Verify(_ context.Context, name, pw string, m authn.Meta) (*authn.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if name != "alice" || pw != pwOK {
		return nil, &authn.LoginError{Reason: authn.ReasonBadPassword}
	}
	return &authn.User{ID: uid, Username: "alice", SecurityStamp: stamp}, nil
}

type fakeAccounts struct {
	acct *provision.Account
	gs   provision.ProtocolSettings
}

func (f *fakeAccounts) ByUserID(context.Context, string) (*provision.Account, error) {
	cp := *f.acct
	return &cp, nil
}
func (f *fakeAccounts) Protocols(context.Context) (provision.ProtocolSettings, error) {
	return f.gs, nil
}

type fakeTx struct{ pgx.Tx }

func (fakeTx) Commit(context.Context) error   { return nil }
func (fakeTx) Rollback(context.Context) error { return nil }

type fakeDB struct{}

func (fakeDB) Begin(context.Context) (pgx.Tx, error) { return fakeTx{}, nil }

type fakeAudit struct {
	mu     sync.Mutex
	events []*audit.Event
	err    error
}

func (f *fakeAudit) Write(_ context.Context, _ pgx.Tx, ev *audit.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	// Run the real validation so catalogue mistakes fail the test.
	cp := *ev
	if err := cp.Prepare(); err != nil {
		return err
	}
	f.events = append(f.events, ev)
	return nil
}

type ks bool

func (k ks) Allow() bool { return bool(k) }

type env struct {
	h  http.Handler
	v  *fakeVerifier
	a  *fakeAccounts
	au *fakeAudit
	c  *CredCache
}

func newEnv(k KillSwitch) *env {
	e := &env{v: &fakeVerifier{}, au: &fakeAudit{}, c: NewCredCache(time.Minute)}
	e.a = &fakeAccounts{
		gs: provision.ProtocolSettings{SFTP: true, FTPS: true, WebDAV: true},
		acct: &provision.Account{UserID: uid, Username: "alice", Kind: "client", RawStatus: "active", SecurityStamp: stamp,
			Input: userdef.Input{UserID: uid, Username: "alice", Status: userdef.StatusActive,
				Protocols: []userdef.Protocol{userdef.ProtoSFTP, userdef.ProtoWebDAV}}},
	}
	e.h = New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Verifier: e.v, Accounts: e.a,
		Audit: e.au, DB: fakeDB{}, KillSwitch: k, Cache: e.c})
	return e
}

func (e *env) login(user, pw, proto string) (int, string) {
	b, _ := json.Marshal(map[string]string{"username": user, "password": pw, "protocol": proto, "ip": "203.0.113.9"})
	req := httptest.NewRequest("POST", "/internal/sftpgo/auth", strings.NewReader(string(b)))
	req.Header.Set(SecretHeader, "s")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestAuthSuccessAndContract(t *testing.T) {
	e := newEnv(nil)
	code, body := e.login("alice", pwOK, "SSH")
	if code != 200 {
		t.Fatalf("code %d body %s", code, body)
	}
	var u struct {
		Username string `json:"username"`
		Filters  struct {
			Cache int `json:"external_auth_cache_time"`
		} `json:"filters"`
	}
	if err := json.Unmarshal([]byte(body), &u); err != nil || u.Username != "alice" || u.Filters.Cache != 300 {
		t.Fatalf("bad body %s (%v)", body, err)
	}
	if len(e.au.events) != 1 || e.au.events[0].EventType != "auth.login.succeeded" || e.au.events[0].Source != "sftp" {
		t.Fatalf("audit: %+v", e.au.events)
	}
}

func TestAuthDenials(t *testing.T) {
	cases := map[string]func(*env) (string, string, string){
		"wrong password": func(*env) (string, string, string) { return "alice", "nope", "SSH" },
		"unknown user":   func(*env) (string, string, string) { return "bob", pwOK, "SSH" },
		"empty password": func(*env) (string, string, string) { return "alice", "", "SSH" },
		"http protocol":  func(*env) (string, string, string) { return "alice", pwOK, "HTTP" },
		"ftp not allowed": func(*env) (string, string, string) {
			return "alice", pwOK, "FTP"
		},
		"client protocol cut": func(e *env) (string, string, string) {
			e.a.acct.Input.Protocols = []userdef.Protocol{userdef.ProtoWebDAV}
			return "alice", pwOK, "SSH"
		},
		"suspended": func(e *env) (string, string, string) {
			e.a.acct.Input.Status = userdef.StatusSuspended
			return "alice", pwOK, "SSH"
		},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(nil)
			u, p, pr := f(e)
			code, body := e.login(u, p, pr)
			if code == 200 || strings.Contains(body, "alice") {
				t.Fatalf("not denied: %d %s", code, body)
			}
			if !strings.Contains(body, `"username":""`) {
				t.Fatalf("denial must carry an empty user, got %q", body)
			}
			for _, ev := range e.au.events {
				if ev.EventType == "auth.login.succeeded" {
					t.Fatal("success audited on denial")
				}
			}
		})
	}
}

func TestEmptyBodyNeverLogsIn(t *testing.T) {
	e := newEnv(nil)
	for _, b := range []string{"", "{}", "not json", `{"username":"alice"}`, `{"username":"alice","password":"x","public_key":"ssh-rsa AAA"}`} {
		req := httptest.NewRequest("POST", "/internal/sftpgo/auth", strings.NewReader(b))
		req.Header.Set(SecretHeader, "s")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code == 200 {
			t.Errorf("body %q answered 200", b)
		}
	}
}

func TestKillSwitchAndAuditFailClosed(t *testing.T) {
	e := newEnv(ks(false))
	if code, _ := e.login("alice", pwOK, "SSH"); code == 200 {
		t.Fatal("kill switch ignored")
	}
	if e.v.calls != 0 {
		t.Fatal("verifier ran under kill switch")
	}
	e = newEnv(ks(true))
	e.au.err = errors.New("audit down")
	if code, _ := e.login("alice", pwOK, "SSH"); code == 200 {
		t.Fatal("login allowed with failing audit")
	}
}

func TestVerifierErrorDenies(t *testing.T) {
	e := newEnv(nil)
	e.v.err = &authn.LockedError{RetryAfter: time.Minute}
	if code, _ := e.login("alice", pwOK, "SSH"); code == 200 {
		t.Fatal("throttled login allowed")
	}
	if len(e.au.events) != 1 || e.au.events[0].Outcome != audit.OutcomeDenied {
		t.Fatalf("audit: %+v", e.au.events)
	}
	e.v.err = errors.New("db down")
	if code, _ := e.login("alice", pwOK, "SSH"); code == 200 {
		t.Fatal("verifier error allowed")
	}
}

func TestCredentialCache(t *testing.T) {
	e := newEnv(nil)
	for i := 0; i < 3; i++ {
		if code, _ := e.login("alice", pwOK, "SSH"); code != 200 {
			t.Fatal("login", code)
		}
	}
	if e.v.calls != 1 {
		t.Fatalf("verifier calls %d, want 1", e.v.calls)
	}
	// A wrong password never hits the cache.
	if code, _ := e.login("alice", "other", "SSH"); code == 200 {
		t.Fatal("wrong password accepted")
	}
	// Invalidation forces a re-verify.
	e.c.InvalidateUser(uid)
	e.login("alice", pwOK, "SSH")
	if e.v.calls != 3 { // 1 initial + 1 wrong password + 1 after invalidation
		t.Fatalf("verifier calls %d, want 3", e.v.calls)
	}
	// Cache hit still re-checks status and stamp.
	e.a.acct.Input.Status = userdef.StatusSuspended
	e.a.acct.RawStatus = "suspended"
	before := e.v.calls
	if code, _ := e.login("alice", pwOK, "SSH"); code == 200 {
		t.Fatal("suspended user logged in from cache")
	}
	_ = before
	e.a.acct.Input.Status, e.a.acct.RawStatus = userdef.StatusActive, "active"
	e.login("alice", pwOK, "SSH") // repopulate
	e.a.acct.SecurityStamp = "0198c5a0-0000-7000-8000-0000000000bb"
	calls := e.v.calls
	e.login("alice", pwOK, "SSH")
	if e.v.calls != calls+1 {
		t.Fatal("stamp change did not force re-verify")
	}
}

func TestCredCacheExpiry(t *testing.T) {
	c := NewCredCache(time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.Put("Alice", "pw", "u1", "s")
	if _, _, ok := c.Get("alice", "pw"); !ok {
		t.Fatal("miss")
	}
	now = now.Add(61 * time.Second)
	if _, _, ok := c.Get("alice", "pw"); ok {
		t.Fatal("expired entry served")
	}
}

func TestChannelMapping(t *testing.T) {
	off := provision.ProtocolSettings{}
	if ch, _ := channelFor("FTP", off); ch != authn.ChannelFTPS {
		t.Fatalf("plain FTP off must map FTP to ftps, got %s", ch)
	}
	if ch, _ := channelFor("FTP", provision.ProtocolSettings{FTP: true}); ch != authn.ChannelFTP {
		t.Fatal("ftp on")
	}
	if _, ok := channelFor("HTTP", off); ok {
		t.Fatal("HTTP must not map")
	}
}
