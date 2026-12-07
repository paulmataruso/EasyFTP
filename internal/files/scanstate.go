// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const claimScansSQL = `UPDATE app.file_nodes SET scan_next_at = now() + make_interval(secs => $2::int)
WHERE id IN (
  SELECT f.id FROM app.file_nodes f
  WHERE f.kind = 'file' AND f.scan_status = 'pending' AND (f.scan_next_at IS NULL OR f.scan_next_at <= now())
  ORDER BY f.created_at LIMIT $1 FOR UPDATE SKIP LOCKED
) RETURNING id`

// ClaimScans leases up to limit pending files for scanning. The lease is the
// node's scan_next_at; a worker that dies simply lets it expire.
func (s *Service) ClaimScans(ctx context.Context, limit int, lease time.Duration) ([]pgtype.UUID, error) {
	rows, err := s.DB.Query(ctx, claimScansSQL, int32(limit), int32(lease.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CompleteScan records a clean or skipped result and audits it
// (file.scan.completed / file.scan.skipped). It applies only while the node still
// holds the scanned content (sha256 equals scannedSHA); otherwise it returns
// applied=false and the node stays pending for another scan.
func (s *Service) CompleteScan(ctx context.Context, nodeID pgtype.UUID, status string, scannedSHA []byte, scanner, reason string) (bool, error) {
	applied := false
	err := s.run(ctx, SystemActor("worker"), func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return nil
		}
		p, err := c.project(n0.ProjectID)
		if err != nil {
			return err
		}
		n, err := c.q.SetScanResult(c.ctx, sqlc.SetScanResultParams{ID: nodeID, ScanStatus: status, ExpectSha256: scannedSHA})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		applied = true
		typ := "file.scan.completed"
		if status == "skipped" {
			typ = "file.scan.skipped"
		}
		ev := c.newEvent(p, typ)
		ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = "file", ids.String(n.ID), n.Name, n.Path
		ev.Metadata = map[string]any{"scan_result": status, "scanner": scanner, "bytes": n.SizeBytes.Int64}
		if reason != "" {
			ev.Metadata["reason"] = reason
		}
		return c.emit(ev)
	})
	return applied, err
}

// ScanFailed records a failed scan attempt (clamd unreachable, protocol error).
// The node is retried with exponential backoff and becomes scan_status=error
// after maxAttempts, which is audited as system.job.failed.
func (s *Service) ScanFailed(ctx context.Context, nodeID pgtype.UUID, cause error, maxAttempts int) error {
	return s.run(ctx, SystemActor("worker"), func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return nil
		}
		attempts := n0.ScanAttempts + 1
		status := "pending"
		if int(attempts) >= maxAttempts {
			status = "error"
		}
		back := 30 * time.Second << min(attempts-1, 7)
		if back > time.Hour {
			back = time.Hour
		}
		n, err := c.q.BumpScanAttempt(c.ctx, sqlc.BumpScanAttemptParams{ID: nodeID, Attempts: attempts, NewStatus: status, BackoffSecs: int32(back.Seconds())})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if status != "error" {
			return nil
		}
		p, err := c.project(n.ProjectID)
		if err != nil {
			return err
		}
		ev := c.newEvent(p, "system.job.failed")
		ev.Outcome, ev.Severity = audit.OutcomeFailure, audit.SevWarning
		ev.FailureReason = "scan_failed: " + cause.Error()
		ev.ObjectType, ev.ObjectID, ev.ObjectPath = "file", ids.String(n.ID), n.Path
		ev.Metadata = map[string]any{"job": "file_scan", "attempt": int64(attempts)}
		return c.emit(ev)
	})
}

// RequeueScan puts a file back in the scan queue (admin rescan, content changed under a scan).
func (s *Service) RequeueScan(ctx context.Context, nodeID pgtype.UUID) error {
	return sqlc.New(s.DB).RequeueScan(ctx, nodeID)
}
