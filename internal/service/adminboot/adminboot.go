// SPDX-License-Identifier: AGPL-3.0-only

// Package adminboot creates (or resets the password of) THE portal admin. It
// backs `easyftp admin bootstrap` and the startup bootstrap from
// EASYFTP_BOOTSTRAP_ADMIN_USERNAME plus the bootstrap_admin_password secret.
package adminboot

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ErrAdminExists: the portal admin exists and --reset-password was not given.
var ErrAdminExists = errors.New("the portal admin already exists (use --reset-password to set a new password)")

// Options describes one bootstrap run.
type Options struct {
	Username, DisplayName, Email string
	Password                     string // empty with Generate
	Generate                     bool   // create a random password (and force a change at first login)
	ResetPassword                bool   // allowed to change the password of the existing admin

	// Environment rules for the weak-password exception.
	TLSMode           string
	AllowInsecureHTTP bool
}

// Result reports what happened.
type Result struct {
	UserID       string
	Created      bool
	PasswordSet  bool
	Password     string // only when Generate
	WeakAccepted bool   // the insecure-http override accepted a policy-violating password
}

var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

// Deps are the collaborators of Bootstrap.
type Deps struct {
	DB     store.TxBeginnerDBTX
	Audit  auditlog.Writer
	Hasher authn.PasswordHasher
	Policy authn.Policy
	// OnUserChanged, if set, is called after a commit that created or reset the
	// admin (SFTPGo propagation). Nil-safe.
	OnUserChanged func(id string)
}

// HasAdmin reports whether a portal admin exists.
func HasAdmin(ctx context.Context, db store.TxBeginnerDBTX) (bool, error) {
	_, err := store.Queries(db).GetPortalAdmin(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// GeneratePassword returns a random 24-character password.
func GeneratePassword() string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Bootstrap creates the admin or, with ResetPassword, resets the existing
// one. The password must pass the policy; the one exception is the insecure
// override (http mode with EASYFTP_ALLOW_INSECURE_HTTP=true, new admin only),
// which is audited as security.weak_password_bootstrap. Everything runs in
// one transaction with its audit rows (fail closed).
func Bootstrap(ctx context.Context, d Deps, o Options) (*Result, error) {
	o.Username = authn.NormalizeUsername(o.Username)
	if !usernameRE.MatchString(o.Username) {
		return nil, errors.New("username must be 3-64 characters: lower-case letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if o.Generate && o.Password != "" {
		return nil, errors.New("give either a password or --generate, not both")
	}
	if o.Generate {
		o.Password = GeneratePassword()
	}
	if o.Password == "" {
		return nil, errors.New("a password is required (--password-stdin or --generate)")
	}
	if o.DisplayName == "" {
		o.DisplayName = o.Username
	}
	exists, err := HasAdmin(ctx, d.DB)
	if err != nil {
		return nil, err
	}
	if exists && !o.ResetPassword {
		return nil, ErrAdminExists
	}
	if !exists && o.ResetPassword {
		return nil, errors.New("there is no portal admin to reset; run without --reset-password to create it")
	}

	res := &Result{Created: !exists, PasswordSet: true}
	if o.Generate {
		res.Password = o.Password
	}
	if vs := d.Policy.Validate(o.Password, authn.PolicyContext{Username: o.Username, Email: o.Email}); len(vs) > 0 {
		ev, oerr := d.Policy.InsecureBootstrapOverride(o.Password, authn.BootstrapRequest{
			TLSMode: o.TLSMode, AllowInsecureHTTP: o.AllowInsecureHTTP, UserKind: "admin",
			HasExistingPassword: exists, Username: o.Username, Email: o.Email,
		})
		if oerr != nil || ev == "" {
			var msgs []string
			for _, v := range vs {
				msgs = append(msgs, v.Message)
			}
			return nil, fmt.Errorf("password rejected by policy: %s", strings.Join(msgs, "; "))
		}
		res.WeakAccepted = true
	}
	hash, err := d.Hasher.Hash(ctx, o.Password)
	if err != nil {
		return nil, err
	}

	cli := []auditlog.Option{auditlog.AtSource("cli"), auditlog.System()}
	cctx := auditlog.WithRequest(ctx, auditlog.Request{Source: "cli"})
	err = store.WithTx(ctx, d.DB, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		var evs []*audit.Event
		stamp := ids.NewUUID()
		if exists {
			adm, err := q.GetPortalAdmin(ctx)
			if err != nil {
				return err
			}
			if _, err := q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{
				ID: adm.ID, PasswordHash: pgtype.Text{String: hash, Valid: true}, MustChangePassword: o.Generate, SecurityStamp: stamp}); err != nil {
				return err
			}
			if _, err := q.RevokeSessionsForUser(ctx, sqlc.RevokeSessionsForUserParams{
				UserID: adm.ID, Reason: pgtype.Text{String: "password_changed", Valid: true}}); err != nil {
				return err
			}
			res.UserID = ids.String(adm.ID)
			evs = append(evs, auditlog.New(cctx, "account.user.password.reset_by_admin", audit.OutcomeSuccess,
				append(cli, auditlog.Object("user", res.UserID, adm.Username), auditlog.Meta("note", "cli bootstrap"))...))
		} else {
			id := ids.NewUUID()
			email := pgtype.Text{}
			if o.Email != "" {
				email = pgtype.Text{String: strings.ToLower(strings.TrimSpace(o.Email)), Valid: true}
			}
			if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
				ID: id, Kind: "admin", Username: o.Username, Email: email, DisplayName: o.DisplayName, Status: "active",
				PasswordHash: pgtype.Text{String: hash, Valid: true}, MustChangePassword: o.Generate,
				AllowedProtocols: []string{}, SecurityStamp: stamp,
			}); err != nil {
				return err
			}
			res.UserID = ids.String(id)
			evs = append(evs, auditlog.New(cctx, "account.user.created", audit.OutcomeSuccess,
				append(cli, auditlog.Object("user", res.UserID, o.Username), auditlog.Meta("role", "admin"))...))
		}
		if res.WeakAccepted {
			evs = append(evs, weakEvent(cctx, cli, res.UserID, o.Username))
		}
		return auditlog.Write(ctx, d.Audit, tx, evs...)
	})
	if err != nil {
		var ae *auditlog.Error
		if errors.As(err, &ae) {
			return nil, fmt.Errorf("audit log unavailable, nothing was changed: %w", ae.Err)
		}
		if errors.Is(err, store.ErrPortalAdminTaken) {
			return nil, ErrAdminExists
		}
		return nil, err
	}
	if d.OnUserChanged != nil {
		d.OnUserChanged(res.UserID)
	}
	return res, nil
}

// weakEvent builds security.weak_password_bootstrap. Until the audit
// catalogue defines it, the closest catalogued event carries the same name
// in metadata.detail.
func weakEvent(ctx context.Context, cli []auditlog.Option, userID, username string) *audit.Event {
	opts := append(append([]auditlog.Option{}, cli...), auditlog.Object("user", userID, username))
	if _, ok := audit.Lookup(authn.EventWeakPasswordBootstrap); ok {
		return auditlog.New(ctx, authn.EventWeakPasswordBootstrap, audit.OutcomeSuccess, opts...)
	}
	return auditlog.New(ctx, "security.suspicious_activity", audit.OutcomeSuccess,
		append(opts, auditlog.Meta("detail", authn.EventWeakPasswordBootstrap))...)
}
