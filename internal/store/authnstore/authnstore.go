// SPDX-License-Identifier: AGPL-3.0-only

// Package authnstore holds the PostgreSQL implementations of authn's
// UserStore, SessionStore, ThrottleStore and TokenStore. Every constructor
// accepts a pool, a connection or a pgx.Tx (anything satisfying sqlc.DBTX), so
// a handler can bind the same store to the transaction that also carries the
// audit row (Pattern A).
package authnstore

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

var (
	_ authn.UserStore     = (*Users)(nil)
	_ authn.SessionStore  = (*Sessions)(nil)
	_ authn.ThrottleStore = (*Throttle)(nil)
	_ authn.TokenStore    = (*Tokens)(nil)
)

// nf converts the store's not-found into authn's.
func nf(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return authn.ErrNotFound
	}
	return err
}

// uid parses an id; a malformed id is "not found" (never an error leak).
func uid(s string) (pgtype.UUID, error) {
	u, err := ids.Parse(s)
	if err != nil {
		return pgtype.UUID{}, authn.ErrNotFound
	}
	return u, nil
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// ---------------------------------------------------------------- users

// Users implements authn.UserStore over app.users.
type Users struct{ q *sqlc.Queries }

// NewUsers binds a user store to db (pool or tx).
func NewUsers(db sqlc.DBTX) *Users { return &Users{q: store.Queries(db)} }

func toUser(u sqlc.AppUser) *authn.User {
	out := &authn.User{
		ID: ids.String(u.ID), Kind: u.Kind, Username: u.Username, Email: u.Email.String,
		Status: u.Status, PasswordHash: u.PasswordHash.String, MustChangePassword: u.MustChangePassword,
		AllowedProtocols: u.AllowedProtocols, SecurityStamp: ids.String(u.SecurityStamp),
	}
	if u.LockedUntil.Valid {
		t := u.LockedUntil.Time
		out.LockedUntil = &t
	}
	return out
}

// GetByUsername resolves a username, falling back to the email address.
func (s *Users) GetByUsername(ctx context.Context, username string) (*authn.User, error) {
	u, err := s.q.GetUserByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		u, err = s.q.GetUserByEmail(ctx, pgtype.Text{String: username, Valid: true})
	}
	if err != nil {
		return nil, nf(err)
	}
	return toUser(u), nil
}

func (s *Users) GetByID(ctx context.Context, id string) (*authn.User, error) {
	p, err := uid(id)
	if err != nil {
		return nil, err
	}
	u, err := s.q.GetUser(ctx, p)
	if err != nil {
		return nil, nf(err)
	}
	return toUser(u), nil
}

func (s *Users) UpdatePasswordHash(ctx context.Context, id, hash string) error {
	p, err := uid(id)
	if err != nil {
		return err
	}
	return s.q.UpdateUserPasswordHash(ctx, sqlc.UpdateUserPasswordHashParams{ID: p, PasswordHash: pgtype.Text{String: hash, Valid: true}})
}

func (s *Users) RecordLogin(ctx context.Context, id string, _ time.Time) error {
	p, err := uid(id)
	if err != nil {
		return err
	}
	return s.q.RecordLoginSuccess(ctx, p)
}

// ------------------------------------------------------------- sessions

// Sessions implements authn.SessionStore over app.sessions.
type Sessions struct{ q *sqlc.Queries }

// NewSessions binds a session store to db (pool or tx).
func NewSessions(db sqlc.DBTX) *Sessions { return &Sessions{q: store.Queries(db)} }

func ipOf(s string) *netip.Addr {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return nil
	}
	a = a.Unmap()
	return &a
}

func fromSession(r sqlc.AppSession) *authn.Session {
	s := &authn.Session{
		ID: ids.String(r.ID), UserID: ids.String(r.UserID), TokenHash: r.TokenHash, CSRFSecret: r.CsrfSecret,
		SecurityStamp: ids.String(r.SecurityStamp), CreatedAt: r.CreatedAt.Time, LastSeenAt: r.LastSeenAt.Time,
		IdleExpiresAt: r.IdleExpiresAt.Time, AbsoluteExpiresAt: r.AbsoluteExpiresAt.Time, UserAgent: r.UserAgent.String,
		RevokeReason: r.RevokeReason.String,
	}
	if r.Ip != nil {
		s.IP = r.Ip.String()
	}
	if r.RevokedAt.Valid {
		t := r.RevokedAt.Time
		s.RevokedAt = &t
	}
	return s
}

func (s *Sessions) Create(ctx context.Context, sess *authn.Session) error {
	id, err := uid(sess.ID)
	if err != nil {
		return err
	}
	user, err := uid(sess.UserID)
	if err != nil {
		return err
	}
	stamp, err := uid(sess.SecurityStamp)
	if err != nil {
		return err
	}
	ua := pgtype.Text{}
	if sess.UserAgent != "" {
		ua = pgtype.Text{String: sess.UserAgent, Valid: true}
	}
	row, err := s.q.CreateSession(ctx, sqlc.CreateSessionParams{
		ID: id, UserID: user, TokenHash: sess.TokenHash, CsrfSecret: sess.CSRFSecret, SecurityStamp: stamp,
		IdleExpiresAt: ts(sess.IdleExpiresAt), AbsoluteExpiresAt: ts(sess.AbsoluteExpiresAt),
		Ip: ipOf(sess.IP), UserAgent: ua,
	})
	if err != nil {
		return err
	}
	// The database defaults created_at / last_seen_at; reflect them.
	sess.CreatedAt, sess.LastSeenAt = row.CreatedAt.Time, row.LastSeenAt.Time
	return nil
}

// GetByTokenHash returns only a live session whose stamp matches the user's.
func (s *Sessions) GetByTokenHash(ctx context.Context, hash []byte) (*authn.Session, error) {
	r, err := s.q.GetSessionByTokenHash(ctx, hash)
	if err != nil {
		return nil, nf(err)
	}
	return fromSession(sqlc.AppSession{
		ID: r.ID, UserID: r.UserID, TokenHash: r.TokenHash, CsrfSecret: r.CsrfSecret, SecurityStamp: r.SecurityStamp,
		CreatedAt: r.CreatedAt, LastSeenAt: r.LastSeenAt, IdleExpiresAt: r.IdleExpiresAt,
		AbsoluteExpiresAt: r.AbsoluteExpiresAt, Ip: r.Ip, UserAgent: r.UserAgent, RevokedAt: r.RevokedAt, RevokeReason: r.RevokeReason,
	}), nil
}

func (s *Sessions) Touch(ctx context.Context, id string, _, idleExpires time.Time) error {
	p, err := uid(id)
	if err != nil {
		return err
	}
	return s.q.TouchSession(ctx, sqlc.TouchSessionParams{ID: p, IdleExpiresAt: ts(idleExpires)})
}

func (s *Sessions) Revoke(ctx context.Context, id, reason string, _ time.Time) error {
	p, err := uid(id)
	if err != nil {
		return err
	}
	_, err = s.q.RevokeSessionByID(ctx, sqlc.RevokeSessionByIDParams{ID: p, Reason: pgtype.Text{String: reason, Valid: true}})
	return err
}

func (s *Sessions) RevokeAllForUser(ctx context.Context, userID, reason string, _ time.Time, exceptID string) (int, error) {
	u, err := uid(userID)
	if err != nil {
		return 0, err
	}
	keep := pgtype.UUID{}
	if exceptID != "" {
		if keep, err = uid(exceptID); err != nil {
			return 0, err
		}
	}
	n, err := s.q.RevokeSessionsForUser(ctx, sqlc.RevokeSessionsForUserParams{
		UserID: u, Reason: pgtype.Text{String: reason, Valid: true}, KeepSessionID: keep})
	return int(n), err
}

func (s *Sessions) ListForUser(ctx context.Context, userID string) ([]*authn.Session, error) {
	u, err := uid(userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListSessionsForUser(ctx, u)
	if err != nil {
		return nil, err
	}
	out := make([]*authn.Session, len(rows))
	for i, r := range rows {
		out[i] = fromSession(r)
	}
	return out, nil
}

// SetStamp moves a live session onto a new security stamp (password change
// keeps the caller signed in while every other session dies on the mismatch).
func (s *Sessions) SetStamp(ctx context.Context, sessionID, stamp string) error {
	id, err := uid(sessionID)
	if err != nil {
		return err
	}
	st, err := uid(stamp)
	if err != nil {
		return err
	}
	return s.q.SetSessionStamp(ctx, sqlc.SetSessionStampParams{ID: id, SecurityStamp: st})
}

// ------------------------------------------------------------- throttle

// Throttle implements authn.ThrottleStore over app.auth_throttle.
type Throttle struct{ q *sqlc.Queries }

// NewThrottle binds a throttle store to db (pool or tx).
func NewThrottle(db sqlc.DBTX) *Throttle { return &Throttle{q: store.Queries(db)} }

func (s *Throttle) AddFailure(ctx context.Context, scope, key string, windowStart time.Time) error {
	_, err := s.q.RecordThrottleFailure(ctx, sqlc.RecordThrottleFailureParams{Scope: scope, Key: key, WindowStart: ts(windowStart)})
	return err
}

func (s *Throttle) Failures(ctx context.Context, scope, key string, since time.Time) (int, time.Time, error) {
	r, err := s.q.ThrottleFailuresSince(ctx, sqlc.ThrottleFailuresSinceParams{Scope: scope, Key: key, Since: ts(since)})
	if err != nil {
		return 0, time.Time{}, err
	}
	// The window start is truncated to the second; a failure counts from the
	// end of its window at the latest, so use the window's start as "last".
	return int(r.Failures), r.LastFailure.Time, nil
}

func (s *Throttle) Reset(ctx context.Context, scope, key string) error {
	return s.q.ClearThrottle(ctx, sqlc.ClearThrottleParams{Scope: scope, Key: key})
}

func (s *Throttle) ResetUser(ctx context.Context, userKey string) error {
	return s.q.ClearThrottleForUserKey(ctx, userKey)
}

func (s *Throttle) Prune(ctx context.Context, before time.Time) error {
	_, err := s.q.PurgeThrottle(ctx, ts(before))
	return err
}

// --------------------------------------------------------------- tokens

// Tokens implements authn.TokenStore over app.one_time_tokens.
type Tokens struct{ q *sqlc.Queries }

// NewTokens binds a token store to db (pool or tx).
func NewTokens(db sqlc.DBTX) *Tokens { return &Tokens{q: store.Queries(db)} }

func fromToken(r sqlc.AppOneTimeToken) *authn.OneTimeToken {
	t := &authn.OneTimeToken{
		ID: ids.String(r.ID), UserID: ids.String(r.UserID), Purpose: r.Purpose, TokenHash: r.TokenHash,
		ExpiresAt: r.ExpiresAt.Time, CreatedAt: r.CreatedAt.Time,
	}
	if r.UsedAt.Valid {
		u := r.UsedAt.Time
		t.UsedAt = &u
	}
	return t
}

func (s *Tokens) Create(ctx context.Context, t *authn.OneTimeToken) error {
	id, err := uid(t.ID)
	if err != nil {
		return err
	}
	user := pgtype.UUID{}
	if t.UserID != "" {
		if user, err = uid(t.UserID); err != nil {
			return err
		}
	}
	_, err = s.q.CreateOneTimeToken(ctx, sqlc.CreateOneTimeTokenParams{
		ID: id, UserID: user, Purpose: t.Purpose, TokenHash: t.TokenHash, ExpiresAt: ts(t.ExpiresAt)})
	return err
}

// GetByHash returns only usable (unused, unexpired) tokens; anything else is
// ErrNotFound, which TokenService maps to ErrInvalidToken.
func (s *Tokens) GetByHash(ctx context.Context, purpose string, hash []byte) (*authn.OneTimeToken, error) {
	r, err := s.q.GetOneTimeTokenByHash(ctx, sqlc.GetOneTimeTokenByHashParams{TokenHash: hash, Purpose: purpose})
	if err != nil {
		return nil, nf(err)
	}
	return fromToken(r), nil
}

// Consume atomically marks the token used (single use).
func (s *Tokens) Consume(ctx context.Context, purpose string, hash []byte, _ time.Time) (*authn.OneTimeToken, error) {
	r, err := s.q.ConsumeOneTimeToken(ctx, sqlc.ConsumeOneTimeTokenParams{TokenHash: hash, Purpose: purpose})
	if err != nil {
		return nil, nf(err)
	}
	return fromToken(r), nil
}

func (s *Tokens) InvalidateForUser(ctx context.Context, userID, purpose string, _ time.Time) error {
	u, err := uid(userID)
	if err != nil {
		return err
	}
	_, err = s.q.InvalidateUserTokens(ctx, sqlc.InvalidateUserTokensParams{UserID: u, Purpose: purpose})
	return err
}
