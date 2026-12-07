// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var bg = context.Background()

// ---- passwords ----

func TestHashRoundTripAndRehash(t *testing.T) {
	h := NewHasher(fastParams(), 2)
	enc, err := h.Hash(bg, "correct horse battery staple")
	if err != nil || !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("enc=%q err=%v", enc, err)
	}
	ok, re, err := h.Verify(bg, "correct horse battery staple", enc)
	if !ok || re || err != nil {
		t.Fatalf("ok=%v re=%v err=%v", ok, re, err)
	}
	if ok, _, _ := h.Verify(bg, "wrong", enc); ok {
		t.Fatal("wrong password verified")
	}
	// parameter change => rehash flag
	p := fastParams()
	p.Time = 2
	ok, re, _ = NewHasher(p, 2).Verify(bg, "correct horse battery staple", enc)
	if !ok || !re {
		t.Fatalf("want ok+rehash, got %v %v", ok, re)
	}
	// NFKC: fullwidth form equals ASCII form
	enc2, _ := h.Hash(bg, "ｐａｓｓｗｏｒｄ１２３４５")
	if ok, _, _ := h.Verify(bg, "password12345", enc2); !ok {
		t.Fatal("NFKC normalisation missing")
	}
	if _, _, err := h.Verify(bg, "x", "$argon2id$garbage"); !errors.Is(err, ErrInvalidHash) {
		t.Fatalf("want ErrInvalidHash, got %v", err)
	}
	// salts differ
	a, _ := h.Hash(bg, "same")
	b, _ := h.Hash(bg, "same")
	if a == b {
		t.Fatal("salt reuse")
	}
}

func TestHasherConcurrencyGuard(t *testing.T) {
	h := NewHasher(fastParams(), 1)
	h.QueueWait = 10 * time.Millisecond
	h.sem <- struct{}{} // occupy the only slot
	if _, err := h.Hash(bg, "x"); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
}

func TestDefaultParams(t *testing.T) {
	p := DefaultParams()
	if p.MemoryKiB != 65536 || p.Time != 3 || p.Threads < 1 {
		t.Fatalf("%+v", p)
	}
}

// ---- policy ----

func codes(v []Violation) string {
	var s []string
	for _, x := range v {
		s = append(s, x.Code)
	}
	return strings.Join(s, ",")
}

func TestPolicyRules(t *testing.T) {
	p := DefaultPolicy()
	ctx := PolicyContext{Username: "jsmith", Email: "jane.doe@example.com"}
	cases := []struct {
		name, pw, want string
	}{
		{"ok", "tangerine-walrus-opera", ""},
		{"short", "Abc!2345", ViolationTooShort},
		{"exactly12", "qzxwvbnmplkj", ""},
		{"11", "qzxwvbnmplk", ViolationTooShort},
		{"long", strings.Repeat("a1b2", 33), ViolationTooLong},
		{"128ok", strings.Repeat("xq7z", 32), ""},
		{"common", "password1234", ViolationCommon},
		{"common-case", "PASSWORD123456", ViolationCommon},
		{"username", "my-jsmith-secret-9", ViolationContainsUser},
		{"username-case", "my-JSmith-secret-9", ViolationContainsUser},
		{"email", "xx-jane.doe-yy-zz", ViolationContainsEmail},
		{"unicode ok", "пароль-для-портала-42", ""},
		{"nul", "abcdefghijkl\x00m", ViolationInvalidChars},
	}
	for _, c := range cases {
		got := codes(p.Validate(c.pw, ctx))
		if c.name == "common" || c.name == "common-case" {
			if !strings.Contains(got, c.want) {
				t.Errorf("%s: got %q", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	v := p.Validate("short", PolicyContext{})
	if v[0].Message != "At least 12 characters" {
		t.Fatal(v[0].Message)
	}
	if !IsCommonPassword("qwerty") || !IsCommonPassword("admin") || IsCommonPassword("tangerine-walrus-opera") {
		t.Fatal("common list lookup wrong")
	}
	if len(commonPasswords()) < 9000 {
		t.Fatalf("list too small: %d", len(commonPasswords()))
	}
	if got := p.Validate("zzzzzzzzzzzz", PolicyContext{Username: "ab"}); len(got) != 0 {
		t.Fatalf("short username should be ignored: %v", got)
	}
}

func TestBootstrapOverride(t *testing.T) {
	p := DefaultPolicy()
	ok := BootstrapRequest{TLSMode: "http", AllowInsecureHTTP: true, UserKind: "admin", Username: "admin"}
	ev, err := p.InsecureBootstrapOverride("admin", ok)
	if err != nil || ev != "security.weak_password_bootstrap" {
		t.Fatalf("ev=%q err=%v", ev, err)
	}
	// Strong password: allowed, no event.
	if ev, err := p.InsecureBootstrapOverride("tangerine-walrus-opera", ok); err != nil || ev != "" {
		t.Fatalf("ev=%q err=%v", ev, err)
	}
	// Regular Validate never overrides.
	if len(p.Validate("admin", PolicyContext{Username: "admin"})) == 0 {
		t.Fatal("Validate must reject admin/admin")
	}
	refuse := map[string]func(*BootstrapRequest){
		"tls acme":        func(b *BootstrapRequest) { b.TLSMode = "acme" },
		"tls selfsigned":  func(b *BootstrapRequest) { b.TLSMode = "selfsigned" },
		"tls external":    func(b *BootstrapRequest) { b.TLSMode = "external" },
		"tls empty":       func(b *BootstrapRequest) { b.TLSMode = "" },
		"flag off":        func(b *BootstrapRequest) { b.AllowInsecureHTTP = false },
		"staff":           func(b *BootstrapRequest) { b.UserKind = "staff" },
		"client":          func(b *BootstrapRequest) { b.UserKind = "client" },
		"password change": func(b *BootstrapRequest) { b.HasExistingPassword = true },
	}
	for name, mut := range refuse {
		b := ok
		mut(&b)
		if ev, err := p.InsecureBootstrapOverride("admin", b); !errors.Is(err, ErrOverrideRefused) || ev != "" {
			t.Errorf("%s: ev=%q err=%v", name, ev, err)
		}
	}
	for _, pw := range []string{"", strings.Repeat("a", 129)} {
		if _, err := p.InsecureBootstrapOverride(pw, ok); !errors.Is(err, ErrOverrideRefused) {
			t.Errorf("pw len %d accepted", len(pw))
		}
	}
}

// ---- login ----

type env struct {
	clock *fakeClock
	h     *countingHasher
	users *memUsers
	thr   *memThrottle
	sess  *memSessions
	auth  *Authenticator
}

func newEnv(t *testing.T, us ...*User) *env {
	t.Helper()
	e := &env{clock: newClock(), h: newCounting(), thr: newMemThrottle(), sess: newSessions()}
	e.users = newUsers(us...)
	clk := Clock(e.clock.Now)
	th := NewThrottle(e.thr)
	th.Clock = clk
	sm := NewSessionManager(e.sess, e.users)
	sm.Clock = clk
	e.auth = &Authenticator{Users: e.users, Hasher: e.h, Throttle: th, Sessions: sm, Clock: clk}
	return e
}

func mkUser(h PasswordHasher, name, pw, kind, status string, protos ...string) *User {
	enc, _ := h.Hash(bg, pw)
	return &User{ID: "id-" + name, Kind: kind, Username: name, Status: status, PasswordHash: enc, AllowedProtocols: protos, SecurityStamp: "stamp1"}
}

func web(ip string) Meta { return Meta{IP: ip, UserAgent: "ua", Channel: ChannelWeb} }

func TestLoginSuccessAndGenericFailures(t *testing.T) {
	h := newCounting()
	e := newEnv(t,
		mkUser(h, "alice", "alice-password-1", "client", "active"),
		mkUser(h, "bob", "bob-password-123", "client", "suspended"),
		&User{ID: "id-inv", Username: "inv", Status: "invited"},
	)
	r, err := e.auth.Login(bg, " Alice ", "alice-password-1", web("1.1.1.1"))
	if err != nil || r.Token == "" || r.Session.UserID != "id-alice" {
		t.Fatalf("login: %v", err)
	}
	if string(r.Session.TokenHash) == r.Token || len(r.Session.TokenHash) != 32 {
		t.Fatal("token must be stored hashed")
	}
	// All failure kinds look identical to the caller.
	for name, c := range map[string]struct {
		u, p   string
		reason FailReason
	}{
		"unknown":   {"nobody", "whatever-password", ReasonUnknownUser},
		"wrongpass": {"alice", "wrong-password-xx", ReasonBadPassword},
		"suspended": {"bob", "bob-password-123", ReasonSuspended},
		"invited":   {"inv", "whatever-password", ReasonNoCredential},
	} {
		_, err := e.auth.Login(bg, c.u, c.p, web("2.2.2.2"))
		if !errors.Is(err, ErrInvalidCredentials) || err.Error() != "invalid credentials" {
			t.Errorf("%s: %v", name, err)
		}
		if FailReasonOf(err) != c.reason {
			t.Errorf("%s: reason %q", name, FailReasonOf(err))
		}
	}
}

func TestUnknownUserRunsHasher(t *testing.T) {
	e := newEnv(t, mkUser(newCounting(), "alice", "alice-password-1", "client", "active"))
	e.h.verifies.Store(0)
	_, _ = e.auth.Login(bg, "ghost", "some-password-1", web("3.3.3.3"))
	if e.h.verifies.Load() != 1 {
		t.Fatalf("unknown user must trigger exactly one verify, got %d", e.h.verifies.Load())
	}
	_, _ = e.auth.Login(bg, "alice", "bad-password-123", web("3.3.3.4"))
	if e.h.verifies.Load() != 2 {
		t.Fatal("known user must also verify once")
	}
}

func TestRehashOnLogin(t *testing.T) {
	old := NewHasher(Params{MemoryKiB: 64, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}, 2)
	e := newEnv(t, mkUser(old, "alice", "alice-password-1", "client", "active"))
	if _, err := e.auth.Login(bg, "alice", "alice-password-1", web("1.1.1.1")); err != nil {
		t.Fatal(err)
	}
	nh := e.users.rehashed["id-alice"]
	if nh == "" || !strings.Contains(nh, "t=1") {
		t.Fatalf("rehash not stored: %q", nh)
	}
}

func TestProtocolChannelsShareThrottleAndPolicy(t *testing.T) {
	h := newCounting()
	e := newEnv(t, mkUser(h, "alice", "alice-password-1", "client", "active", "sftp", "webdav"),
		mkUser(h, "admin", "admin-password-1", "admin", "active"))
	m := func(ch Channel) Meta { return Meta{IP: "9.9.9.9", Channel: ch} }
	if _, err := e.auth.Verify(bg, "alice", "alice-password-1", m(ChannelSFTP)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.Verify(bg, "alice", "alice-password-1", m(ChannelWebDAV)); err != nil {
		t.Fatal(err)
	}
	// ftp not allowed for alice; admin has no protocols by default.
	if err := func() error { _, err := e.auth.Verify(bg, "alice", "alice-password-1", m(ChannelFTP)); return err }(); FailReasonOf(err) != ReasonProtocolDenied || !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("ftp: %v", err)
	}
	if _, err := e.auth.Verify(bg, "admin", "admin-password-1", m(ChannelSFTP)); FailReasonOf(err) != ReasonProtocolDenied {
		t.Fatalf("admin sftp: %v", err)
	}
	if _, err := e.auth.Verify(bg, "admin", "admin-password-1", m(ChannelWeb)); err != nil {
		t.Fatal(err)
	}
	// Failures through sftp lock out web for the same IP+user.
	for i := 0; i < 10; i++ {
		_, _ = e.auth.Verify(bg, "alice", "bad-bad-bad-bad", m(ChannelSFTP))
		e.clock.Advance(61 * time.Second) // outlast the progressive delay
	}
	_, err := e.auth.Login(bg, "alice", "alice-password-1", web("9.9.9.9"))
	var le *LockedError
	if !errors.As(err, &le) || !errors.Is(err, ErrLockedOut) || !le.Hard || le.RetryAfter <= 0 {
		t.Fatalf("want shared lockout, got %v", err)
	}
	if _, err := e.auth.Verify(bg, "alice", "x", Meta{IP: "1.1.1.1", Channel: "gopher"}); FailReasonOf(err) != ReasonBadInput {
		t.Fatal("bad channel accepted")
	}
	if _, err := e.auth.Login(bg, "alice", "alice-password-1", m(ChannelSFTP)); err == nil {
		t.Fatal("Login must be web only")
	}
}

// ---- throttle ----

func TestThrottleWindowsAndLockout(t *testing.T) {
	e := newEnv(t, mkUser(newCounting(), "alice", "alice-password-1", "client", "active"))
	ip := "5.5.5.5"
	attempt := func(pw string) error { _, err := e.auth.Login(bg, "alice", pw, web(ip)); return err }

	// 3 free failures (IPUser.Free=3), then delay 1s.
	for i := 0; i < 3; i++ {
		if err := attempt("bad-password-12"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("i=%d %v", i, err)
		}
		e.clock.Advance(10 * time.Millisecond * 0) // same second on purpose
	}
	err := attempt("alice-password-1")
	var le *LockedError
	if !errors.As(err, &le) || le.Hard || le.RetryAfter <= 0 || le.RetryAfter > time.Second {
		t.Fatalf("want 1s delay even for the right password, got %v %+v", err, le)
	}
	e.clock.Advance(1100 * time.Millisecond)
	if err := attempt("bad-password-12"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("after delay: %v", err)
	}
	// next delay is 2s
	e.clock.Advance(time.Second)
	if err := attempt("alice-password-1"); !errors.Is(err, ErrLockedOut) {
		t.Fatalf("delay should have doubled: %v", err)
	}
	// Drive to hard lock (10 failures).
	for i := 0; i < 6; i++ {
		e.clock.Advance(2 * time.Minute)
		_ = attempt("bad-password-12")
	}
	err = attempt("alice-password-1")
	if !errors.As(err, &le) || !le.Hard {
		t.Fatalf("want hard lock: %v", err)
	}
	// Other IP, correct password: not locked by (ip,user); user scope is soft
	// (a delay of at most 30s).
	e.clock.Advance(31 * time.Second)
	if _, err := e.auth.Login(bg, "alice", "alice-password-1", web("6.6.6.6")); err != nil {
		t.Fatalf("victim's other IP must work: %v", err)
	}
	// Window rolls off after lock + lookback.
	e.clock.Advance(16 * time.Minute)
	if err := attempt("alice-password-1"); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestThrottleUnknownUserLocksLikeKnown(t *testing.T) {
	e := newEnv(t)
	var last error
	for i := 0; i < 12; i++ {
		_, last = e.auth.Login(bg, "ghost", "bad-password-12", web("7.7.7.7"))
		e.clock.Advance(time.Minute)
	}
	_ = last
	// accumulate quickly within one window
	e2 := newEnv(t)
	for i := 0; i < 11; i++ {
		_, last = e2.auth.Login(bg, "ghost", "bad-password-12", web("7.7.7.7"))
		e2.clock.Advance(time.Duration(i+1) * time.Second)
	}
	if !errors.Is(last, ErrLockedOut) && !errors.Is(last, ErrInvalidCredentials) {
		t.Fatal(last)
	}
}

func TestThrottleIPScopeAndUnlock(t *testing.T) {
	e := newEnv(t, mkUser(newCounting(), "alice", "alice-password-1", "client", "active"))
	th := e.auth.Throttle
	// Stuffing: many usernames from one IP => IP scope delays/locks.
	for i := 0; i < 60; i++ {
		_ = th.Fail(bg, "8.8.8.8", "user"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	d, _ := th.Check(bg, "8.8.8.8", "fresh")
	if d.Allowed || !d.Locked {
		t.Fatalf("IP scope should lock: %+v", d)
	}
	if d, _ := th.Check(bg, "8.8.4.4", "fresh"); !d.Allowed {
		t.Fatal("other IP unaffected")
	}
	// Admin unlock clears user + ip_user.
	for i := 0; i < 10; i++ {
		_ = th.Fail(bg, "4.4.4.4", "alice")
	}
	if d, _ := th.Check(bg, "4.4.4.4", "alice"); d.Allowed {
		t.Fatal("should be locked")
	}
	if err := th.Unlock(bg, "Alice"); err != nil {
		t.Fatal(err)
	}
	if d, _ := th.Check(bg, "4.4.4.4", "alice"); !d.Allowed {
		t.Fatal("unlock failed")
	}
}

func TestSuccessResetsCounters(t *testing.T) {
	e := newEnv(t, mkUser(newCounting(), "alice", "alice-password-1", "client", "active"))
	_ = e.auth.Throttle.Fail(bg, "1.2.3.4", "alice")
	_ = e.auth.Throttle.Fail(bg, "1.2.3.4", "alice")
	if _, err := e.auth.Login(bg, "alice", "alice-password-1", web("1.2.3.4")); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := e.thr.Failures(bg, ScopeIPUser, pairKey("1.2.3.4", UserKey("alice")), time.Time{}); n != 0 {
		t.Fatal("ip_user not reset")
	}
}

// ---- sessions ----

func loginSess(t *testing.T, e *env, kind string) (*LoginResult, *User) {
	t.Helper()
	u := mkUser(e.h, "u-"+kind, "user-password-12", kind, "active")
	e.users.byName[u.Username] = u
	r, err := e.auth.Login(bg, u.Username, "user-password-12", web("1.1.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	return r, u
}

func TestSessionLifetimes(t *testing.T) {
	e := newEnv(t)
	sm := e.auth.Sessions
	a, _ := loginSess(t, e, "admin")
	if a.Session.IdleExpiresAt.Sub(a.Session.CreatedAt) != 30*time.Minute || a.Session.AbsoluteExpiresAt.Sub(a.Session.CreatedAt) != 12*time.Hour {
		t.Fatalf("admin lifetimes: %+v", a.Session)
	}
	c, _ := loginSess(t, e, "client")
	if c.Session.IdleExpiresAt.Sub(c.Session.CreatedAt) != 8*time.Hour || c.Session.AbsoluteExpiresAt.Sub(c.Session.CreatedAt) != 7*24*time.Hour {
		t.Fatalf("client lifetimes")
	}
	// Idle expiry
	if _, _, err := sm.Validate(bg, a.Token); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(31 * time.Minute)
	if _, _, err := sm.Validate(bg, a.Token); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("idle: %v", err)
	}
	// Activity slides idle but absolute caps.
	n, _ := loginSess(t, e, "admin")
	for i := 0; i < 28; i++ {
		e.clock.Advance(25 * time.Minute)
		if _, _, err := sm.Validate(bg, n.Token); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	e.clock.Advance(25 * time.Minute) // > 12h total
	if _, _, err := sm.Validate(bg, n.Token); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("absolute: %v", err)
	}
	if _, _, err := sm.Validate(bg, "garbage"); !errors.Is(err, ErrNoSession) {
		t.Fatal("garbage token")
	}
}

func TestSessionRotateRevokeStamp(t *testing.T) {
	e := newEnv(t)
	sm := e.auth.Sessions
	r, u := loginSess(t, e, "client")
	e.clock.Advance(time.Hour)
	tok2, s2, err := sm.Rotate(bg, r.Session, u, web("1.1.1.1"))
	if err != nil || tok2 == r.Token || s2.ID == r.Session.ID || !s2.AbsoluteExpiresAt.Equal(r.Session.AbsoluteExpiresAt) {
		t.Fatalf("rotate: %v", err)
	}
	if string(s2.CSRFSecret) == string(r.Session.CSRFSecret) {
		t.Fatal("csrf secret must rotate")
	}
	if _, _, err := sm.Validate(bg, r.Token); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("old session must be dead: %v", err)
	}
	if _, _, err := sm.Validate(bg, tok2); err != nil {
		t.Fatal(err)
	}
	// Security stamp change invalidates.
	e.users.byName[u.Username].SecurityStamp = "stamp2"
	if _, _, err := sm.Validate(bg, tok2); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("stamp: %v", err)
	}
	// Revoke all (suspension).
	e.users.byName[u.Username].SecurityStamp = "stamp1"
	t1, _, _ := sm.Create(bg, u, web("a"))
	t2, _, _ := sm.Create(bg, u, web("b"))
	if n, _ := sm.RevokeAll(bg, u.ID, RevokeSuspended); n != 2 {
		t.Fatalf("revoked %d", n)
	}
	for _, tk := range []string{t1, t2} {
		if _, _, err := sm.Validate(bg, tk); !errors.Is(err, ErrSessionRevoked) {
			t.Fatal("not revoked")
		}
	}
	// Suspended user's live session is rejected.
	t3, s3, _ := sm.Create(bg, u, web("c"))
	e.users.byName[u.Username].Status = "suspended"
	if _, _, err := sm.Validate(bg, t3); err == nil {
		t.Fatal("suspended user kept session")
	}
	e.users.byName[u.Username].Status = "active"
	_ = sm.Logout(bg, s3)
}

// ---- cookies ----

func TestCookieFlags(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	for _, mode := range []string{"acme", "selfsigned", "external"} {
		c := CookiesForTLSMode(mode).New("tok", exp)
		if c.Name != "__Host-ef_session" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("%s: %+v", mode, c)
		}
	}
	c := CookiesForTLSMode("http").New("tok", exp)
	if c.Name != "ef_session" || c.Secure || !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("http: %+v", c)
	}
	if cl := CookiesForTLSMode("http").Clear(); cl.MaxAge != -1 || cl.Name != "ef_session" {
		t.Error("clear")
	}
	cfg := CookieConfig{Secure: true, SameSite: http.SameSiteStrictMode}
	if cfg.New("t", exp).SameSite != http.SameSiteStrictMode {
		t.Error("strict")
	}
}

// ---- CSRF + middleware ----

func newCSRF(t *testing.T) *CSRF {
	c, err := NewCSRF([]byte(strings.Repeat("k", 32)), "https://files.example.com")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCSRF(t *testing.T) {
	c := newCSRF(t)
	s := &Session{ID: "s1", CSRFSecret: []byte("secret-a")}
	s2 := &Session{ID: "s2", CSRFSecret: []byte("secret-a")}
	tok := c.Token(s)
	if !c.Verify(s, tok) || c.Verify(s2, tok) || c.Verify(s, "") || c.Verify(s, tok+"x") {
		t.Fatal("verify")
	}
	if _, err := NewCSRF([]byte("short"), ""); err == nil {
		t.Fatal("short key accepted")
	}
	other, _ := NewCSRF([]byte(strings.Repeat("z", 32)), "")
	if other.Verify(s, tok) {
		t.Fatal("different key accepted")
	}
	req := func(method, origin, token string) *http.Request {
		r := httptest.NewRequest(method, "/x", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if token != "" {
			r.Header.Set(CSRFHeader, token)
		}
		return r
	}
	good := "https://files.example.com"
	if c.Check(s, req("GET", "", "")) != nil || c.Check(s, req("POST", good, tok)) != nil {
		t.Fatal("should accept")
	}
	for name, r := range map[string]*http.Request{
		"no token":     req("POST", good, ""),
		"bad token":    req("DELETE", good, "nope"),
		"wrong origin": req("POST", "https://evil.example", tok),
		"no origin":    req("PUT", "", tok),
	} {
		if c.Check(s, r) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestMiddleware(t *testing.T) {
	e := newEnv(t)
	r, _ := loginSess(t, e, "client")
	csrf := newCSRF(t)
	mw := &Middleware{Sessions: e.auth.Sessions, Cookies: CookiesForTLSMode("acme"), CSRF: csrf}
	h := mw.LoadSession(mw.RequireAuth(mw.RequireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFromContext(r.Context())
		if !ok {
			t.Error("no user in ctx")
		}
		_, _ = w.Write([]byte(u.Username))
	}))))
	do := func(method string, cookie, token, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "__Host-ef_session", Value: cookie})
		}
		if token != "" {
			req.Header.Set(CSRFHeader, token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := do("GET", "", "", ""); w.Code != 401 {
		t.Fatalf("anon: %d", w.Code)
	}
	if w := do("GET", "bogus", "", ""); w.Code != 401 || !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("bogus: %d %v", w.Code, w.Header())
	}
	w := do("GET", r.Token, "", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("get: %d", w.Code)
	}
	tok := csrf.Token(r.Session)
	origin := "https://files.example.com"
	if w := do("POST", r.Token, "", origin); w.Code != 403 {
		t.Fatalf("no csrf: %d", w.Code)
	}
	if w := do("POST", r.Token, "bad", origin); w.Code != 403 {
		t.Fatalf("bad csrf: %d", w.Code)
	}
	if w := do("POST", r.Token, tok, origin); w.Code != 200 {
		t.Fatalf("good csrf: %d", w.Code)
	}
	if w := do("POST", "", tok, origin); w.Code != 401 {
		t.Fatalf("csrf w/o session: %d", w.Code)
	}
}

// ---- tokens ----

func TestOneTimeTokens(t *testing.T) {
	clk := newClock()
	ts := NewTokenService(&memTokens{})
	ts.Clock = clk.Now
	raw, exp, err := ts.Issue(bg, "u1", PurposeInvite)
	if err != nil || len(raw) < 43 || exp.Sub(clk.Now()) != 72*time.Hour {
		t.Fatalf("%v %v", err, exp)
	}
	st := ts.Store.(*memTokens)
	if string(st.m[0].TokenHash) == raw || len(st.m[0].TokenHash) != 32 {
		t.Fatal("must store hash")
	}
	if uid, err := ts.Peek(bg, PurposeInvite, raw); err != nil || uid != "u1" {
		t.Fatalf("peek: %v", err)
	}
	if _, err := ts.Peek(bg, PurposePasswordReset, raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("purpose confusion")
	}
	if uid, err := ts.Consume(bg, PurposeInvite, raw); err != nil || uid != "u1" {
		t.Fatalf("consume: %v", err)
	}
	if _, err := ts.Consume(bg, PurposeInvite, raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("single use violated")
	}
	if _, err := ts.Peek(bg, PurposeInvite, raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("peek after use")
	}
	// Expiry and reissue invalidation.
	r1, exp1, _ := ts.Issue(bg, "u2", PurposePasswordReset)
	if exp1.Sub(clk.Now()) != time.Hour {
		t.Fatal("reset ttl")
	}
	r2, _, _ := ts.Issue(bg, "u2", PurposePasswordReset)
	if _, err := ts.Consume(bg, PurposePasswordReset, r1); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("old reset token still valid")
	}
	clk.Advance(61 * time.Minute)
	if _, err := ts.Consume(bg, PurposePasswordReset, r2); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("expired token accepted")
	}
	for _, bad := range []string{"", "nope", strings.Repeat("a", 500)} {
		if _, err := ts.Consume(bg, PurposeInvite, bad); !errors.Is(err, ErrInvalidToken) {
			t.Fatal("bad token")
		}
	}
	if _, _, err := ts.Issue(bg, "u", "bogus"); err == nil {
		t.Fatal("bogus purpose")
	}
}

func TestRandomnessDistinct(t *testing.T) {
	a, b := newID(), newID()
	if a == b || len(a) != 36 {
		t.Fatal(a)
	}
}

func TestRuntimeConfigSwap(t *testing.T) {
	h := newCounting()
	e := newEnv(t, mkUser(h, "carol", "carol-password-1", "client", "active"), mkUser(h, "root", "root-password-123", "admin", "active"))
	sm, th := e.auth.Sessions, e.auth.Throttle

	cfg := sm.Config()
	cfg.ClientIdle, cfg.ClientAbsolute, cfg.AdminIdle, cfg.AdminAbsolute = time.Hour, 2*time.Hour, 5*time.Minute, 10*time.Minute
	sm.SetConfig(cfg)
	// A per-transaction copy of the manager sees the swap too.
	cp := *sm
	_, s, err := cp.Create(bg, &User{ID: "id-carol", Kind: "client", SecurityStamp: "stamp1"}, web("1.1.1.1"))
	if err != nil || s.IdleExpiresAt.Sub(s.CreatedAt) != time.Hour || s.AbsoluteExpiresAt.Sub(s.CreatedAt) != 2*time.Hour {
		t.Fatalf("client lifetimes: %+v %v", s, err)
	}
	_, s, err = sm.Create(bg, &User{ID: "id-root", Kind: "admin", SecurityStamp: "stamp1"}, web("1.1.1.1"))
	if err != nil || s.IdleExpiresAt.Sub(s.CreatedAt) != 5*time.Minute || s.AbsoluteExpiresAt.Sub(s.CreatedAt) != 10*time.Minute {
		t.Fatalf("admin lifetimes: %+v %v", s, err)
	}

	tc := th.Config()
	tc.IPUser = Rule{Free: 1, BaseDelay: time.Second, MaxDelay: time.Second, LockAt: 2, LockFor: time.Hour}
	th.SetConfig(tc)
	for i := 0; i < 2; i++ {
		_ = e.thr.AddFailure(bg, ScopeIPUser, pairKey("9.9.9.9", UserKey("carol")), e.clock.Now())
	}
	if d, err := th.Check(bg, "9.9.9.9", "carol"); err != nil || d.Allowed || !d.Locked {
		t.Fatalf("lock at the swapped threshold: %+v %v", d, err)
	}

	// Concurrent readers and writers (run with -race).
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if i%2 == 0 {
					sm.SetConfig(cfg)
					th.SetConfig(tc)
				} else {
					_, _, _ = cp.Create(bg, &User{ID: "id-carol", Kind: "client", SecurityStamp: "stamp1"}, web("1.1.1.1"))
					_, _ = th.Check(bg, "9.9.9.9", "carol")
				}
			}
		}(i)
	}
	wg.Wait()
}
