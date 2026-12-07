// SPDX-License-Identifier: AGPL-3.0-only

// Package sealer extends the audit hash chain and produces signed checkpoints.
//
// Chaining happens in SQL (audit.seal_batch, migration 00016) because only a
// single sealer, after commit, can give gap-free sequence numbers. Go never
// computes chain hashes for live data; it verifies them (audit.Verify). The
// checkpoint is signed here, with the audit_signing_key that only the worker
// holds, and published to the anchor sinks by AnchorPending.
package sealer

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/anchor"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
)

// DB is what the sealer needs from the worker pool.
type DB interface {
	auditdb.Querier
	writer.Beginner
}

// Config tunes the sealer. Zero values take the documented defaults.
type Config struct {
	Batch              int           // events per seal_batch call; default 1000
	Interval           time.Duration // poll interval; default 250 ms (audit-system.md section 5.2)
	CheckpointEvents   int           // checkpoint after this many new events; default 1000
	CheckpointInterval time.Duration // ... or this long since the last one; default 60 s
	// AnchoredEventEvery limits audit.checkpoint.anchored events (one per
	// sink at most per period); default 1 h. Without it every checkpoint would
	// create an event that triggers the next checkpoint.
	AnchoredEventEvery time.Duration
}

func (c *Config) defaults() {
	if c.Batch <= 0 {
		c.Batch = 1000
	}
	if c.Interval <= 0 {
		c.Interval = 250 * time.Millisecond
	}
	if c.CheckpointEvents <= 0 {
		c.CheckpointEvents = 1000
	}
	if c.CheckpointInterval <= 0 {
		c.CheckpointInterval = 60 * time.Second
	}
	if c.AnchoredEventEvery <= 0 {
		c.AnchoredEventEvery = time.Hour
	}
}

// Stats is a snapshot of the sealer's counters, for metrics and /readyz detail.
type Stats struct {
	SealedTotal       int64
	LastSealAt        time.Time
	LastCheckpointSeq int64
	LastCheckpointAt  time.Time
	LastAnchorOKAt    time.Time
	LastError         string
	LastAnchorError   string
}

// Sealer seals batches and signs checkpoints. Safe for concurrent use.
type Sealer struct {
	db    DB
	key   ed25519.PrivateKey
	sinks []anchor.Sink
	cfg   Config
	log   *slog.Logger

	mu    sync.Mutex
	stats Stats
}

// New builds a Sealer. key must be the audit signing key; sinks may be empty
// (checkpoints are then only stored in the database).
func New(db DB, key ed25519.PrivateKey, sinks []anchor.Sink, cfg Config, log *slog.Logger) (*Sealer, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("sealer: invalid signing key")
	}
	cfg.defaults()
	if log == nil {
		log = slog.Default()
	}
	return &Sealer{db: db, key: key, sinks: sinks, cfg: cfg, log: log}, nil
}

// PublicKey is the verification key matching the signing key.
func (s *Sealer) PublicKey() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }

// Stats returns a snapshot.
func (s *Sealer) Stats() Stats { s.mu.Lock(); defer s.mu.Unlock(); return s.stats }

func (s *Sealer) update(f func(*Stats)) { s.mu.Lock(); f(&s.stats); s.mu.Unlock() }

// SealBatch seals one batch and returns the number of events sealed.
func (s *Sealer) SealBatch(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRow(ctx, `SELECT audit.seal_batch($1)`, s.cfg.Batch).Scan(&n); err != nil {
		s.update(func(st *Stats) { st.LastError = err.Error() })
		return 0, fmt.Errorf("sealer: seal_batch: %w", err)
	}
	if n > 0 {
		s.update(func(st *Stats) { st.SealedTotal += n; st.LastSealAt = time.Now(); st.LastError = "" })
	}
	return n, nil
}

// SealPending repeats SealBatch until nothing more can be sealed.
func (s *Sealer) SealPending(ctx context.Context) (int64, error) {
	var total int64
	for {
		n, err := s.SealBatch(ctx)
		total += n
		if err != nil {
			return total, err
		}
		if n < int64(s.cfg.Batch) {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// Checkpoint signs the current chain head when due (or always with force)
// and stores it. It returns nil when no checkpoint was needed.
func (s *Sealer) Checkpoint(ctx context.Context, force bool) (*audit.Checkpoint, error) {
	head, err := auditdb.GetHead(ctx, s.db)
	if err != nil {
		return nil, err
	}
	if head.Seq == 0 {
		return nil, nil
	}
	var lastSeq int64
	var lastAt *time.Time
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(max(chain_seq), 0), max(created_at) FROM audit.checkpoints`).Scan(&lastSeq, &lastAt); err != nil {
		return nil, fmt.Errorf("sealer: read last checkpoint: %w", err)
	}
	if head.Seq <= lastSeq {
		return nil, nil
	}
	due := force || lastAt == nil ||
		head.Seq-lastSeq >= int64(s.cfg.CheckpointEvents) ||
		time.Since(*lastAt) >= s.cfg.CheckpointInterval
	if !due {
		return nil, nil
	}
	cp, err := audit.SignCheckpoint(s.key, head.Seq, head.Hash, time.Now())
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO audit.checkpoints (chain_seq, chain_hash, created_at, key_id, signature)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (chain_seq) DO NOTHING`,
		cp.ChainSeq, cp.ChainHash.Bytes(), cp.CreatedAt, cp.KeyID, cp.Signature); err != nil {
		return nil, fmt.Errorf("sealer: store checkpoint: %w", err)
	}
	s.update(func(st *Stats) { st.LastCheckpointSeq, st.LastCheckpointAt = cp.ChainSeq, time.Now() })
	return &cp, nil
}

// AnchorPending publishes every checkpoint that a sink has no receipt for yet
// (oldest first, at most limit per sink) and records the receipts. Failures
// are returned but do not stop the other sinks; unreceipted checkpoints are
// retried on the next call.
func (s *Sealer) AnchorPending(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	done := 0
	var errs []error
	for _, sink := range s.sinks {
		rows, err := s.db.Query(ctx, `SELECT chain_seq, chain_hash, created_at, key_id, signature FROM audit.checkpoints c
			WHERE NOT EXISTS (SELECT 1 FROM audit.checkpoint_anchors a WHERE a.chain_seq = c.chain_seq AND a.sink = $1)
			ORDER BY chain_seq LIMIT $2`, sink.Kind(), limit)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var pending []audit.Checkpoint
		for rows.Next() {
			var c audit.Checkpoint
			var hb []byte
			if err := rows.Scan(&c.ChainSeq, &hb, &c.CreatedAt, &c.KeyID, &c.Signature); err != nil {
				rows.Close()
				return done, err
			}
			c.ChainHash, _ = audit.HashFromBytes(hb)
			c.CreatedAt = c.CreatedAt.UTC()
			pending = append(pending, c)
		}
		rows.Close()
		for _, c := range pending {
			ref, err := sink.Publish(ctx, c)
			if err != nil {
				s.log.Warn("audit anchor failed", "sink", sink.Kind(), "chain_seq", c.ChainSeq, "err", err)
				s.update(func(st *Stats) { st.LastAnchorError = sink.Kind() + ": " + err.Error() })
				errs = append(errs, fmt.Errorf("sink %s: %w", sink.Kind(), err))
				break // keep order; retry from the oldest next time
			}
			if _, err := s.db.Exec(ctx, `INSERT INTO audit.checkpoint_anchors (chain_seq, sink, ref) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, c.ChainSeq, sink.Kind(), ref); err != nil {
				errs = append(errs, fmt.Errorf("record anchor receipt: %w", err))
				break
			}
			done++
			s.update(func(st *Stats) { st.LastAnchorOKAt = time.Now(); st.LastAnchorError = "" })
			s.maybeEvent(ctx, sink.Kind(), ref, c)
		}
	}
	return done, errors.Join(errs...)
}

// maybeEvent records audit.checkpoint.anchored at most once per period.
func (s *Sealer) maybeEvent(ctx context.Context, sink, ref string, c audit.Checkpoint) {
	var recent bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.events WHERE event_type = 'audit.checkpoint.anchored'
		AND recorded_at > now() - make_interval(secs => $1) AND metadata->>'sink' = $2)`,
		s.cfg.AnchoredEventEvery.Seconds(), sink).Scan(&recent); err != nil || recent {
		return
	}
	ev := writer.SystemEvent("audit.checkpoint.anchored", "worker")
	ev.Metadata = map[string]any{"sink": sink, "anchor_kind": sink, "anchor_ref": ref, "chain_seq": c.ChainSeq}
	if err := writer.Record(ctx, s.db, ev); err != nil {
		s.log.Warn("audit: recording checkpoint.anchored failed", "err", err)
	}
}

// Lag describes the unsealed backlog.
type Lag struct {
	Backlog int64         // unsealed events
	Oldest  time.Duration // age of the oldest unsealed event (0 when none)
}

// GetLag measures the sealer lag. It runs under any role that can read audit.events.
func GetLag(ctx context.Context, q auditdb.Querier) (Lag, error) {
	var l Lag
	var age *float64
	err := q.QueryRow(ctx, `SELECT count(*), EXTRACT(EPOCH FROM clock_timestamp() - min(recorded_at))::float8
		FROM audit.events WHERE chain_seq IS NULL`).Scan(&l.Backlog, &age)
	if err != nil {
		return l, fmt.Errorf("sealer: measure lag: %w", err)
	}
	if age != nil && *age > 0 {
		l.Oldest = time.Duration(*age * float64(time.Second))
	}
	return l, nil
}

// Lag measures the backlog (see GetLag).
func (s *Sealer) Lag(ctx context.Context) (Lag, error) { return GetLag(ctx, s.db) }

// Run seals and checkpoints until ctx is cancelled. Errors are logged and
// retried; a persistent failure shows up as sealer lag and trips the kill switch.
func (s *Sealer) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	for {
		if _, err := s.SealPending(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("audit seal failed", "err", err)
		} else if _, err := s.Checkpoint(ctx, false); err != nil && ctx.Err() == nil {
			s.log.Error("audit checkpoint failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunAnchor retries unanchored checkpoints every interval until ctx ends. It
// is separate from Run so a slow or dead sink can never delay sealing.
func (s *Sealer) RunAnchor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.AnchorPending(ctx, 100); err != nil && ctx.Err() == nil {
			s.log.Warn("audit anchoring incomplete", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
