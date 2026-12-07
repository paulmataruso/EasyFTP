// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/store"
)

// Runtime application of the `security` and `session` settings sections: the
// admin's values reach the session manager, the login throttle and the password
// policy. A section that was never written leaves the deployment defaults (or
// the lifetimes injected through Deps) in force. A stored document that fails the
// same validation as the API (or a section that cannot be read) is ignored and
// logged, so the previous values stay in force.

// loadSettingSection reads a stored section over its defaults and validates it.
// found is false when the section was never written.
func (c *core) loadSettingSection(ctx context.Context, name string, sec section) (found bool, err error) {
	row, err := c.q.GetSettingsSection(ctx, name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if err := json.Unmarshal(row.Value, sec); err != nil {
		return false, fmt.Errorf("settings %s: %w", name, err)
	}
	var v vErrs
	sec.validate(&v)
	if len(v) > 0 {
		return false, fmt.Errorf("settings %s: stored value fails validation (%s: %s)", name, v[0].Field, v[0].Code)
	}
	return true, nil
}

// applySecurity applies the lockout and password-length rules.
func (c *core) applySecurity(ctx context.Context) error {
	sec := newSecurity()
	found, err := c.loadSettingSection(ctx, "security", sec)
	if err != nil || !found {
		return err
	}
	c.minLength.Store(int32(sec.PasswordMinLength))
	th := c.auth.Throttle
	cfg := th.Config()
	cfg.Lookback = time.Duration(sec.Lockout.WindowMinutes) * time.Minute
	lockFor := time.Duration(sec.Lockout.DurationMinutes) * time.Minute
	cfg.IPUser.LockAt, cfg.IPUser.LockFor = sec.Lockout.Threshold, lockFor
	if cfg.IPUser.Free > sec.Lockout.Threshold {
		cfg.IPUser.Free = sec.Lockout.Threshold
	}
	cfg.User.LockFor, cfg.IP.LockFor = lockFor, lockFor
	// The username and IP scopes stay looser than the (ip, user) pair (T7).
	if cfg.User.LockAt < sec.Lockout.Threshold*5 {
		cfg.User.LockAt = sec.Lockout.Threshold * 5
	}
	if cfg.IP.LockAt < sec.Lockout.Threshold*10 {
		cfg.IP.LockAt = sec.Lockout.Threshold * 10
	}
	th.SetConfig(cfg)
	return nil
}

// applySession applies the idle and absolute session lifetimes per kind.
func (c *core) applySession(ctx context.Context) error {
	sec := newSession()
	found, err := c.loadSettingSection(ctx, "session", sec)
	if err != nil || !found {
		return err
	}
	cfg := c.sessions.Config()
	cfg.AdminIdle = time.Duration(sec.AdminIdleMinutes) * time.Minute
	cfg.AdminAbsolute = time.Duration(sec.AdminAbsoluteHours) * time.Hour
	cfg.ClientIdle = time.Duration(sec.ClientIdleHours) * time.Hour
	cfg.ClientAbsolute = time.Duration(sec.ClientAbsoluteDays) * 24 * time.Hour
	c.sessions.SetConfig(cfg)
	return nil
}

// reloadRuntimeSettings (re)applies both sections; errors are logged, never fatal.
func (c *core) reloadRuntimeSettings(ctx context.Context) {
	for name, fn := range map[string]func(context.Context) error{"security": c.applySecurity, "session": c.applySession} {
		if err := fn(ctx); err != nil {
			c.logger().Warn("runtime settings not applied", "section", name, "err", err)
		}
	}
}

// policy is the password policy in force: the deployment policy with the
// administrator's minimum length.
func (c *core) policy() authn.Policy {
	p := c.d.Policy
	if n := int(c.minLength.Load()); n > 0 {
		p.MinLength = n
	}
	return p
}

// protocolsGloballyEnabled refuses (400 validation_failed) any protocol that
// the `protocols` settings section has switched off.
func (c *core) protocolsGloballyEnabled(ctx context.Context, protocols []string, field string) error {
	gs, err := c.acctGlobalProtocols(ctx)
	if err != nil {
		return err
	}
	for _, p := range protocols {
		if !gs.enabled[p] {
			return validation(field, "protocol_disabled", "The protocol "+p+" is disabled globally")
		}
	}
	return nil
}

// newIPLoginEmailsOn reports the security setting "Email people when they sign in from a new
// address" (on by default). It also answers on when the setting can't be read, so a fault never
// silences the warning.
func (c *core) newIPLoginEmailsOn(ctx context.Context) bool {
	sec := newSecurity()
	if _, err := c.loadSettingSection(ctx, "security", sec); err != nil {
		return true
	}
	return sec.NotifyOnNewIPLogin
}
