// SPDX-License-Identifier: AGPL-3.0-only

package provision

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// queue is a small in-process work queue with per-key coalescing and
// unbounded retry with capped exponential backoff. Jobs are idempotent.
type queue struct {
	log     *slog.Logger
	base    time.Duration
	max     time.Duration
	workers int

	mu   sync.Mutex
	jobs map[string]*job
	kick chan struct{}
	wg   sync.WaitGroup
	done chan struct{}
}

type job struct {
	key      string
	fn       func(ctx context.Context) error
	due      time.Time
	attempts int
	running  bool
	again    bool // enqueued again while running
}

func newQueue(log *slog.Logger, workers int, base, max time.Duration) *queue {
	return &queue{log: log, base: base, max: max, workers: workers,
		jobs: map[string]*job{}, kick: make(chan struct{}, 1), done: make(chan struct{})}
}

// add queues fn under key. A pending job with the same key is kept (its due
// time is pulled forward to now); a running one is re-run when it finishes.
func (q *queue) add(key string, fn func(ctx context.Context) error) {
	q.mu.Lock()
	if j, ok := q.jobs[key]; ok {
		if j.running {
			j.again = true
		} else {
			j.due = time.Now()
			j.fn = fn
		}
	} else {
		q.jobs[key] = &job{key: key, fn: fn, due: time.Now()}
	}
	q.mu.Unlock()
	select {
	case q.kick <- struct{}{}:
	default:
	}
}

// pending reports queued or running jobs (tests, shutdown diagnostics).
func (q *queue) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs)
}

func (q *queue) run(ctx context.Context, callTimeout time.Duration) {
	defer close(q.done)
	sem := make(chan struct{}, q.workers)
	for {
		wait := time.Hour
		now := time.Now()
		var due []*job
		q.mu.Lock()
		for _, j := range q.jobs {
			if j.running {
				continue
			}
			if !j.due.After(now) {
				due = append(due, j)
			} else if d := j.due.Sub(now); d < wait {
				wait = d
			}
		}
		for _, j := range due {
			select {
			case sem <- struct{}{}:
				j.running = true
				q.wg.Add(1)
				go q.exec(ctx, j, sem, callTimeout)
			default:
				if wait > 20*time.Millisecond {
					wait = 20 * time.Millisecond
				}
			}
		}
		q.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			q.wg.Wait()
			return
		case <-q.kick:
		case <-t.C:
		}
		t.Stop()
	}
}

func (q *queue) exec(ctx context.Context, j *job, sem chan struct{}, callTimeout time.Duration) {
	defer q.wg.Done()
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	err := j.fn(cctx)
	cancel()
	<-sem
	q.mu.Lock()
	switch {
	case err == nil && !j.again:
		delete(q.jobs, j.key)
	case err == nil:
		j.again, j.running, j.attempts, j.due = false, false, 0, time.Now()
	default:
		j.attempts++
		d := q.base << min(j.attempts-1, 16)
		if d > q.max || d <= 0 {
			d = q.max
		}
		j.running, j.again, j.due = false, false, time.Now().Add(d)
		lvl := slog.LevelWarn
		if j.attempts == 1 {
			lvl = slog.LevelInfo
		}
		q.log.Log(ctx, lvl, "sftpgo propagation failed, will retry", "job", j.key, "attempt", j.attempts, "retry_in", d, "err", err)
	}
	q.mu.Unlock()
	select {
	case q.kick <- struct{}{}:
	default:
	}
}
