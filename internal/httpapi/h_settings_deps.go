// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/mail"
)

// MailService is the slice of internal/mail the settings area needs
// (*mail.Mailer implements the first three; serve.go adapts SealPassword so
// the session key never enters httpapi). A nil Mail answers 503 `unavailable`.
type MailService interface {
	Test(ctx context.Context, to string) error
	Status(ctx context.Context) (mail.Status, error)
	Retry(ctx context.Context, id pgtype.UUID) (int64, error)
	// SealPassword encrypts a secret for storage in the settings document
	// (AES-256-GCM, see mail.SealPassword).
	SealPassword(pw string) (string, error)
}

// SettingsConfig is process-level configuration of the settings, branding
// and about handlers, set once from serve.go through ConfigureSettings.
type SettingsConfig struct {
	// BrandingDir is the directory holding branding image files
	// (<data root>/branding). Empty: upload and asset serving answer 503.
	BrandingDir string
	// SourceURL is where the complete corresponding source of the running
	// version is offered (AGPL section 13). Empty: the project repository.
	SourceURL string
}

var settingsCfg atomic.Pointer[SettingsConfig]

// ConfigureSettings sets the settings area configuration.
func ConfigureSettings(c SettingsConfig) { settingsCfg.Store(&c) }

func settingsConfig() SettingsConfig {
	if c := settingsCfg.Load(); c != nil {
		return *c
	}
	return SettingsConfig{}
}
