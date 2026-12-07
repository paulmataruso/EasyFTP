// SPDX-License-Identifier: AGPL-3.0-only

// Package killswitch tracks the health of the audit store and answers one
// question for the rest of the system: may we still let people in and let
// data move? (audit-system.md section 4.4, G3.)
//
// State is healthy, degraded or tripped. It trips (fail closed) when
//
//   - the sealer lag (age of the oldest unsealed event) exceeds the threshold,
//   - the audit database cannot be written (or cannot be reached at all),
//   - the latest verification run found a mismatch, or
//   - the monitor itself has stopped evaluating (stale state counts as tripped).
//
// A monitor runs in the app process (read-only checks, app role) and in the
// worker (which also closes sessions and records the security events).
//
// # Integration (done by the integrator, not here)
//
//   - internal/httpapi readiness: add a Check that fails when
//     Checker.State().Level == Tripped (use Checker.Ready() error); report
//     degraded as ready with a warning. Construct one Monitor in cmd/easyftp
//     serve with New(pool, ...) and `go m.Run(ctx)`.
//   - internal/sftpgo/hooks: in external-auth, pre-upload, pre-download and
//     pre-delete handlers, call Checker.Ready() first and answer 403 (a
//     deliberate denial, never retried) when it returns an error. Post-hooks
//     that cannot deny keep recording as usual.
//   - Closing live sessions: the worker's Monitor takes OnTrip(func) hooks;
//     wire CloseAllSessions(ctx, sftpgoClient) there. The *sftpgo/client.Client
//     already satisfies SessionCloser.
package killswitch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/sealer"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
)

// Level is the kill switch level.
type Level string

const (
	Healthy  Level = "healthy"
	Degraded Level = "degraded" // working, but an alert threshold is crossed
	Tripped  Level = "tripped"  // fail closed
)

// State is a point-in-time health assessment.
type State struct {
	Level     Level
	Reason    string        // empty when healthy
	Since     time.Time     // when Level last changed
	CheckedAt time.Time     // last evaluation
	Lag       time.Duration // sealer lag at the last evaluation
	Backlog   int64
}

// Allow reports whether new logins and file operations may proceed.
func (s State) Allow() bool { return s.Level != Tripped }

// Checker is what readiness checks and SFTPGo hook handlers consult.
type Checker interface {
	State() State
}

// Ready returns nil unless c is tripped; the error carries the reason.
func Ready(c Checker) error {
	if s := c.State(); s.Level == Tripped {
		return fmt.Errorf("audit kill switch tripped: %s", s.Reason)
	}
	return nil
}

// Probe checks that the audit database is writable. The default probe opens a
// transaction, assigns a transaction id (which fails on a read-only or
// recovering server) and rolls back.
type Probe func(ctx context.Context) error

// Config sets thresholds.
type Config struct {
	LagTrip time.Duration // trip when the oldest unsealed event is older; default 60 s
	// LagDegraded marks degraded earlier; default LagTrip/2.
	LagDegraded time.Duration
	Interval    time.Duration // evaluation period; default 5 s
	// StaleAfter: a state not re-evaluated for this long counts as tripped; default 4*Interval.
	StaleAfter time.Duration
	// CheckpointMaxAge degrades when the last checkpoint is older and there are
	// newer events; default 2 h (section 11).
	CheckpointMaxAge time.Duration
	Now              func() time.Time
}

func (c *Config) defaults() {
	if c.LagTrip <= 0 {
		c.LagTrip = 60 * time.Second
	}
	if c.LagDegraded <= 0 {
		c.LagDegraded = c.LagTrip / 2
	}
	if c.Interval <= 0 {
		c.Interval = 5 * time.Second
	}
	if c.StaleAfter <= 0 {
		c.StaleAfter = 4 * c.Interval
	}
	if c.CheckpointMaxAge <= 0 {
		c.CheckpointMaxAge = 2 * time.Hour
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// Monitor evaluates the conditions and exposes the result through Checker.
type Monitor struct {
	q     auditdb.Querier
	probe Probe
	cfg   Config
	log   *slog.Logger

	mu        sync.RWMutex
	state     State
	evaluated bool
	onChange  []func(old, cur State)
}

// New builds a Monitor over q (a pool). Pass SQLProbe(q) as probe in
// production; tests pass their own to simulate an unwritable database. A nil
// probe skips the writability check.
func New(q auditdb.Querier, probe Probe, cfg Config, log *slog.Logger) *Monitor {
	cfg.defaults()
	if log == nil {
		log = slog.Default()
	}
	now := cfg.Now()
	m := &Monitor{q: q, probe: probe, cfg: cfg, log: log}
	// Fail closed until the first evaluation completes.
	m.state = State{Level: Tripped, Reason: "audit health not yet evaluated", Since: now, CheckedAt: now}
	return m
}

// OnChange registers a callback invoked (synchronously, in Evaluate) whenever
// the level changes. Use it to close sessions on a trip and to record
// security.kill_switch.activated / .deactivated.
func (m *Monitor) OnChange(f func(old, cur State)) {
	m.mu.Lock()
	m.onChange = append(m.onChange, f)
	m.mu.Unlock()
}

// State returns the current state. A state that was not refreshed within
// StaleAfter is reported as tripped (the monitor or its database is gone).
func (m *Monitor) State() State {
	m.mu.RLock()
	s := m.state
	m.mu.RUnlock()
	if age := m.cfg.Now().Sub(s.CheckedAt); age > m.cfg.StaleAfter && s.Level != Tripped {
		s.Level, s.Reason = Tripped, fmt.Sprintf("audit health not evaluated for %s", age.Round(time.Second))
	}
	return s
}

// SQLProbe returns a Probe that runs the standard writability check using q:
// the server must not be in recovery, must accept writes (default
// transaction_read_only off) and must use synchronous commit (required by
// audit-system.md section 4.5).
func SQLProbe(q auditdb.Querier) Probe {
	return func(ctx context.Context) error {
		var inRecovery, readOnly bool
		var syncCommit string
		if err := q.QueryRow(ctx, `SELECT pg_is_in_recovery(), current_setting('transaction_read_only')::bool, current_setting('synchronous_commit')`).
			Scan(&inRecovery, &readOnly, &syncCommit); err != nil {
			return fmt.Errorf("database unreachable: %w", err)
		}
		switch {
		case inRecovery:
			return errors.New("database is in recovery (read-only standby)")
		case readOnly:
			return errors.New("database session is read-only")
		case syncCommit == "off" || syncCommit == "local":
			return fmt.Errorf("synchronous_commit=%s: audit durability is not guaranteed", syncCommit)
		}
		// An insert-capable transaction id: fails on a server that cannot write.
		var xid string
		if err := q.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&xid); err != nil {
			return fmt.Errorf("database cannot assign transaction ids: %w", err)
		}
		return nil
	}
}

// Evaluate assesses health once and updates the state. It never panics on a
// failing database: any inability to assess is a trip.
func (m *Monitor) Evaluate(ctx context.Context) State {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Interval*3)
	defer cancel()
	now := m.cfg.Now()
	level, reason := Healthy, ""
	var lag sealer.Lag
	worse := func(l Level, r string) {
		if level != Tripped && (l == Tripped || level == Healthy) {
			level, reason = l, r
		}
	}
	if m.probe != nil {
		if err := m.probe(ctx); err != nil {
			worse(Tripped, "audit database unwritable: "+err.Error())
		}
	}
	if level != Tripped {
		l, err := sealer.GetLag(ctx, m.q)
		if err != nil {
			worse(Tripped, "cannot measure sealer lag: "+err.Error())
		} else {
			lag = l
			switch {
			case l.Oldest > m.cfg.LagTrip:
				worse(Tripped, fmt.Sprintf("audit sealer lag %s exceeds %s (%d unsealed events)", l.Oldest.Round(time.Second), m.cfg.LagTrip, l.Backlog))
			case l.Oldest > m.cfg.LagDegraded:
				worse(Degraded, fmt.Sprintf("audit sealer lag %s (%d unsealed events)", l.Oldest.Round(time.Second), l.Backlog))
			}
		}
	}
	if level != Tripped {
		run, err := verifier.GetLastRun(ctx, m.q)
		switch {
		case err != nil:
			worse(Tripped, "cannot read verification status: "+err.Error())
		case run != nil && run.Result == "mismatch":
			worse(Tripped, fmt.Sprintf("audit verification failed (first bad seq %d)", run.FirstBadSeq))
		}
	}
	if level == Healthy {
		var stale bool
		err := m.q.QueryRow(ctx, `SELECT COALESCE((SELECT h.last_seq > COALESCE((SELECT max(chain_seq) FROM audit.checkpoints), 0)
			AND EXISTS (SELECT 1 FROM audit.checkpoints)
			AND now() - (SELECT max(created_at) FROM audit.checkpoints) > make_interval(secs => $1)
			FROM audit.chain_head h WHERE h.id), false)`, m.cfg.CheckpointMaxAge.Seconds()).Scan(&stale)
		if err == nil && stale {
			worse(Degraded, fmt.Sprintf("no audit checkpoint for over %s", m.cfg.CheckpointMaxAge))
		}
	}

	m.mu.Lock()
	old := m.state
	cur := State{Level: level, Reason: reason, Since: old.Since, CheckedAt: now, Lag: lag.Oldest, Backlog: lag.Backlog}
	changed := cur.Level != old.Level || !m.evaluated // the first evaluation always notifies
	if cur.Level != old.Level {
		cur.Since = now
	}
	m.evaluated = true
	m.state = cur
	cbs := append([]func(State, State){}, m.onChange...)
	m.mu.Unlock()

	if changed {
		m.log.Warn("audit kill switch state changed", "from", old.Level, "to", cur.Level, "reason", cur.Reason)
		for _, f := range cbs {
			f(old, cur)
		}
	}
	return cur
}

// Run evaluates immediately and then every Interval until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(m.cfg.Interval)
	defer t.Stop()
	for {
		m.Evaluate(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Static is a Checker with a fixed state, for tests of consumers.
type Static State

func (s Static) State() State { return State(s) }

// ---- closing sessions ----

// SessionCloser is the part of internal/sftpgo/client.Client used to tear
// down protocol sessions. *client.Client satisfies it.
type SessionCloser interface {
	ListConnections(ctx context.Context) ([]client.Connection, error)
	CloseConnection(ctx context.Context, id string) error
}

// CloseAllSessions closes every active SFTPGo connection (SFTP, FTP/FTPS,
// WebDAV) and returns how many were closed. SFTPGo's API does not depend on
// the EasyFTP database, so this works while the audit store is down. Sessions
// that vanish meanwhile are not errors; the first other error is returned
// after all sessions were attempted.
func CloseAllSessions(ctx context.Context, c SessionCloser) (int, error) {
	conns, err := c.ListConnections(ctx)
	if err != nil {
		return 0, fmt.Errorf("list connections: %w", err)
	}
	n := 0
	var first error
	for _, cn := range conns {
		switch err := c.CloseConnection(ctx, cn.ConnectionID); {
		case err == nil:
			n++
		case client.IsNotFound(err):
		case first == nil:
			first = fmt.Errorf("close connection %s: %w", cn.ConnectionID, err)
		}
	}
	return n, first
}
