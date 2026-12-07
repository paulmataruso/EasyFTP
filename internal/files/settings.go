// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Settings are the runtime knobs of the storage core.
type Settings struct {
	TrashDays        int    // retention.trash_days (default 30)
	VersionKeepCount int    // retention.version_keep_count (default 10)
	VersionKeepDays  int    // retention.version_keep_days (default 90)
	VersionMode      string // from retention.version_rule: a version is kept while "any" (default) rule keeps it = keep_more, or only while "all" rules do = keep_less (storage.md: the rule that keeps more wins by default)
	QuarantineDays   int    // retention.quarantine_days (default 30)

	ClamEnabled      bool  // antivirus.enabled (default from EASYFTP_CLAMAV_ENABLED)
	HoldUntilScanned bool  // antivirus.scan_mode == hold_until_scanned (default: ClamEnabled), D9; "async" turns it off
	MaxScanBytes     int64 // antivirus.max_scan_bytes (default 25 MiB, <= clamd StreamMaxLength)
	ScanMaxAttempts  int   // antivirus.max_attempts (default 5)
}

// DefaultSettings returns the documented defaults for the given AV switch.
func DefaultSettings(clam bool) Settings {
	return Settings{TrashDays: 30, VersionKeepCount: 10, VersionKeepDays: 90, VersionMode: "keep_more", QuarantineDays: 30,
		ClamEnabled: clam, HoldUntilScanned: clam, MaxScanBytes: 25_000_000, ScanMaxAttempts: 5}
}

func (s Settings) trashPurgeAfter(now time.Time) time.Time {
	return now.Add(time.Duration(s.TrashDays) * 24 * time.Hour)
}
func (s Settings) versionPurgeAfter(now time.Time) time.Time {
	return now.Add(time.Duration(s.VersionKeepDays) * 24 * time.Hour)
}

// SettingsSource supplies Settings (read per operation, so admin changes apply at once).
type SettingsSource interface {
	Load(ctx context.Context) (Settings, error)
}

// StaticSettings is a fixed SettingsSource.
type StaticSettings Settings

// Load implements SettingsSource.
func (s StaticSettings) Load(context.Context) (Settings, error) { return Settings(s), nil }

// DBSettings reads the 'retention' and 'antivirus' sections of app.settings over
// defaults. ClamEnabled is the environment default (EASYFTP_CLAMAV_ENABLED);
// antivirus.enabled overrides it.
type DBSettings struct {
	DB          sqlc.DBTX
	ClamEnabled bool
}

// Load implements SettingsSource.
func (d DBSettings) Load(ctx context.Context) (Settings, error) {
	s := DefaultSettings(d.ClamEnabled)
	q := sqlc.New(d.DB)
	var ret struct {
		TrashDays        *int    `json:"trash_days"`
		VersionKeepCount *int    `json:"version_keep_count"`
		VersionKeepDays  *int    `json:"version_keep_days"`
		VersionRule      *string `json:"version_rule"`
		QuarantineDays   *int    `json:"quarantine_days"`
	}
	if raw, err := q.GetSettingsValue(ctx, "retention"); err == nil {
		_ = json.Unmarshal(raw, &ret)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	if ret.TrashDays != nil && *ret.TrashDays > 0 {
		s.TrashDays = *ret.TrashDays
	}
	if ret.VersionKeepCount != nil && *ret.VersionKeepCount >= 0 {
		s.VersionKeepCount = *ret.VersionKeepCount
	}
	if ret.VersionKeepDays != nil && *ret.VersionKeepDays >= 0 {
		s.VersionKeepDays = *ret.VersionKeepDays
	}
	if ret.VersionRule != nil {
		switch *ret.VersionRule {
		case "any":
			s.VersionMode = "keep_more"
		case "all":
			s.VersionMode = "keep_less"
		}
	}
	if ret.QuarantineDays != nil && *ret.QuarantineDays > 0 {
		s.QuarantineDays = *ret.QuarantineDays
	}
	var av struct {
		Enabled      *bool   `json:"enabled"`
		ScanMode     *string `json:"scan_mode"`
		MaxScanBytes *int64  `json:"max_scan_bytes"`
		MaxAttempts  *int    `json:"max_attempts"`
	}
	if raw, err := q.GetSettingsValue(ctx, "antivirus"); err == nil {
		_ = json.Unmarshal(raw, &av)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	if av.Enabled != nil {
		s.ClamEnabled = *av.Enabled
		s.HoldUntilScanned = *av.Enabled
	}
	if av.ScanMode != nil {
		switch *av.ScanMode {
		case "hold_until_scanned":
			s.HoldUntilScanned = s.ClamEnabled
		case "async":
			s.HoldUntilScanned = false
		}
	}
	if av.MaxScanBytes != nil && *av.MaxScanBytes > 0 {
		s.MaxScanBytes = *av.MaxScanBytes
	}
	if av.MaxAttempts != nil && *av.MaxAttempts > 0 {
		s.ScanMaxAttempts = *av.MaxAttempts
	}
	return s, nil
}
