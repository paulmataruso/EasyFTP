// SPDX-License-Identifier: AGPL-3.0-only

package scan

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Scanner drains the scan queue: nodes with scan_status=pending (set in the
// same transaction as the index update that created or changed them).
//
// Flow per file: lease (scan_next_at) -> stream to clamd while hashing ->
// clean: scan_status=clean + file.scan.completed; infected: move to
// quarantine/ + security.malware.detected + security.file.quarantined;
// oversize: skipped + file.scan.skipped; clamd failure: retry with
// exponential backoff, scan_status=error after MaxAttempts. A result is applied
// only when the content hash still equals the scanned hash, so a file replaced
// mid-scan is simply scanned again.
type Scanner struct {
	Files  *files.Service
	Engine Engine
	Log    *slog.Logger
	Batch  int           // files per RunBatch (default 10)
	Lease  time.Duration // claim lease (default 10 minutes)
	Name   string        // scanner name in audit metadata (default "clamav")
}

func (s *Scanner) defaults() {
	if s.Batch <= 0 {
		s.Batch = 10
	}
	if s.Lease <= 0 {
		s.Lease = 10 * time.Minute
	}
	if s.Name == "" {
		s.Name = "clamav"
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
}

// RunBatch scans up to Batch pending files and returns how many were processed.
func (s *Scanner) RunBatch(ctx context.Context) (int, error) {
	s.defaults()
	idsToScan, err := s.Files.ClaimScans(ctx, s.Batch, s.Lease)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, id := range idsToScan {
		if ctx.Err() != nil {
			break
		}
		if err := s.ScanNode(ctx, id); err != nil {
			s.Log.Warn("scan: file failed", "node", ids.String(id), "err", err)
		}
		done++
	}
	return done, nil
}

// ScanNode scans one node now.
func (s *Scanner) ScanNode(ctx context.Context, id pgtype.UUID) error {
	s.defaults()
	set, err := s.Files.Settings.Load(ctx)
	if err != nil {
		return err
	}
	n, err := s.Files.Get(ctx, id)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return nil
		}
		return err
	}
	if n.ScanStatus != "pending" || n.Kind != "file" {
		return nil
	}
	if !set.ClamEnabled {
		_, err := s.Files.CompleteScan(ctx, id, "skipped", n.Sha256, s.Name, "antivirus_disabled")
		return err
	}
	if n.SizeBytes.Int64 > set.MaxScanBytes {
		_, err := s.Files.CompleteScan(ctx, id, "skipped", n.Sha256, s.Name, "oversize")
		return err
	}
	f, _, err := s.Files.OpenFile(ctx, id)
	if err != nil {
		if files.Code(err) == files.CodeNotFound { // gone from disk: the reconciler removes the row
			return nil
		}
		return err
	}
	defer f.Close()
	h := sha256.New()
	res, err := s.Engine.Scan(ctx, io.TeeReader(f, h))
	if err != nil {
		if errors.Is(err, ErrSizeLimit) {
			_, e := s.Files.CompleteScan(ctx, id, "skipped", n.Sha256, s.Name, "oversize")
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.Files.ScanFailed(ctx, id, err, set.ScanMaxAttempts)
	}
	sum := h.Sum(nil)
	if len(n.Sha256) > 0 && string(n.Sha256) != string(sum) {
		// Content changed since it was indexed: leave it pending for the next pass.
		return s.Files.RequeueScan(ctx, id)
	}
	if res.Infected {
		cur, err := s.Files.Get(ctx, id)
		if err != nil || (len(cur.Sha256) > 0 && string(cur.Sha256) != string(sum)) {
			return s.Files.RequeueScan(ctx, id)
		}
		_, err = s.Files.Quarantine(ctx, files.SystemActor("worker"), id, res.Signature, s.Name)
		return err
	}
	applied, err := s.Files.CompleteScan(ctx, id, "clean", n.Sha256, s.Name, "")
	if err == nil && !applied {
		return s.Files.RequeueScan(ctx, id)
	}
	return err
}

// ---- gate -------------------------------------------------------------------------------------

// Decision is the outcome of a download gate check.
type Decision struct {
	Allowed bool
	// Reason is empty when allowed; else scan_pending, scan_error, quarantined or
	// unindexed (a file on disk the index has not seen yet).
	Reason string
	// Overridable: an admin may download anyway with an explicit confirmation
	// (audited as file.download.override_scan). Quarantined files are never overridable.
	Overridable bool
}

// Gate answers "may this file be downloaded?" for web downloads, previews,
// shares and the SFTPGo pre-download hook. With hold-until-scanned on (D9, the
// default when ClamAV is enabled) pending and error files are blocked;
// quarantined files are always blocked.
type Gate struct {
	DB       sqlc.DBTX
	Settings files.SettingsSource
}

// Allowed is the hook-friendly form of Check.
func (g *Gate) Allowed(ctx context.Context, projectID pgtype.UUID, path string) (bool, error) {
	d, err := g.Check(ctx, projectID, path)
	return d.Allowed, err
}

// Check resolves path in the index and decides.
func (g *Gate) Check(ctx context.Context, projectID pgtype.UUID, path string) (Decision, error) {
	set, err := g.Settings.Load(ctx)
	if err != nil {
		return Decision{}, err
	}
	q := sqlc.New(g.DB)
	n, err := q.GetNodeByPath(ctx, sqlc.GetNodeByPathParams{ProjectID: projectID, Path: path})
	if errors.Is(err, pgx.ErrNoRows) {
		qs, qerr := q.ListQuarantineByNode(ctx, sqlc.ListQuarantineByNodeParams{ProjectID: projectID, OriginalPath: path})
		if qerr != nil {
			return Decision{}, qerr
		}
		if len(qs) > 0 {
			return Decision{Reason: "quarantined"}, nil
		}
		if set.HoldUntilScanned {
			return Decision{Reason: "unindexed", Overridable: true}, nil
		}
		return Decision{Allowed: true}, nil
	}
	if err != nil {
		return Decision{}, err
	}
	return decide(set, n), nil
}

// CheckNode decides for an already loaded node.
func (g *Gate) CheckNode(ctx context.Context, n files.Node) (Decision, error) {
	set, err := g.Settings.Load(ctx)
	if err != nil {
		return Decision{}, err
	}
	return decide(set, n), nil
}

func decide(set files.Settings, n files.Node) Decision {
	switch n.ScanStatus {
	case "infected":
		return Decision{Reason: "quarantined"}
	case "pending":
		if set.HoldUntilScanned {
			return Decision{Reason: "scan_pending", Overridable: true}
		}
	case "error":
		if set.HoldUntilScanned {
			return Decision{Reason: "scan_error", Overridable: true}
		}
	}
	return Decision{Allowed: true}
}
