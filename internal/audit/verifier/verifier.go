// SPDX-License-Identifier: AGPL-3.0-only

// Package verifier runs the audit integrity check: the live hash chain
// (audit.Verify), signed checkpoints, anchored checkpoints read back from the
// file sink, and the archived prefix of the chain. Every run is recorded in
// audit.verification_runs. A failure also raises a security event and an
// admin notification, and (through the kill switch) stops protocol access.
package verifier

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/anchor"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
)

// Extra failure kinds beyond audit.FailureKind.
const (
	KindArchiveChain    audit.FailureKind = "archive_chain"    // archive rows do not link / start at genesis
	KindArchiveFile     audit.FailureKind = "archive_file"     // exported file missing or its SHA-256 differs
	KindArchiveBundle   audit.FailureKind = "archive_bundle"   // exported bundle fails offline verification
	KindAnchorMalformed audit.FailureKind = "anchor_malformed" // anchor file unreadable
)

// DB is what the verifier needs.
type DB interface {
	auditdb.Querier
	writer.Beginner
}

// Verifier checks the audit log.
type Verifier struct {
	DB DB
	// Pub is the checkpoint verification key.
	Pub ed25519.PublicKey
	// AnchorFile, when set, is the file sink's anchors.jsonl: its checkpoints
	// are verified against the chain as well (detects a rewrite by root).
	AnchorFile string
	Log        *slog.Logger
}

// Options select the range and depth.
type Options struct {
	From int64 // first sequence to verify (0 = from the oldest live event; earlier events are covered by archives)
	To   int64 // last sequence (0 = until the end)
	// Archives checks the archived prefix: row linkage and the SHA-256 of each
	// exported file. DeepArchives additionally verifies each bundle offline.
	Archives     bool
	DeepArchives bool
	// Trigger is recorded in the run detail: "scheduled", "manual", "cli".
	Trigger string
	// Record writes the verification_runs row (needs the worker role).
	Record bool
}

// Result is the outcome of Run.
type Result struct {
	RunID  string
	Report *audit.Report
	From   int64 // StartSeq actually used (events checked start at From+1)
	Err    error // set when the run could not complete (result "error")
}

func (v *Verifier) log() *slog.Logger {
	if v.Log != nil {
		return v.Log
	}
	return slog.Default()
}

// archiveRow mirrors the audit.archives columns used here.
type archiveRow struct {
	Name      string
	FirstSeq  int64
	LastSeq   int64
	FirstPrev []byte
	LastHash  []byte
	Count     int64
	File      *string
	Sum       []byte
	Dropped   bool
	Purged    bool
}

func (v *Verifier) archives(ctx context.Context) ([]archiveRow, error) {
	rows, err := v.DB.Query(ctx, `SELECT partition_name, COALESCE(first_seq,0), COALESCE(last_seq,0), first_prev_hash, last_hash,
		COALESCE(event_count,0), file_path, file_sha256, dropped_at IS NOT NULL, purged_at IS NOT NULL
		FROM audit.archives WHERE COALESCE(event_count,0) > 0 ORDER BY first_seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []archiveRow
	for rows.Next() {
		var a archiveRow
		if err := rows.Scan(&a.Name, &a.FirstSeq, &a.LastSeq, &a.FirstPrev, &a.LastHash, &a.Count, &a.File, &a.Sum, &a.Dropped, &a.Purged); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Run verifies the log and (when o.Record) records the run. Tampering is
// reported in Result.Report, not as an error; the returned error is non-nil
// only when the verification could not run to completion.
func (v *Verifier) Run(ctx context.Context, o Options) (*Result, error) {
	res := &Result{RunID: audit.NewUUIDv7(time.Now())}
	started := time.Now().UTC()
	if o.Trigger == "" {
		o.Trigger = "manual"
	}
	if o.Record {
		if _, err := v.DB.Exec(ctx, `INSERT INTO audit.verification_runs (id, started_at, result, detail) VALUES ($1, $2, 'running', $3::jsonb)`,
			res.RunID, started, fmt.Sprintf(`{"trigger":%q}`, o.Trigger)); err != nil {
			return res, fmt.Errorf("verifier: record run: %w", err)
		}
	}
	rep, from, err := v.run(ctx, o)
	res.Report, res.From, res.Err = rep, from, err
	if o.Record {
		v.finish(ctx, res, o, started)
	}
	return res, err
}

func (v *Verifier) run(ctx context.Context, o Options) (*audit.Report, int64, error) {
	head, err := auditdb.GetHead(ctx, v.DB)
	if err != nil {
		return nil, 0, err
	}
	genesis := head.Genesis()
	var extra []audit.Failure

	// Both branches below assign both values (or return), so no initial value is needed.
	var (
		startSeq  int64
		startHash audit.Hash
	)
	if o.From > 0 {
		startSeq = o.From - 1
		if startHash, err = auditdb.ChainHashAt(ctx, v.DB, startSeq); err != nil {
			return nil, 0, err
		}
	} else if arch, err := v.archives(ctx); err != nil {
		return nil, 0, err
	} else {
		// Walk the dropped archives as a chain from genesis; live verification starts after the last one.
		prevSeq, prevHash := int64(0), genesis
		for _, a := range arch {
			if !a.Dropped {
				break
			}
			if a.FirstSeq != prevSeq+1 || hex.EncodeToString(a.FirstPrev) != prevHash.String() {
				extra = append(extra, audit.Failure{Kind: KindArchiveChain, Seq: a.FirstSeq,
					Detail: fmt.Sprintf("archive %s (seq %d..%d) does not continue the chain at seq %d", a.Name, a.FirstSeq, a.LastSeq, prevSeq)})
				break
			}
			lh, herr := audit.HashFromBytes(a.LastHash)
			if herr != nil {
				extra = append(extra, audit.Failure{Kind: KindArchiveChain, Seq: a.FirstSeq, Detail: "archive " + a.Name + ": bad last_hash"})
				break
			}
			prevSeq, prevHash = a.LastSeq, lh
		}
		startSeq, startHash = prevSeq, prevHash
		if o.Archives {
			extra = append(extra, v.checkArchives(ctx, arch, genesis, o.DeepArchives)...)
		}
	}
	if o.To > 0 && o.To <= startSeq {
		return nil, startSeq, fmt.Errorf("verifier: --to %d is inside the archived range (<= %d)", o.To, startSeq)
	}

	cps, err := auditdb.LoadCheckpoints(ctx, v.DB, startSeq)
	if err != nil {
		return nil, startSeq, err
	}
	if v.AnchorFile != "" {
		anchored, aerr := anchor.ReadFile(v.AnchorFile)
		if aerr != nil {
			extra = append(extra, audit.Failure{Kind: KindAnchorMalformed, Seq: 0, Detail: aerr.Error()})
		}
		seen := map[string]bool{}
		for _, c := range cps {
			seen[fmt.Sprintf("%d/%s/%x", c.ChainSeq, c.ChainHash, c.Signature)] = true
		}
		for _, c := range anchored {
			if c.ChainSeq < startSeq || (o.To > 0 && c.ChainSeq > o.To) {
				continue
			}
			if k := fmt.Sprintf("%d/%s/%x", c.ChainSeq, c.ChainHash, c.Signature); !seen[k] {
				seen[k] = true
				cps = append(cps, c)
			}
		}
	}
	opts := audit.Options{Genesis: genesis, StartSeq: startSeq, StartHash: startHash, ToSeq: o.To}
	rep, verr := audit.Verify(auditdb.StreamEvents(ctx, v.DB, startSeq, o.To), cps, v.Pub, opts)
	if rep == nil {
		return nil, startSeq, verr
	}
	rep.Failures = append(rep.Failures, extra...)
	sort.SliceStable(rep.Failures, func(i, j int) bool { return rep.Failures[i].Seq < rep.Failures[j].Seq })
	rep.OK = len(rep.Failures) == 0 && verr == nil
	if len(rep.Failures) > 0 {
		rep.FirstBadSeq = rep.Failures[0].Seq
	}
	return rep, startSeq, verr
}

// checkArchives validates every archive file still on disk.
func (v *Verifier) checkArchives(ctx context.Context, arch []archiveRow, genesis audit.Hash, deep bool) []audit.Failure {
	var out []audit.Failure
	for _, a := range arch {
		if a.File == nil || a.Purged {
			continue
		}
		f, err := os.Open(*a.File)
		if err != nil {
			out = append(out, audit.Failure{Kind: KindArchiveFile, Seq: a.FirstSeq, Detail: fmt.Sprintf("archive %s: %v", a.Name, err)})
			continue
		}
		h := sha256.New()
		_, cerr := io.Copy(h, f)
		f.Close()
		if cerr != nil || hex.EncodeToString(h.Sum(nil)) != hex.EncodeToString(a.Sum) {
			out = append(out, audit.Failure{Kind: KindArchiveFile, Seq: a.FirstSeq, Detail: fmt.Sprintf("archive %s: file SHA-256 differs from the archive record", a.Name)})
			continue
		}
		if !deep {
			continue
		}
		bf, err := os.Open(*a.File)
		if err != nil {
			continue
		}
		rep, _, berr := audit.VerifyBundle(bf, v.Pub, audit.BundleVerifyOptions{ExpectedGenesis: &genesis})
		bf.Close()
		if berr != nil || !rep.OK {
			d := fmt.Sprintf("archive %s: bundle verification failed", a.Name)
			if berr != nil {
				d += ": " + berr.Error()
			} else if len(rep.Failures) > 0 {
				d += ": " + rep.Failures[0].Detail
			}
			out = append(out, audit.Failure{Kind: KindArchiveBundle, Seq: a.FirstSeq, Detail: d})
		}
		if ctx.Err() != nil {
			break
		}
	}
	return out
}

// finish records the outcome, raises events and notifications on failure.
func (v *Verifier) finish(ctx context.Context, res *Result, o Options, started time.Time) {
	ctx = context.WithoutCancel(ctx) // the outcome must be recorded even when the caller is shutting down
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, firstBad := "error", int64(0)
	var to, from int64
	var checked int64
	detail := map[string]any{"trigger": o.Trigger}
	if res.Report != nil {
		result, firstBad, checked = res.Report.Result(), res.Report.FirstBadSeq, res.Report.EventsChecked
		from, to = res.From, res.Report.LastVerifiedSeq
		detail["events_checked"] = checked
		detail["checkpoints_verified"] = res.Report.CheckpointsVerified
		detail["checkpoints_total"] = res.Report.CheckpointsTotal
		if len(res.Report.Failures) > 0 {
			n := len(res.Report.Failures)
			if n > 50 {
				n = 50
			}
			detail["failures"] = res.Report.Failures[:n]
			detail["failure_count"] = len(res.Report.Failures)
		}
	}
	if res.Err != nil {
		detail["error"] = res.Err.Error()
		if result == "ok" {
			result = "error"
		}
	}
	db, _ := json.Marshal(detail)
	var fb any
	if firstBad > 0 {
		fb = firstBad
	}
	if _, err := v.DB.Exec(ctx, `UPDATE audit.verification_runs SET finished_at = now(), from_seq = $2, to_seq = $3,
		result = $4, first_bad_seq = $5, detail = $6::jsonb WHERE id = $1`,
		res.RunID, from+1, to, result, fb, string(db)); err != nil {
		v.log().Error("audit: recording verification run failed", "err", err)
	}

	ev := writer.SystemEvent("audit.verification.completed", "worker")
	ev.Metadata = map[string]any{"from_seq": from + 1, "to_seq": to, "result": result, "events": checked}
	if result != "ok" {
		// audit.verification.completed allows success|partial|unknown only: the
		// verification itself completed (mismatch) or could not run (error).
		ev.Severity = audit.SevCritical
		ev.Metadata["first_bad_seq"] = firstBad
		ev.FailureReason = failureText(res)
		if result == "error" {
			ev.Outcome = audit.OutcomeUnknown
		}
	}
	if err := writer.Record(ctx, v.DB, ev); err != nil {
		v.log().Error("audit: recording verification event failed", "err", err)
	}
	if result == "mismatch" {
		sec := writer.SystemEvent("security.integrity.mismatch", "worker")
		sec.Outcome, sec.Severity = audit.OutcomeFailure, audit.SevCritical
		sec.FailureReason = failureText(res)
		sec.Metadata = map[string]any{"detail": fmt.Sprintf("audit chain verification failed at seq %d", firstBad)}
		if err := writer.Record(ctx, v.DB, sec); err != nil {
			v.log().Error("audit: recording integrity event failed", "err", err)
		}
		v.notifyAdmins(ctx, res, firstBad)
	}
}

func failureText(res *Result) string {
	switch {
	case res.Report != nil && len(res.Report.Failures) > 0:
		f := res.Report.Failures[0]
		return fmt.Sprintf("%s at seq %d: %s", f.Kind, f.Seq, f.Detail)
	case res.Err != nil:
		return "verification error: " + res.Err.Error()
	}
	return "verification failed"
}

// notifyAdmins adds an in-app notification for every active portal admin. The
// email to admins is sent by the worker's notifyMismatch job (cmd/easyftp/wire_worker.go),
// which also covers runs started from the API or the CLI.
func (v *Verifier) notifyAdmins(ctx context.Context, res *Result, firstBad int64) {
	payload, _ := json.Marshal(map[string]any{"run_id": res.RunID, "first_bad_seq": firstBad, "summary": failureText(res)})
	if _, err := v.DB.Exec(ctx, `INSERT INTO app.notifications (id, user_id, type, payload)
		SELECT gen_random_uuid(), u.id, 'audit.verification_failed', $1::jsonb FROM app.users u
		WHERE u.kind = 'admin' AND u.status = 'active'`, string(payload)); err != nil {
		v.log().Error("audit: notifying admins failed", "err", err)
	}
}

// LastRun is the most recent finished verification run.
type LastRun struct {
	Result      string
	FinishedAt  time.Time
	FirstBadSeq int64
	ToSeq       int64
}

// GetLastRun returns the latest finished run, or nil when none exists.
func GetLastRun(ctx context.Context, q auditdb.Querier) (*LastRun, error) {
	var r LastRun
	var fb, to *int64
	err := q.QueryRow(ctx, `SELECT result, finished_at, first_bad_seq, to_seq FROM audit.verification_runs
		WHERE finished_at IS NOT NULL ORDER BY finished_at DESC LIMIT 1`).Scan(&r.Result, &r.FinishedAt, &fb, &to)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fb != nil {
		r.FirstBadSeq = *fb
	}
	if to != nil {
		r.ToSeq = *to
	}
	return &r, nil
}
