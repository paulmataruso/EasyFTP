// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/store"
)

// emailConfigured is the one answer to "can this server send email": the
// stored `email` settings describe a sendable SMTP configuration.
func (c *core) emailConfigured(ctx context.Context) (bool, error) {
	raw, err := c.q.GetEmailSettings(ctx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return mail.SettingsConfigured(raw), nil
}

// requireEmail returns the 409 email_not_configured problem when SMTP is not
// set up. detail is the plain-language next step for the endpoint.
func (c *core) requireEmail(ctx context.Context, detail string) error {
	ok, err := c.emailConfigured(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return emailNotConfigured(detail)
	}
	return nil
}

func emailNotConfigured(detail string) *ProblemError {
	return &ProblemError{Status: 409, Code: "email_not_configured", Detail: detail}
}

const (
	emailOffSetPassword = "Email isn't set up, so nothing can be sent. Set a password for them instead."
	emailOffShareCode   = "Email isn't set up, so a link can't require an email code."
)

// trashRetentionDays reads retention.trash_days (30 when unset or 0, as the
// purge job does).
func (c *core) trashRetentionDays(ctx context.Context) (int, error) {
	raw, err := c.q.GetSettingsValue(ctx, "retention")
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, store.ErrNotFound) {
			return 30, nil
		}
		return 0, err
	}
	var r struct {
		TrashDays *int `json:"trash_days"`
	}
	_ = json.Unmarshal(raw, &r)
	if r.TrashDays != nil && *r.TrashDays > 0 {
		return *r.TrashDays, nil
	}
	return 30, nil
}
