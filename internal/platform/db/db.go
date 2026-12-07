// SPDX-License-Identifier: AGPL-3.0-only

// Package db opens PostgreSQL connections for each EasyFTP database role.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// Role is a fixed database role from database.md section 2.
type Role struct {
	User   string
	Secret string // secret file holding the password
}

// The roles EasyFTP connects as. Credentials come from the secrets directory.
var (
	RoleApp    = Role{"easyftp_app", config.SecretDBApp}
	RoleWorker = Role{"easyftp_worker", config.SecretDBWorker}
	RoleOwner  = Role{"easyftp_owner", config.SecretDBOwner}
)

// URL builds the connection URL for role. The password is URL-escaped.
func URL(cfg *config.Config, role Role, password string) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(role.User, password),
		Host:     net.JoinHostPort(cfg.DBHost, strconv.Itoa(cfg.DBPort)),
		Path:     "/" + cfg.DBName,
		RawQuery: url.Values{"sslmode": {cfg.DBSSLMode}, "application_name": {"easyftp"}}.Encode(),
	}
	return u.String()
}

// NewPool opens a pgx pool as role. Connections are established lazily, so a
// database that is not up yet does not fail construction.
func NewPool(ctx context.Context, cfg *config.Config, role Role) (*pgxpool.Pool, error) {
	pw, err := cfg.Secret(role.Secret)
	if err != nil {
		return nil, err
	}
	pc, err := pgxpool.ParseConfig(URL(cfg, role, pw))
	if err != nil {
		return nil, fmt.Errorf("database config for %s: %w", role.User, redactErr(err, pw))
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, fmt.Errorf("open pool as %s: %w", role.User, redactErr(err, pw))
	}
	return pool, nil
}

// OpenSQL opens a database/sql handle as role (used by goose).
func OpenSQL(cfg *config.Config, role Role) (*sql.DB, error) {
	pw, err := cfg.Secret(role.Secret)
	if err != nil {
		return nil, err
	}
	d, err := sql.Open("pgx", URL(cfg, role, pw))
	if err != nil {
		return nil, fmt.Errorf("open database as %s: %w", role.User, redactErr(err, pw))
	}
	return d, nil
}

// redactErr keeps a password that a driver echoed back out of error text.
func redactErr(err error, secret string) error {
	if secret == "" {
		return err
	}
	out := strings.ReplaceAll(err.Error(), secret, "[REDACTED]")
	return fmt.Errorf("%s", out)
}
