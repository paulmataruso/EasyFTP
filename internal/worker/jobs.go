// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Job is a periodic background task.
type Job struct {
	Name     string
	Interval time.Duration
	// Immediate runs the job once at startup instead of waiting one Interval.
	Immediate bool
	Run       func(ctx context.Context) error
}

// RunJobs runs every job on its own goroutine until ctx is cancelled. A job
// never overlaps itself, a failure or panic is logged and the job runs again
// at its next tick.
func RunJobs(ctx context.Context, log *slog.Logger, jobs ...Job) {
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runJob(ctx, log, j)
		}()
	}
	wg.Wait()
}

func runJob(ctx context.Context, log *slog.Logger, j Job) {
	step := func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error("worker job panicked", "job", j.Name, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			}
		}()
		if err := j.Run(ctx); err != nil && ctx.Err() == nil {
			log.Error("worker job failed", "job", j.Name, "err", err)
		}
	}
	if j.Immediate {
		step()
	}
	t := time.NewTicker(j.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			step()
		}
	}
}
