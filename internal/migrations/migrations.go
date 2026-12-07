// SPDX-License-Identifier: AGPL-3.0-only

// Package migrations embeds the goose SQL migrations and wraps their execution.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/pressly/goose/v3"
)

//go:embed sql/*.sql
var embedded embed.FS

// Runner applies the embedded migrations to one database.
type Runner struct {
	p *goose.Provider
}

// Status describes one migration.
type Status struct {
	Version int64
	Name    string
	Applied bool
}

// New builds a Runner on top of an open database handle (pgx stdlib driver).
func New(db *sql.DB) (*Runner, error) {
	sub, err := fs.Sub(embedded, "sql")
	if err != nil {
		return nil, err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub)
	if err != nil {
		return nil, fmt.Errorf("init migration provider: %w", err)
	}
	return &Runner{p: p}, nil
}

// Latest returns the highest embedded migration version, taken from the
// NNNNN_ file name prefixes.
func Latest() (int64, error) {
	entries, err := fs.ReadDir(embedded, "sql")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: version prefix is not a number", e.Name())
		}
		latest = max(latest, v)
	}
	return latest, nil
}

// Up applies all pending migrations and returns how many ran.
func (r *Runner) Up(ctx context.Context) (int, error) {
	res, err := r.p.Up(ctx)
	return len(res), err
}

// Down rolls back the most recent migration, or every migration when all is set.
func (r *Runner) Down(ctx context.Context, all bool) (int, error) {
	if all {
		res, err := r.p.DownTo(ctx, 0)
		return len(res), err
	}
	res, err := r.p.Down(ctx)
	if err != nil {
		return 0, err
	}
	if res == nil {
		return 0, nil
	}
	return 1, nil
}

// Version returns the currently applied version (0 when none).
func (r *Runner) Version(ctx context.Context) (int64, error) {
	return r.p.GetDBVersion(ctx)
}

// Status lists every embedded migration with its applied state.
func (r *Runner) Status(ctx context.Context) ([]Status, error) {
	rows, err := r.p.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(rows))
	for _, s := range rows {
		out = append(out, Status{Version: s.Source.Version, Name: path.Base(s.Source.Path), Applied: s.State == goose.StateApplied})
	}
	return out, nil
}
