// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DatabaseCheck pings the database.
func DatabaseCheck(pool *pgxpool.Pool) Check {
	return Check{Name: "database", Run: func(ctx context.Context) error { return pool.Ping(ctx) }}
}

// SchemaCheck verifies the applied migration version equals want.
func SchemaCheck(pool *pgxpool.Pool, want int64) Check {
	return Check{Name: "schema", Run: func(ctx context.Context) error {
		var got int64
		err := pool.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&got)
		if err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		if got != want {
			return fmt.Errorf("schema version %d, binary expects %d (run `easyftp migrate up`)", got, want)
		}
		return nil
	}}
}

// SFTPGoCheck requests GET <baseURL>/healthz.
func SFTPGoCheck(baseURL string) Check {
	client := &http.Client{Timeout: 3 * time.Second}
	return Check{Name: "sftpgo", Run: func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("sftpgo unreachable: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("sftpgo /healthz returned %d", resp.StatusCode)
		}
		return nil
	}}
}

// DataWritableCheck creates and removes a probe file under dir.
func DataWritableCheck(dir string) Check {
	return Check{Name: "data_writable", Run: func(context.Context) error {
		f, err := os.CreateTemp(dir, ".readyz-*")
		if err != nil {
			return fmt.Errorf("data directory not writable: %w", err)
		}
		name := f.Name()
		f.Close()
		return os.Remove(filepath.Clean(name))
	}}
}
