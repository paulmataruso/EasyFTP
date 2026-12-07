// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/reconcile"
	"github.com/paulmataruso/easyftp/internal/preview"
	"github.com/paulmataruso/easyftp/internal/scan"
)

// FileJobs bundles the storage-core background jobs (Phase 6).
type FileJobs struct {
	Files      *files.Service
	Scanner    *scan.Scanner         // nil when ClamAV is not configured
	Reconciler *reconcile.Reconciler // nil to disable the nightly drift scan
	Previews   *preview.Previewer    // nil to skip cache pruning
	// PreviewCacheBytes caps the preview cache (default 5 GiB).
	PreviewCacheBytes int64
	// ReconcileEvery is the drift-scan interval (default 24h; a real deployment
	// schedules it at a quiet hour via the first-run delay).
	ReconcileEvery time.Duration
	Log            *slog.Logger
}

// Jobs returns the periodic jobs:
//
//	file_scan          every 10s   drain the scan queue (only when a Scanner is set)
//	trash_purge        every hour  purge trash items past retention
//	versions_purge     every hour  apply the version retention policy
//	quarantine_purge   every hour  purge quarantine past retention
//	index_reconcile    every 24h   walk each project and repair index drift
//	preview_prune      every hour  evict the oldest cached previews over the cap
func (f *FileJobs) Jobs() []Job {
	var jobs []Job
	if f.Scanner != nil {
		jobs = append(jobs, Job{Name: "file_scan", Interval: 10 * time.Second, Immediate: true, Run: func(ctx context.Context) error {
			for { // drain until the queue is empty
				n, err := f.Scanner.RunBatch(ctx)
				if err != nil || n == 0 {
					return err
				}
			}
		}})
	}
	jobs = append(jobs,
		Job{Name: "trash_purge", Interval: time.Hour, Run: func(ctx context.Context) error {
			_, err := f.Files.PurgeExpiredTrash(ctx, 500)
			return err
		}},
		Job{Name: "versions_purge", Interval: time.Hour, Run: func(ctx context.Context) error {
			_, err := f.Files.PurgeExpiredVersions(ctx, 500)
			return err
		}},
		Job{Name: "quarantine_purge", Interval: time.Hour, Run: func(ctx context.Context) error {
			_, err := f.Files.PurgeExpiredQuarantine(ctx, 200)
			return err
		}},
	)
	if f.Reconciler != nil {
		every := f.ReconcileEvery
		if every <= 0 {
			every = 24 * time.Hour
		}
		jobs = append(jobs, Job{Name: "index_reconcile", Interval: every, Run: func(ctx context.Context) error {
			reps, err := f.Reconciler.RunAll(ctx)
			for _, r := range reps {
				if r.Drift() > 0 && f.Log != nil {
					f.Log.Warn("index drift detected and repaired", "project", r.ProjectID, "created", r.Created,
						"updated", r.Updated, "removed", r.Removed, "moved", r.Moved)
				}
			}
			return err
		}})
	}
	if f.Previews != nil {
		capBytes := f.PreviewCacheBytes
		if capBytes <= 0 {
			capBytes = 5_000_000_000
		}
		jobs = append(jobs, Job{Name: "preview_prune", Interval: time.Hour, Run: func(ctx context.Context) error {
			_, err := f.Previews.Prune(capBytes)
			return err
		}})
	}
	return jobs
}
