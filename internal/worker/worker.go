// SPDX-License-Identifier: AGPL-3.0-only

// Package worker is the background process. Phase 3 only keeps a heartbeat.
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// Interval between heartbeats.
	Interval = 10 * time.Second
	// MaxAge is how stale a heartbeat may be before the healthcheck fails.
	MaxAge = 30 * time.Second
)

// ID identifies this worker instance. The healthcheck runs in the same
// container, so the hostname matches the running process.
func ID() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "worker"
	}
	return h
}

// Beat records one heartbeat.
func Beat(ctx context.Context, pool *pgxpool.Pool, id string) error {
	_, err := pool.Exec(ctx, `INSERT INTO app.worker_heartbeats (id, beat_at) VALUES ($1, now())
		ON CONFLICT (id) DO UPDATE SET beat_at = EXCLUDED.beat_at`, id)
	return err
}

// Run beats immediately and then every interval until ctx is cancelled.
// A failed beat is logged and retried; the healthcheck surfaces persistent failure.
func Run(ctx context.Context, pool *pgxpool.Pool, id string, interval time.Duration, log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := Beat(ctx, pool, id); err != nil && ctx.Err() == nil {
			log.Error("heartbeat failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Healthcheck returns nil when this worker's heartbeat is newer than maxAge.
func Healthcheck(ctx context.Context, pool *pgxpool.Pool, id string, maxAge time.Duration) error {
	var fresh bool
	err := pool.QueryRow(ctx,
		`SELECT beat_at > now() - make_interval(secs => $2) FROM app.worker_heartbeats WHERE id = $1`,
		id, maxAge.Seconds()).Scan(&fresh)
	if err != nil {
		return fmt.Errorf("no heartbeat found for %s: %w", id, err)
	}
	if !fresh {
		return fmt.Errorf("heartbeat older than %s", maxAge)
	}
	return nil
}
