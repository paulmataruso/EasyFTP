// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// Throttle scopes, matching app.auth_throttle.scope.
const (
	ScopeIP     = "ip"
	ScopeUser   = "user"
	ScopeIPUser = "ip_user"
)

// ThrottleStore persists failure counters (app.auth_throttle). One row per
// (scope, key, window_start); window_start is the failure time truncated to
// one second, so the latest window_start is the last failure time.
type ThrottleStore interface {
	// AddFailure increments failures for (scope,key,windowStart), creating the row.
	AddFailure(ctx context.Context, scope, key string, windowStart time.Time) error
	// Failures returns the total failures with window_start >= since and the
	// latest such window_start (zero if none).
	Failures(ctx context.Context, scope, key string, since time.Time) (count int, last time.Time, err error)
	// Reset deletes all rows for (scope, key).
	Reset(ctx context.Context, scope, key string) error
	// ResetUser deletes the 'user' row for userKey and every 'ip_user' row
	// whose key ends with "|"+userKey (admin unlock, password reset).
	ResetUser(ctx context.Context, userKey string) error
	// Prune deletes rows older than before (housekeeping).
	Prune(ctx context.Context, before time.Time) error
}

// Rule is the progressive-delay-then-lock rule for one scope. With n
// failures inside Lookback: n < Free allows the attempt; Free <= n < LockAt
// imposes a delay of min(BaseDelay<<(n-Free), MaxDelay) after the last
// failure; n >= LockAt locks for LockFor after the last failure.
type Rule struct {
	Free      int
	BaseDelay time.Duration
	MaxDelay  time.Duration
	LockAt    int
	LockFor   time.Duration
}

// ThrottleConfig holds the per-scope rules. Starting values per security.md
// §4.9/T7: the per-username scope is soft (long free allowance, short capped
// delays, lock only at a very high count) so an attacker cannot easily lock a
// victim out; the (ip,user) pair is the strict one, so the legitimate IP of a
// victim remains usable; the IP scope stops stuffing across usernames.
type ThrottleConfig struct {
	Lookback time.Duration
	IP       Rule
	User     Rule
	IPUser   Rule
}

// DefaultThrottleConfig returns the starting values.
func DefaultThrottleConfig() ThrottleConfig {
	return ThrottleConfig{
		Lookback: 15 * time.Minute,
		IPUser:   Rule{Free: 3, BaseDelay: time.Second, MaxDelay: 60 * time.Second, LockAt: 10, LockFor: 15 * time.Minute},
		User:     Rule{Free: 10, BaseDelay: time.Second, MaxDelay: 30 * time.Second, LockAt: 50, LockFor: 15 * time.Minute},
		IP:       Rule{Free: 20, BaseDelay: time.Second, MaxDelay: 60 * time.Second, LockAt: 60, LockFor: 15 * time.Minute},
	}
}

// Throttle is the single throttle shared by web login and the protocol hook.
type Throttle struct {
	Store ThrottleStore
	// Cfg is the initial configuration. After construction change it only
	// through SetConfig, which is safe while requests are served.
	Cfg   ThrottleConfig
	Clock Clock
	live  *liveThrottleCfg
}

type liveThrottleCfg struct {
	mu  sync.RWMutex
	set bool
	cfg ThrottleConfig
}

// SetConfig replaces the rules; it is safe for concurrent use with Check.
func (t *Throttle) SetConfig(c ThrottleConfig) {
	if t.live == nil {
		t.live = &liveThrottleCfg{}
	}
	t.live.mu.Lock()
	t.live.cfg, t.live.set = c, true
	t.live.mu.Unlock()
}

// Config returns the rules in force.
func (t *Throttle) Config() ThrottleConfig {
	if t.live == nil {
		return t.Cfg
	}
	t.live.mu.RLock()
	defer t.live.mu.RUnlock()
	if t.live.set {
		return t.live.cfg
	}
	return t.Cfg
}

// NewThrottle returns a Throttle with default config.
func NewThrottle(s ThrottleStore) *Throttle {
	return &Throttle{Store: s, Cfg: DefaultThrottleConfig(), live: &liveThrottleCfg{}}
}

// UserKey derives the bounded store key for a normalised username.
func UserKey(username string) string {
	sum := sha256.Sum256([]byte(username))
	return hex.EncodeToString(sum[:16])
}

func pairKey(ip, userKey string) string { return ip + "|" + userKey }

// Decision is the result of a throttle check.
type Decision struct {
	Allowed    bool
	Locked     bool // hard lock (as opposed to a progressive delay)
	RetryAfter time.Duration
}

func (r Rule) evaluate(n int, last, now time.Time) (wait time.Duration, locked bool) {
	if n < r.Free && n < r.LockAt {
		return 0, false
	}
	if r.LockAt > 0 && n >= r.LockAt {
		return last.Add(r.LockFor).Sub(now), true
	}
	shift := n - r.Free
	d := r.MaxDelay
	if shift < 30 {
		if dd := r.BaseDelay << uint(shift); dd > 0 && dd < d {
			d = dd
		}
	}
	return last.Add(d).Sub(now), false
}

// Check decides whether an attempt for (ip, username) may proceed.
func (t *Throttle) Check(ctx context.Context, ip, username string) (Decision, error) {
	now := t.Clock.now()
	cfg := t.Config()
	since := now.Add(-cfg.Lookback)
	uk := UserKey(username)
	dec := Decision{Allowed: true}
	for _, s := range []struct {
		scope, key string
		rule       Rule
	}{
		{ScopeIPUser, pairKey(ip, uk), cfg.IPUser},
		{ScopeUser, uk, cfg.User},
		{ScopeIP, ip, cfg.IP},
	} {
		n, last, err := t.Store.Failures(ctx, s.scope, s.key, since)
		if err != nil {
			return Decision{}, err
		}
		if n == 0 {
			continue
		}
		if wait, locked := s.rule.evaluate(n, last, now); wait > 0 {
			dec.Allowed = false
			dec.Locked = dec.Locked || locked
			if wait > dec.RetryAfter {
				dec.RetryAfter = wait
			}
		}
	}
	return dec, nil
}

// Fail records a failed attempt in all three scopes.
func (t *Throttle) Fail(ctx context.Context, ip, username string) error {
	w := t.Clock.now().Truncate(time.Second)
	uk := UserKey(username)
	for _, s := range [][2]string{{ScopeIPUser, pairKey(ip, uk)}, {ScopeUser, uk}, {ScopeIP, ip}} {
		if err := t.Store.AddFailure(ctx, s[0], s[1], w); err != nil {
			return err
		}
	}
	return nil
}

// Success clears the (ip,user) and user counters (the IP counter decays).
func (t *Throttle) Success(ctx context.Context, ip, username string) error {
	uk := UserKey(username)
	if err := t.Store.Reset(ctx, ScopeIPUser, pairKey(ip, uk)); err != nil {
		return err
	}
	return t.Store.Reset(ctx, ScopeUser, uk)
}

// Unlock is the admin unlock: clears user and all ip_user counters.
func (t *Throttle) Unlock(ctx context.Context, username string) error {
	return t.Store.ResetUser(ctx, UserKey(NormalizeUsername(username)))
}

// NormalizeUsername lower-cases and trims (usernames are citext).
func NormalizeUsername(u string) string {
	return strings.ToLower(strings.TrimSpace(u))
}
