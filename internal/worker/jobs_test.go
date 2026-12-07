// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunJobsSurvivesPanicsAndErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var panics, errs, ok atomic.Int32
	RunJobs(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Job{Name: "p", Interval: 20 * time.Millisecond, Immediate: true, Run: func(context.Context) error { panics.Add(1); panic("boom") }},
		Job{Name: "e", Interval: 20 * time.Millisecond, Run: func(context.Context) error { errs.Add(1); return context.DeadlineExceeded }},
		Job{Name: "o", Interval: 20 * time.Millisecond, Run: func(context.Context) error { ok.Add(1); return nil }},
	)
	if panics.Load() < 2 || errs.Load() < 2 || ok.Load() < 2 {
		t.Fatalf("jobs stopped running: %d %d %d", panics.Load(), errs.Load(), ok.Load())
	}
}
