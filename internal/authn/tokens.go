// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"errors"
	"time"
)

// Token purposes (app.one_time_tokens.purpose).
const (
	PurposeInvite        = "invite"
	PurposePasswordReset = "password_reset"
	PurposeEmailVerify   = "email_verify"
)

// OneTimeToken mirrors app.one_time_tokens. Only the hash is stored.
type OneTimeToken struct {
	ID        string
	UserID    string
	Purpose   string
	TokenHash []byte
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// TokenStore persists one-time tokens.
type TokenStore interface {
	Create(ctx context.Context, t *OneTimeToken) error
	// GetByHash returns the token regardless of state; ErrNotFound if absent.
	GetByHash(ctx context.Context, purpose string, hash []byte) (*OneTimeToken, error)
	// Consume atomically marks the token used iff it matches purpose, is
	// unused and unexpired at now (UPDATE ... WHERE used_at IS NULL AND
	// expires_at > now RETURNING). ErrNotFound otherwise.
	Consume(ctx context.Context, purpose string, hash []byte, now time.Time) (*OneTimeToken, error)
	// InvalidateForUser marks all unused tokens of purpose for the user used.
	InvalidateForUser(ctx context.Context, userID, purpose string, now time.Time) error
}

// ErrInvalidToken is the single, uniform failure (unknown, used, expired).
var ErrInvalidToken = errors.New("authn: invalid or expired token")

// TokenConfig holds expiries. security.md says only "short expiry"; defaults
// are 72 h for invitations and 1 h for resets (to be confirmed).
type TokenConfig struct {
	InviteTTL, ResetTTL, EmailVerifyTTL time.Duration
}

// DefaultTokenConfig returns the defaults.
func DefaultTokenConfig() TokenConfig {
	return TokenConfig{InviteTTL: 72 * time.Hour, ResetTTL: time.Hour, EmailVerifyTTL: 24 * time.Hour}
}

// TokenService issues and verifies single-use tokens.
type TokenService struct {
	Store TokenStore
	Cfg   TokenConfig
	Clock Clock
}

// NewTokenService returns a service with default expiries.
func NewTokenService(s TokenStore) *TokenService {
	return &TokenService{Store: s, Cfg: DefaultTokenConfig()}
}

func (s *TokenService) ttl(purpose string) (time.Duration, error) {
	switch purpose {
	case PurposeInvite:
		return s.Cfg.InviteTTL, nil
	case PurposePasswordReset:
		return s.Cfg.ResetTTL, nil
	case PurposeEmailVerify:
		return s.Cfg.EmailVerifyTTL, nil
	}
	return 0, errors.New("authn: unsupported token purpose")
}

// Issue creates a 256-bit token for the user, invalidating earlier unused
// tokens of the same purpose. It returns the raw token (for the email link);
// it must never be logged.
func (s *TokenService) Issue(ctx context.Context, userID, purpose string) (raw string, expires time.Time, err error) {
	ttl, err := s.ttl(purpose)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.Clock.now()
	if err := s.Store.InvalidateForUser(ctx, userID, purpose, now); err != nil {
		return "", time.Time{}, err
	}
	raw = b64.EncodeToString(randomBytes(32))
	expires = now.Add(ttl)
	err = s.Store.Create(ctx, &OneTimeToken{
		ID: newID(), UserID: userID, Purpose: purpose, TokenHash: HashToken(raw), ExpiresAt: expires, CreatedAt: now,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return raw, expires, nil
}

// Peek checks a token without consuming it (e.g. to render the invite page)
// and returns the user ID. Every failure is ErrInvalidToken.
func (s *TokenService) Peek(ctx context.Context, purpose, raw string) (string, error) {
	if raw == "" || len(raw) > 128 {
		return "", ErrInvalidToken
	}
	t, err := s.Store.GetByHash(ctx, purpose, HashToken(raw))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", ErrInvalidToken
		}
		return "", err
	}
	if t.Purpose != purpose || t.UsedAt != nil || !s.Clock.now().Before(t.ExpiresAt) {
		return "", ErrInvalidToken
	}
	return t.UserID, nil
}

// Consume atomically spends a token and returns the user ID. A second
// call with the same token fails.
func (s *TokenService) Consume(ctx context.Context, purpose, raw string) (string, error) {
	if raw == "" || len(raw) > 128 {
		return "", ErrInvalidToken
	}
	t, err := s.Store.Consume(ctx, purpose, HashToken(raw), s.Clock.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", ErrInvalidToken
		}
		return "", err
	}
	return t.UserID, nil
}
