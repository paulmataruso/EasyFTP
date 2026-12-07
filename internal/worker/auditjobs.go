// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit/anchor"
	"github.com/paulmataruso/easyftp/internal/audit/archive"
	"github.com/paulmataruso/easyftp/internal/audit/auditcfg"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/sealer"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
)

// Audit bundles the audit pipeline components running in the worker.
type Audit struct {
	Settings auditcfg.Settings
	Sealer   *sealer.Sealer
	Verifier *verifier.Verifier
	Archiver *archive.Archiver
	Monitor  *killswitch.Monitor

	pool     *pgxpool.Pool
	sessions killswitch.SessionCloser
	log      *slog.Logger

	pmu     sync.Mutex
	pending []transition // kill switch transitions not yet written to the audit log
}

type transition struct{ old, cur killswitch.State }

// NewAudit assembles the audit pipeline. key is the audit_signing_key; sessions
// (may be nil) is the SFTPGo client used to close protocol sessions when the
// kill switch trips.
func NewAudit(ctx context.Context, pool *pgxpool.Pool, key ed25519.PrivateKey, s auditcfg.Settings, sessions killswitch.SessionCloser, log *slog.Logger) (*Audit, error) {
	head, err := auditdb.GetHead(ctx, pool)
	if err != nil {
		return nil, err
	}
	var sinks []anchor.Sink
	for _, k := range s.AnchorSinks {
		switch k {
		case "file":
			sinks = append(sinks, &anchor.File{Path: s.AnchorFile, InstallationID: head.InstallationID})
		case "webhook":
			sinks = append(sinks, &anchor.Webhook{URL: s.WebhookURL, Token: s.WebhookToken, InstallationID: head.InstallationID, Retries: s.WebhookRetries})
		}
	}
	sl, err := sealer.New(pool, key, sinks, sealer.Config{
		Batch: s.SealBatch, Interval: time.Duration(s.SealIntervalMS) * time.Millisecond,
		CheckpointEvents: s.CheckpointEvents, CheckpointInterval: time.Duration(s.CheckpointSeconds) * time.Second,
	}, log)
	if err != nil {
		return nil, err
	}
	pub := sl.PublicKey()
	a := &Audit{Settings: s, Sealer: sl, pool: pool, sessions: sessions, log: log,
		Verifier: &verifier.Verifier{DB: pool, Pub: pub, AnchorFile: s.AnchorFile, Log: log},
		Archiver: &archive.Archiver{DB: pool, Pub: pub, Dir: s.ArchiveDir, OnlineMonths: s.OnlineMonths, RetentionYears: s.RetentionYears, Log: log},
		Monitor:  killswitch.New(pool, killswitch.SQLProbe(pool), killswitch.Config{LagTrip: s.LagTrip}, log),
	}
	a.Monitor.OnChange(func(old, cur killswitch.State) {
		a.pmu.Lock()
		a.pending = append(a.pending, transition{old, cur})
		a.pmu.Unlock()
	})
	return a, nil
}

// Jobs returns the periodic audit jobs (the sealer and the kill switch
// monitor are long-running loops and are started by Run).
func (a *Audit) Jobs() []Job {
	return []Job{
		{Name: "audit.partitions", Interval: 6 * time.Hour, Immediate: true, Run: a.partitionsJob},
		{Name: "audit.archive", Interval: 24 * time.Hour, Immediate: true, Run: a.archiveJob},
		{Name: "audit.verify", Interval: time.Hour, Run: a.verifyJob},
	}
}

// Run starts the sealer, the anchor publisher, the kill switch loop and the
// periodic jobs, and blocks until ctx is cancelled.
func (a *Audit) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, f := range []func(context.Context){a.Sealer.Run, func(c context.Context) { a.Sealer.RunAnchor(c, 10*time.Second) }, a.killSwitchLoop} {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); RunJobs(ctx, a.log, a.Jobs()...) }()
	wg.Wait()
}

func (a *Audit) partitionsJob(ctx context.Context) error {
	n, err := a.Archiver.EnsurePartitions(ctx, a.Settings.PartitionsAhead)
	if n > 0 {
		a.log.Info("audit partitions created", "count", n)
	}
	return err
}

func (a *Audit) archiveJob(ctx context.Context) error {
	if _, err := a.Archiver.ArchiveDue(ctx, time.Now()); err != nil {
		return err
	}
	_, err := a.Archiver.PurgeExpired(ctx)
	return err
}

// verifyJob runs the nightly verification when the last finished run is older
// than the configured interval; a deep (bundle) check runs on Sundays.
func (a *Audit) verifyJob(ctx context.Context) error {
	last, err := verifier.GetLastRun(ctx, a.pool)
	if err != nil {
		return err
	}
	if last != nil && time.Since(last.FinishedAt) < time.Duration(a.Settings.VerifyIntervalHours)*time.Hour {
		return nil
	}
	_, err = a.VerifyNow(ctx, "scheduled", time.Now().UTC().Weekday() == time.Sunday)
	return err
}

// VerifyNow runs a recorded verification of the whole live chain and the archives.
func (a *Audit) VerifyNow(ctx context.Context, trigger string, deep bool) (*verifier.Result, error) {
	return a.Verifier.Run(ctx, verifier.Options{Archives: true, DeepArchives: deep, Record: true, Trigger: trigger})
}

// killSwitchLoop evaluates health, closes protocol sessions while tripped and
// writes the kill switch events once the audit store accepts writes again.
func (a *Audit) killSwitchLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		st := a.Monitor.Evaluate(ctx)
		if st.Level == killswitch.Tripped && a.sessions != nil {
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			n, err := killswitch.CloseAllSessions(cctx, a.sessions)
			cancel()
			if err != nil {
				a.log.Error("kill switch: closing sessions failed", "err", err)
			} else if n > 0 {
				a.log.Warn("kill switch: closed protocol sessions", "count", n)
			}
		}
		a.flushPending(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// flushPending records queued transitions. When the store is down this fails
// and is retried on the next tick, so the event appears once it returns.
func (a *Audit) flushPending(ctx context.Context) {
	a.pmu.Lock()
	queue := a.pending
	a.pending = nil
	a.pmu.Unlock()
	for i, tr := range queue {
		st := tr.cur
		var typ string
		switch {
		case st.Level == killswitch.Tripped:
			typ = "security.kill_switch.activated"
		case tr.old.Level == killswitch.Tripped && tr.old.Reason != "audit health not yet evaluated":
			typ = "security.kill_switch.deactivated"
		default:
			continue // degraded and startup transitions are dashboard material, not kill switch events
		}
		ev := writer.SystemEvent(typ, "worker")
		ev.Metadata = map[string]any{"reason": st.Reason}
		if typ == "security.kill_switch.deactivated" {
			ev.Metadata = map[string]any{"reason": "audit health recovered"}
		}
		if err := writer.Record(ctx, a.pool, ev); err != nil {
			a.pmu.Lock()
			a.pending = append(append([]transition{}, queue[i:]...), a.pending...)
			a.pmu.Unlock()
			return
		}
	}
}
