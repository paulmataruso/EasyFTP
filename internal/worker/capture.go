// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/witness"
)

// DefaultSFTPGoLog is where the worker finds SFTPGo's JSON log (compose mounts
// the host log directory read-only at /srv/logs; SFTPGO_LOG_FILE_PATH points
// SFTPGo at the same file).
const DefaultSFTPGoLog = "/srv/logs/sftpgo.log"

// CaptureConfig configures the protocol audit reconcilers.
type CaptureConfig struct {
	Pool   *pgxpool.Pool
	SFTPGo witness.Sessions // *client.Client
	// FTPPlain reports whether plain FTP is globally enabled (nil: no).
	FTPPlain func(ctx context.Context) (bool, error)
	LogPath  string // default DefaultSFTPGoLog
	// Threshold is the backfill count that raises a security event (default 1).
	Threshold int
	Log       *slog.Logger
}

// CaptureJobs returns the log witness and the transfer reconciler as worker
// jobs. Both are idempotent; the witness resumes from the offset stored in
// app.witness_state.
func CaptureJobs(c CaptureConfig) []Job {
	rec := &capture.Recorder{DB: c.Pool, Resolver: capture.PGResolver{DB: c.Pool}, FTPPlain: c.FTPPlain, Log: c.Log}
	path := c.LogPath
	if path == "" {
		path = DefaultSFTPGoLog
	}
	w := &witness.LogWitness{DB: c.Pool, Rec: rec, Path: path, Threshold: c.Threshold, Log: c.Log}
	tr := &witness.TransferReconciler{DB: c.Pool, Rec: rec, SFTPGo: c.SFTPGo, Log: c.Log}
	return []Job{
		{Name: "sftpgo.log_witness", Interval: 10 * time.Second, Immediate: true, Run: w.Run},
		{Name: "sftpgo.transfer_reconciler", Interval: time.Minute, Run: tr.Run},
	}
}
