// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func fastParams() Params { return Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32} }

// countingHasher wraps a real hasher and counts calls.
type countingHasher struct {
	*Hasher
	verifies, hashes atomic.Int32
}

func newCounting() *countingHasher { return &countingHasher{Hasher: NewHasher(fastParams(), 4)} }
func (c *countingHasher) Hash(ctx context.Context, pw string) (string, error) {
	c.hashes.Add(1)
	return c.Hasher.Hash(ctx, pw)
}
func (c *countingHasher) Verify(ctx context.Context, pw, e string) (bool, bool, error) {
	c.verifies.Add(1)
	return c.Hasher.Verify(ctx, pw, e)
}

type memUsers struct {
	mu       sync.Mutex
	byName   map[string]*User
	rehashed map[string]string
	logins   int
}

func newUsers(us ...*User) *memUsers {
	m := &memUsers{byName: map[string]*User{}, rehashed: map[string]string{}}
	for _, u := range us {
		m.byName[u.Username] = u
	}
	return m
}
func (m *memUsers) GetByUsername(_ context.Context, n string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.byName[n]; ok {
		c := *u
		return &c, nil
	}
	return nil, ErrNotFound
}
func (m *memUsers) GetByID(_ context.Context, id string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.byName {
		if u.ID == id {
			c := *u
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
func (m *memUsers) UpdatePasswordHash(_ context.Context, id, h string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rehashed[id] = h
	return nil
}
func (m *memUsers) RecordLogin(context.Context, string, time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logins++
	return nil
}

type memThrottle struct {
	mu   sync.Mutex
	rows map[string]map[time.Time]int // scope|key -> window -> n
}

func newMemThrottle() *memThrottle { return &memThrottle{rows: map[string]map[time.Time]int{}} }
func (m *memThrottle) AddFailure(_ context.Context, scope, key string, w time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := scope + "|" + key
	if m.rows[k] == nil {
		m.rows[k] = map[time.Time]int{}
	}
	m.rows[k][w]++
	return nil
}
func (m *memThrottle) Failures(_ context.Context, scope, key string, since time.Time) (int, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, last := 0, time.Time{}
	for w, c := range m.rows[scope+"|"+key] {
		if !w.Before(since) {
			n += c
			if w.After(last) {
				last = w
			}
		}
	}
	return n, last, nil
}
func (m *memThrottle) Reset(_ context.Context, scope, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, scope+"|"+key)
	return nil
}
func (m *memThrottle) ResetUser(_ context.Context, uk string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.rows {
		if k == ScopeUser+"|"+uk || (strings.HasPrefix(k, ScopeIPUser+"|") && strings.HasSuffix(k, "|"+uk)) {
			delete(m.rows, k)
		}
	}
	return nil
}
func (m *memThrottle) Prune(context.Context, time.Time) error { return nil }

type memSessions struct {
	mu sync.Mutex
	m  map[string]*Session
}

func newSessions() *memSessions { return &memSessions{m: map[string]*Session{}} }
func (s *memSessions) Create(_ context.Context, x *Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := *x
	s.m[x.ID] = &c
	return nil
}
func (s *memSessions) GetByTokenHash(_ context.Context, h []byte) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.m {
		if string(x.TokenHash) == string(h) {
			c := *x
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
func (s *memSessions) Touch(_ context.Context, id string, ls, ie time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[id].LastSeenAt, s.m[id].IdleExpiresAt = ls, ie
	return nil
}
func (s *memSessions) Revoke(_ context.Context, id, reason string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.m[id]; x != nil && x.RevokedAt == nil {
		x.RevokedAt, x.RevokeReason = &at, reason
	}
	return nil
}
func (s *memSessions) RevokeAllForUser(_ context.Context, uid, reason string, at time.Time, except string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, x := range s.m {
		if x.UserID == uid && x.RevokedAt == nil && x.ID != except {
			t := at
			x.RevokedAt, x.RevokeReason = &t, reason
			n++
		}
	}
	return n, nil
}
func (s *memSessions) ListForUser(_ context.Context, uid string) ([]*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Session
	for _, x := range s.m {
		if x.UserID == uid {
			c := *x
			out = append(out, &c)
		}
	}
	return out, nil
}

type memTokens struct {
	mu sync.Mutex
	m  []*OneTimeToken
}

func (t *memTokens) Create(_ context.Context, x *OneTimeToken) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := *x
	t.m = append(t.m, &c)
	return nil
}
func (t *memTokens) GetByHash(_ context.Context, p string, h []byte) (*OneTimeToken, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.m {
		if x.Purpose == p && string(x.TokenHash) == string(h) {
			c := *x
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
func (t *memTokens) Consume(_ context.Context, p string, h []byte, now time.Time) (*OneTimeToken, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.m {
		if x.Purpose == p && string(x.TokenHash) == string(h) && x.UsedAt == nil && now.Before(x.ExpiresAt) {
			n := now
			x.UsedAt = &n
			c := *x
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
func (t *memTokens) InvalidateForUser(_ context.Context, uid, p string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.m {
		if x.UserID == uid && x.Purpose == p && x.UsedAt == nil {
			n := now
			x.UsedAt = &n
		}
	}
	return nil
}
