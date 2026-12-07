// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"
)

// User mirrors the columns of app.users that authentication needs.
type User struct {
	ID                 string
	Kind               string // admin | staff | client
	Username           string
	Email              string
	Status             string // invited | active | suspended | deactivated
	PasswordHash       string // argon2id PHC; "" until the invitation is accepted
	MustChangePassword bool
	AllowedProtocols   []string // subset of sftp, ftps, ftp, webdav; web always allowed
	SecurityStamp      string
	LockedUntil        *time.Time
}

// UserStore is the identity-table access the SQL layer implements.
type UserStore interface {
	// GetByUsername returns ErrNotFound if absent. Usernames are citext;
	// the argument is already lower-cased.
	GetByUsername(ctx context.Context, username string) (*User, error)
	GetByID(ctx context.Context, id string) (*User, error)
	// UpdatePasswordHash stores a rehash after a successful login. It must
	// NOT rotate security_stamp or change password_changed_at.
	UpdatePasswordHash(ctx context.Context, id, hash string) error
	// RecordLogin sets last_login_at and clears failed_login_count.
	RecordLogin(ctx context.Context, id string, at time.Time) error
}

// Meta is the request context of a credential check.
type Meta struct {
	IP        string
	UserAgent string
	Channel   Channel
}

// FailReason is the audit-only cause of a rejected login. It must never be
// shown to the caller (T8).
type FailReason string

const (
	ReasonUnknownUser    FailReason = "unknown_user"
	ReasonBadPassword    FailReason = "bad_password"
	ReasonSuspended      FailReason = "suspended"
	ReasonNoCredential   FailReason = "no_credential" // invited, no password yet
	ReasonProtocolDenied FailReason = "protocol_denied"
	ReasonAdminLocked    FailReason = "admin_locked"
	ReasonBadInput       FailReason = "bad_input"
)

// Sentinel errors.
var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrLockedOut          = errors.New("too many attempts")
)

// LoginError is a generic invalid-credentials error that carries the real
// reason for auditing. errors.Is(err, ErrInvalidCredentials) is true for all
// reasons, including suspension.
type LoginError struct {
	Reason FailReason
	UserID string // set when the account exists
}

func (e *LoginError) Error() string        { return ErrInvalidCredentials.Error() }
func (e *LoginError) Is(target error) bool { return target == ErrInvalidCredentials }

// FailReasonOf extracts the audit reason, or "" if err is not a LoginError.
func FailReasonOf(err error) FailReason {
	var le *LoginError
	if errors.As(err, &le) {
		return le.Reason
	}
	return ""
}

// LockedError reports a lockout or progressive delay with Retry-After.
type LockedError struct {
	RetryAfter time.Duration
	Hard       bool
}

func (e *LockedError) Error() string        { return ErrLockedOut.Error() }
func (e *LockedError) Is(target error) bool { return target == ErrLockedOut }

// maxPasswordBytes bounds work done on attacker input.
const maxPasswordBytes = 1024

// Authenticator verifies credentials for every channel with one throttle.
type Authenticator struct {
	Users    UserStore
	Hasher   PasswordHasher
	Throttle *Throttle
	Sessions *SessionManager
	Clock    Clock

	dummyOnce sync.Once
	dummy     string
	dummyErr  error
}

func (a *Authenticator) dummyHash(ctx context.Context) (string, error) {
	a.dummyOnce.Do(func() {
		pw := make([]byte, 24)
		_, _ = rand.Read(pw)
		a.dummy, a.dummyErr = a.Hasher.Hash(context.Background(), string(pw))
	})
	return a.dummy, a.dummyErr
}

// Verify checks username/password for any channel (web, and the SFTPGo
// external-auth hook for sftp/ftp/webdav) under the shared throttle. On
// success it returns the user; it does not create a session.
func (a *Authenticator) Verify(ctx context.Context, username, password string, meta Meta) (*User, error) {
	if !meta.Channel.Valid() {
		return nil, &LoginError{Reason: ReasonBadInput}
	}
	uname := NormalizeUsername(username)
	if len(uname) > 128 {
		uname = uname[:128]
	}

	dec, err := a.Throttle.Check(ctx, meta.IP, uname)
	if err != nil {
		return nil, err // fail closed
	}
	if !dec.Allowed {
		return nil, &LockedError{RetryAfter: dec.RetryAfter, Hard: dec.Locked}
	}

	fail := func(reason FailReason, u *User) error {
		if err := a.Throttle.Fail(ctx, meta.IP, uname); err != nil {
			return err
		}
		le := &LoginError{Reason: reason}
		if u != nil {
			le.UserID = u.ID
		}
		return le
	}

	if len(password) > maxPasswordBytes || uname == "" || password == "" {
		return nil, fail(ReasonBadInput, nil)
	}

	u, err := a.Users.GetByUsername(ctx, uname)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if errors.Is(err, ErrNotFound) {
		u = nil
	}

	// Always run exactly one argon2id verification (T8): against the real
	// hash when there is one, otherwise a dummy with identical parameters.
	hash := ""
	if u != nil {
		hash = u.PasswordHash
	}
	dummy := hash == ""
	if dummy {
		if hash, err = a.dummyHash(ctx); err != nil {
			return nil, err
		}
	}
	ok, rehash, verr := a.Hasher.Verify(ctx, password, hash)
	if verr != nil {
		if errors.Is(verr, ErrBusy) || errors.Is(verr, context.Canceled) || errors.Is(verr, context.DeadlineExceeded) {
			return nil, verr
		}
		ok = false // corrupt stored hash: treat as failure
	}

	switch {
	case u == nil:
		return nil, fail(ReasonUnknownUser, nil)
	case dummy:
		return nil, fail(ReasonNoCredential, u)
	case !ok:
		return nil, fail(ReasonBadPassword, u)
	case u.Status == "suspended" || u.Status == "deactivated":
		return nil, fail(ReasonSuspended, u)
	case u.Status != "active":
		return nil, fail(ReasonNoCredential, u)
	case u.LockedUntil != nil && a.Clock.now().Before(*u.LockedUntil):
		return nil, fail(ReasonAdminLocked, u)
	case !protocolAllowed(u, meta.Channel):
		// Correct password, but no access on this channel: generic failure,
		// not counted against the throttle.
		return nil, &LoginError{Reason: ReasonProtocolDenied, UserID: u.ID}
	}

	if err := a.Throttle.Success(ctx, meta.IP, uname); err != nil {
		return nil, err
	}
	if rehash {
		if nh, err := a.Hasher.Hash(ctx, password); err == nil {
			_ = a.Users.UpdatePasswordHash(ctx, u.ID, nh) // best effort
			u.PasswordHash = nh
		}
	}
	_ = a.Users.RecordLogin(ctx, u.ID, a.Clock.now())
	return u, nil
}

func protocolAllowed(u *User, ch Channel) bool {
	if ch == ChannelWeb {
		return true
	}
	has := func(p string) bool {
		for _, x := range u.AllowedProtocols {
			if x == p {
				return true
			}
		}
		return false
	}
	switch ch {
	case ChannelFTP: // SFTPGo reports FTP and FTPS as "FTP"
		return has("ftp") || has("ftps")
	default:
		return has(string(ch))
	}
}

// LoginResult is a successful web login.
type LoginResult struct {
	User    *User
	Session *Session
	Token   string // raw cookie value; shown once
}

// Login verifies web credentials and issues a new session (new ID on every
// login, preventing fixation).
func (a *Authenticator) Login(ctx context.Context, username, password string, meta Meta) (*LoginResult, error) {
	if meta.Channel == "" {
		meta.Channel = ChannelWeb
	}
	if meta.Channel != ChannelWeb {
		return nil, &LoginError{Reason: ReasonBadInput}
	}
	u, err := a.Verify(ctx, username, password, meta)
	if err != nil {
		return nil, err
	}
	tok, s, err := a.Sessions.Create(ctx, u, meta)
	if err != nil {
		return nil, err
	}
	return &LoginResult{User: u, Session: s, Token: tok}, nil
}
