// SPDX-License-Identifier: AGPL-3.0-only

// Package diskfloor is the global free-space floor of storage.md section 9:
// uploads are refused (web at tus create, protocols in pre-upload) when free
// space on the data filesystem would drop below the configured floor, which
// is the larger of disk_free_floor_percent of the filesystem (default 5) and
// disk_free_floor_bytes when set. The `storage` settings section is read
// through a short cache so an admin change applies within seconds.
package diskfloor

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// DefaultPercent is the default floor (storage.md section 9).
const DefaultPercent = 5.0

// DefaultTTL is how long the settings are cached.
const DefaultTTL = 5 * time.Second

// Settings are the two floor keys of the storage settings section.
type Settings struct {
	Percent float64 `json:"disk_free_floor_percent"`
	Bytes   *int64  `json:"disk_free_floor_bytes"`
}

// Floor checks uploads against the floor of the filesystem holding Dir.
type Floor struct {
	Dir string
	// Load reads the settings; nil or an error means the defaults apply.
	Load func(ctx context.Context) (Settings, error)
	TTL  time.Duration
	// Statfs and Now are test seams.
	Statfs func(dir string) (free, total uint64, err error)
	Now    func() time.Time

	mu  sync.Mutex
	set Settings
	at  time.Time
}

// FromDB returns a Loader reading app.settings 'storage'.
func FromDB(db sqlc.DBTX) func(context.Context) (Settings, error) {
	q := store.Queries(db)
	return func(ctx context.Context) (Settings, error) {
		s := Settings{Percent: DefaultPercent}
		raw, err := q.GetSettingsValue(ctx, "storage")
		if err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
				return s, nil
			}
			return s, err
		}
		err = json.Unmarshal(raw, &s)
		return s, err
	}
}

func (f *Floor) settings(ctx context.Context) Settings {
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	ttl := f.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.at.IsZero() && now().Sub(f.at) < ttl {
		return f.set
	}
	s := Settings{Percent: DefaultPercent}
	if f.Load != nil {
		if got, err := f.Load(ctx); err == nil {
			s = got
		} else if !f.at.IsZero() {
			s = f.set // keep the last good value on a transient error
		}
	}
	if s.Percent < 0 || s.Percent > 100 {
		s.Percent = DefaultPercent
	}
	f.set, f.at = s, now()
	return s
}

// Floor returns the effective floor in bytes for a filesystem of total bytes.
func (s Settings) FloorBytes(total uint64) uint64 {
	fl := uint64(float64(total) * s.Percent / 100)
	if s.Bytes != nil && *s.Bytes > 0 && uint64(*s.Bytes) > fl {
		fl = uint64(*s.Bytes)
	}
	return fl
}

// Check reports whether an upload of size bytes may start: free space must
// stay at or above the floor afterwards. An unreadable filesystem allows.
func (f *Floor) Check(ctx context.Context, size int64) (bool, error) {
	if f == nil {
		return true, nil
	}
	st := f.Statfs
	if st == nil {
		st = statfs
	}
	free, total, err := st(f.Dir)
	if err != nil {
		return true, nil
	}
	if size < 0 {
		size = 0
	}
	fl := f.settings(ctx).FloorBytes(total)
	return free >= fl && uint64(size) <= free-fl, nil
}
