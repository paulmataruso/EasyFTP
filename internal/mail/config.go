// SPDX-License-Identifier: AGPL-3.0-only

// Package mail is EasyFTP's email subsystem: a transactional outbox (Enqueue inside the caller's
// transaction), an SMTP sender with retries, and branded templates. Message bodies are never
// logged; logs carry only the template name and the recipient domain.
package mail

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Security modes of the SMTP connection.
const (
	SecurityNone     = "none"
	SecurityStartTLS = "starttls"
	SecurityTLS      = "tls"
)

// Config is the SMTP configuration, taken from the settings `email` section.
type Config struct {
	Enabled     bool
	Host        string
	Port        int
	Security    string // none, starttls (default) or tls (implicit)
	Username    string
	Password    string
	FromAddress string
	FromName    string
}

// Configured reports whether messages can be sent. When false the outbox simply holds messages.
func (c Config) Configured() bool {
	return c.Enabled && c.Host != "" && c.Port > 0 && c.FromAddress != ""
}

// ConfigSource loads the current SMTP configuration.
type ConfigSource func(ctx context.Context) (Config, error)

// emailSection mirrors the EmailSettings schema; the password is stored encrypted as smtp_password_enc
// (see SealPassword) and is write-only in the API (smtp_password_set is derived from it).
type emailSection struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"smtp_host"`
	Port        int    `json:"smtp_port"`
	Security    string `json:"smtp_security"`
	Username    string `json:"smtp_username"`
	PasswordEnc string `json:"smtp_password_enc"`
	FromAddress string `json:"from_address"`
	FromName    string `json:"from_name"`
}

// SettingsConfig reads the `email` settings section. secretKey (the app's session_key secret) decrypts
// smtp_password_enc. A missing section means "not configured", not an error.
func SettingsConfig(db sqlc.DBTX, secretKey []byte) ConfigSource {
	return func(ctx context.Context) (Config, error) {
		raw, err := sqlc.New(db).GetEmailSettings(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return Config{}, nil
		}
		if err != nil {
			return Config{}, err
		}
		var s emailSection
		if err := json.Unmarshal(raw, &s); err != nil {
			return Config{}, fmt.Errorf("email settings: %w", err)
		}
		c := Config{Enabled: s.Enabled, Host: s.Host, Port: s.Port, Security: strings.ToLower(s.Security),
			Username: s.Username, FromAddress: s.FromAddress, FromName: s.FromName}
		if c.Security == "" {
			c.Security = SecurityStartTLS
		}
		if s.PasswordEnc != "" {
			if c.Password, err = OpenPassword(secretKey, s.PasswordEnc); err != nil {
				return Config{}, errors.New("email settings: smtp password cannot be decrypted")
			}
		}
		return c, nil
	}
}

// SettingsConfigured reports whether the stored `email` settings value describes a sendable
// configuration (same rule as Config.Configured, without needing the secret key).
func SettingsConfigured(raw []byte) bool {
	var s emailSection
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	return Config{Enabled: s.Enabled, Host: s.Host, Port: s.Port, FromAddress: s.FromAddress}.Configured()
}

func passwordKey(secret []byte) []byte {
	h := sha256.Sum256(append([]byte("easyftp/smtp-password/v1\x00"), secret...))
	return h[:]
}

// SealPassword encrypts the SMTP password (AES-256-GCM, key derived from secret) for storage in the
// email settings section as smtp_password_enc.
func SealPassword(secret []byte, plaintext string) (string, error) {
	b, err := aes.NewCipher(passwordKey(secret))
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plaintext), nil)), nil
}

// OpenPassword reverses SealPassword.
func OpenPassword(secret []byte, sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	b, err := aes.NewCipher(passwordKey(secret))
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	if len(raw) < g.NonceSize() {
		return "", errors.New("short ciphertext")
	}
	pt, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	return string(pt), err
}
