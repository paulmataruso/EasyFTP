// SPDX-License-Identifier: AGPL-3.0-only

package diskfloor

import (
	"context"
	"testing"
	"time"
)

const gib = 1 << 30

func fl(s Settings, free uint64) *Floor {
	return &Floor{Dir: "/x", Load: func(context.Context) (Settings, error) { return s, nil },
		Statfs: func(string) (uint64, uint64, error) { return free, 100 * gib, nil }}
}

func TestPercentAndDefault(t *testing.T) {
	ctx := context.Background()
	// default 5 % of 100 GiB = 5 GiB: 4 GiB free denies, 6 GiB allows 0 bytes, not 2 GiB.
	if ok, _ := fl(Settings{Percent: DefaultPercent}, 4*gib).Check(ctx, 0); ok {
		t.Fatal("4 GiB free must be below the 5% floor")
	}
	if ok, _ := fl(Settings{Percent: DefaultPercent}, 6*gib).Check(ctx, 0); !ok {
		t.Fatal("6 GiB free is above the floor")
	}
	if ok, _ := fl(Settings{Percent: DefaultPercent}, 6*gib).Check(ctx, 2*gib); ok {
		t.Fatal("a 2 GiB upload would cross the floor")
	}
	// Lowering to 2 % lets the 4 GiB-free host upload.
	if ok, _ := fl(Settings{Percent: 2}, 4*gib).Check(ctx, 1*gib); !ok {
		t.Fatal("2% floor must allow")
	}
	// Missing loader means the 5 % default.
	f := &Floor{Statfs: func(string) (uint64, uint64, error) { return 4 * gib, 100 * gib, nil }}
	if ok, _ := f.Check(ctx, 0); ok {
		t.Fatal("default must be 5%")
	}
}

func TestAbsoluteBytesLarger(t *testing.T) {
	b := int64(10 * gib)
	if ok, _ := fl(Settings{Percent: 2, Bytes: &b}, 8*gib).Check(context.Background(), 0); ok {
		t.Fatal("absolute 10 GiB floor must win over 2%")
	}
	if ok, _ := fl(Settings{Percent: 2, Bytes: &b}, 11*gib).Check(context.Background(), 0); !ok {
		t.Fatal("11 GiB free above 10 GiB floor")
	}
}

func TestCacheExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	s := Settings{Percent: 5}
	f := &Floor{Now: func() time.Time { return now }, TTL: 5 * time.Second,
		Load:   func(context.Context) (Settings, error) { return s, nil },
		Statfs: func(string) (uint64, uint64, error) { return 4 * gib, 100 * gib, nil }}
	ctx := context.Background()
	if ok, _ := f.Check(ctx, 0); ok {
		t.Fatal("blocked at 5%")
	}
	s = Settings{Percent: 2}
	if ok, _ := f.Check(ctx, 0); ok {
		t.Fatal("cached value must still apply")
	}
	now = now.Add(6 * time.Second)
	if ok, _ := f.Check(ctx, 0); !ok {
		t.Fatal("after TTL the lowered floor applies")
	}
}
