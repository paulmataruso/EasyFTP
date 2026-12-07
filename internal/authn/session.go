// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

// Session mirrors app.sessions. The raw token is never stored.
type Session struct {
	ID                string
	UserID            string
	TokenHash         []byte
	CSRFSecret        []byte
	SecurityStamp     string
	CreatedAt         time.Time
	LastSeenAt        time.Time
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	IP                string
	UserAgent         string
	RevokedAt         *time.Time
	RevokeReason      string
}

// SessionStore persists sessions (app.sessions).
type SessionStore interface {
	Create(ctx context.Context, s *Session) error
	GetByTokenHash(ctx context.Context, hash []byte) (*Session, error) // ErrNotFound if absent
	// Touch updates last_seen_at and idle_expires_at.
	Touch(ctx context.Context, id string, lastSeen, idleExpires time.Time) error
	// Revoke sets revoked_at/revoke_reason if not already revoked.
	Revoke(ctx context.Context, id, reason string, at time.Time) error
	// RevokeAllForUser revokes every live session of the user (except exceptID
	// if non-empty) and returns how many.
	RevokeAllForUser(ctx context.Context, userID, reason string, at time.Time, exceptID string) (int, error)
	ListForUser(ctx context.Context, userID string) ([]*Session, error)
}

// Revoke reasons.
const (
	RevokeLogout    = "logout"
	RevokeRotated   = "rotated"
	RevokeSuspended = "suspended"
	RevokePassword  = "password_changed"
	RevokeAdminKill = "revoked_by_admin"
	RevokeStamp     = "security_stamp_mismatch"
	RevokeExpired   = "expired"
)

// Errors from session validation. Callers treat all as "not logged in".
var (
	ErrNoSession      = errors.New("authn: no valid session")
	ErrSessionExpired = errors.New("authn: session expired")
	ErrSessionRevoked = errors.New("authn: session revoked")
)

// SessionConfig holds lifetimes (security.md §4.2; defaults to be confirmed).
type SessionConfig struct {
	AdminIdle, AdminAbsolute   time.Duration
	ClientIdle, ClientAbsolute time.Duration
	// TouchInterval limits how often last_seen/idle expiry are written.
	TouchInterval time.Duration
}

// DefaultSessionConfig: admins 30 min idle / 12 h absolute; clients (and
// staff) 8 h idle / 7 d absolute.
func DefaultSessionConfig() SessionConfig {
	return SessionConfig{
		AdminIdle: 30 * time.Minute, AdminAbsolute: 12 * time.Hour,
		ClientIdle: 8 * time.Hour, ClientAbsolute: 7 * 24 * time.Hour,
		TouchInterval: time.Minute,
	}
}

// HashToken returns the SHA-256 stored in place of a session token.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// SessionManager creates, validates, rotates and revokes sessions.
type SessionManager struct {
	Store SessionStore
	Users UserStore
	// Cfg is the initial configuration. After construction change it only
	// through SetConfig, which is safe while requests are served.
	Cfg   SessionConfig
	Clock Clock
	live  *liveSessionCfg // shared by copies of the manager (per-transaction copies)
}

type liveSessionCfg struct {
	mu  sync.RWMutex
	set bool
	cfg SessionConfig
}

// SetConfig replaces the lifetimes and touch interval; it is safe for
// concurrent use with Create, Validate and Rotate.
func (m *SessionManager) SetConfig(c SessionConfig) {
	if m.live == nil {
		m.live = &liveSessionCfg{}
	}
	m.live.mu.Lock()
	m.live.cfg, m.live.set = c, true
	m.live.mu.Unlock()
}

// Config returns the configuration in force.
func (m *SessionManager) Config() SessionConfig {
	if m.live == nil {
		return m.Cfg
	}
	m.live.mu.RLock()
	defer m.live.mu.RUnlock()
	if m.live.set {
		return m.live.cfg
	}
	return m.Cfg
}

// NewSessionManager returns a manager with default config.
func NewSessionManager(s SessionStore, u UserStore) *SessionManager {
	return &SessionManager{Store: s, Users: u, Cfg: DefaultSessionConfig(), live: &liveSessionCfg{}}
}

func (m *SessionManager) lifetimes(kind string) (idle, abs time.Duration) {
	c := m.Config()
	if kind == "admin" {
		return c.AdminIdle, c.AdminAbsolute
	}
	return c.ClientIdle, c.ClientAbsolute
}

// Create issues a new session with a fresh 256-bit token. Use on login and
// after any privilege change. It returns the raw token (cookie value) once.
func (m *SessionManager) Create(ctx context.Context, u *User, meta Meta) (token string, s *Session, err error) {
	return m.create(ctx, u, meta, time.Time{})
}

func (m *SessionManager) create(ctx context.Context, u *User, meta Meta, absolute time.Time) (string, *Session, error) {
	now := m.Clock.now()
	idle, abs := m.lifetimes(u.Kind)
	if absolute.IsZero() {
		absolute = now.Add(abs)
	}
	idleExp := now.Add(idle)
	if idleExp.After(absolute) {
		idleExp = absolute
	}
	token := b64.EncodeToString(randomBytes(32))
	s := &Session{
		ID: newID(), UserID: u.ID, TokenHash: HashToken(token), CSRFSecret: randomBytes(32),
		SecurityStamp: u.SecurityStamp, CreatedAt: now, LastSeenAt: now,
		IdleExpiresAt: idleExp, AbsoluteExpiresAt: absolute, IP: meta.IP, UserAgent: meta.UserAgent,
	}
	if err := m.Store.Create(ctx, s); err != nil {
		return "", nil, err
	}
	return token, s, nil
}

// Validate resolves a cookie token to a live session and its user. It
// enforces revocation, idle and absolute expiry, user status and the
// security_stamp; slides the idle expiry.
func (m *SessionManager) Validate(ctx context.Context, token string) (*Session, *User, error) {
	if token == "" || len(token) > 128 {
		return nil, nil, ErrNoSession
	}
	s, err := m.Store.GetByTokenHash(ctx, HashToken(token))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, ErrNoSession
		}
		return nil, nil, err
	}
	now := m.Clock.now()
	if s.RevokedAt != nil {
		return nil, nil, ErrSessionRevoked
	}
	if !now.Before(s.AbsoluteExpiresAt) || !now.Before(s.IdleExpiresAt) {
		_ = m.Store.Revoke(ctx, s.ID, RevokeExpired, now)
		return nil, nil, ErrSessionExpired
	}
	u, err := m.Users.GetByID(ctx, s.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, ErrNoSession
		}
		return nil, nil, err
	}
	if u.Status != "active" {
		_ = m.Store.Revoke(ctx, s.ID, RevokeSuspended, now)
		return nil, nil, ErrSessionRevoked
	}
	if u.SecurityStamp != s.SecurityStamp {
		_ = m.Store.Revoke(ctx, s.ID, RevokeStamp, now)
		return nil, nil, ErrSessionRevoked
	}
	if now.Sub(s.LastSeenAt) >= m.Config().TouchInterval {
		idle, _ := m.lifetimes(u.Kind)
		idleExp := now.Add(idle)
		if idleExp.After(s.AbsoluteExpiresAt) {
			idleExp = s.AbsoluteExpiresAt
		}
		if err := m.Store.Touch(ctx, s.ID, now, idleExp); err != nil {
			return nil, nil, err
		}
		s.LastSeenAt, s.IdleExpiresAt = now, idleExp
	}
	return s, u, nil
}

// Rotate replaces old with a new session (new ID, token and CSRF secret) for
// the same user, keeping the original absolute expiry so rotation cannot
// extend a session. Use on privilege change; u must carry the current
// security stamp. The old session is revoked.
func (m *SessionManager) Rotate(ctx context.Context, old *Session, u *User, meta Meta) (string, *Session, error) {
	token, s, err := m.create(ctx, u, meta, old.AbsoluteExpiresAt)
	if err != nil {
		return "", nil, err
	}
	if err := m.Store.Revoke(ctx, old.ID, RevokeRotated, m.Clock.now()); err != nil {
		return "", nil, err
	}
	return token, s, nil
}

// Logout revokes one session.
func (m *SessionManager) Logout(ctx context.Context, s *Session) error {
	return m.Store.Revoke(ctx, s.ID, RevokeLogout, m.Clock.now())
}

// RevokeAll revokes every session of a user (suspension, password reset).
func (m *SessionManager) RevokeAll(ctx context.Context, userID, reason string) (int, error) {
	return m.Store.RevokeAllForUser(ctx, userID, reason, m.Clock.now(), "")
}

// RevokeAllExcept revokes all other sessions (password change keeps the
// rotated current one).
func (m *SessionManager) RevokeAllExcept(ctx context.Context, userID, reason, keepID string) (int, error) {
	return m.Store.RevokeAllForUser(ctx, userID, reason, m.Clock.now(), keepID)
}
