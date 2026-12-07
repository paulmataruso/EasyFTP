// SPDX-License-Identifier: AGPL-3.0-only

// Package auditcfg resolves the `audit` settings section. Precedence, highest
// first: the app.settings row (section "audit", set by the admin UI), the
// EASYFTP_AUDIT_* environment variable, the documented default.
//
// Owner decision D7 (retention and anchoring) is still open, so the defaults
// are those of audit-system.md: 7 years total retention, 24 months online, and
// anchoring to the append-only "file" sink only.
package auditcfg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Section is the app.settings section name.
const Section = "audit"

// Settings is the effective audit configuration.
type Settings struct {
	// Retention.
	RetentionYears  int `json:"retention_years"`  // total, default 7
	OnlineMonths    int `json:"online_months"`    // kept in PostgreSQL, default 24
	PartitionsAhead int `json:"partitions_ahead"` // default 12

	// Checkpoints.
	CheckpointEvents  int `json:"checkpoint_events"`  // default 1000
	CheckpointSeconds int `json:"checkpoint_seconds"` // default 60
	SealBatch         int `json:"seal_batch"`         // default 1000
	SealIntervalMS    int `json:"seal_interval_ms"`   // default 250

	// Anchoring: any of "file", "webhook". Default ["file"].
	AnchorSinks    []string `json:"anchor_sinks"`
	AnchorFile     string   `json:"anchor_file"`     // default <ArchiveDir>/anchors.jsonl
	WebhookURL     string   `json:"webhook_url"`     // SIEM endpoint for the "webhook" sink
	WebhookToken   string   `json:"-"`               // env only: EASYFTP_AUDIT_WEBHOOK_TOKEN (never stored in settings)
	WebhookRetries int      `json:"webhook_retries"` // attempts per delivery, default 5

	// Archive.
	ArchiveDir string `json:"archive_dir"` // default /srv/easyftp/audit-archive

	// Kill switch.
	LagTrip     time.Duration `json:"-"`
	LagTripSecs int           `json:"lag_trip_seconds"` // default 60 (alert threshold in audit-system.md section 11)

	// Verification schedule.
	VerifyIntervalHours int `json:"verify_interval_hours"` // default 24 (nightly)
}

// Defaults returns the documented defaults.
func Defaults() Settings {
	return Settings{
		RetentionYears: 7, OnlineMonths: 24, PartitionsAhead: 12,
		CheckpointEvents: 1000, CheckpointSeconds: 60, SealBatch: 1000, SealIntervalMS: 250,
		AnchorSinks: []string{"file"}, WebhookRetries: 5,
		ArchiveDir: "/srv/easyftp/audit-archive", LagTripSecs: 60, VerifyIntervalHours: 24,
	}
}

// Env fills s from EASYFTP_AUDIT_* variables where set.
func (s *Settings) applyEnv(get func(string) string) error {
	var errs []string
	num := func(key string, dst *int) {
		if v := strings.TrimSpace(get(key)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				errs = append(errs, key+": not an integer")
				return
			}
			*dst = n
		}
	}
	str := func(key string, dst *string) {
		if v := strings.TrimSpace(get(key)); v != "" {
			*dst = v
		}
	}
	num("EASYFTP_AUDIT_RETENTION_YEARS", &s.RetentionYears)
	num("EASYFTP_AUDIT_ONLINE_MONTHS", &s.OnlineMonths)
	num("EASYFTP_AUDIT_PARTITIONS_AHEAD", &s.PartitionsAhead)
	num("EASYFTP_AUDIT_CHECKPOINT_EVENTS", &s.CheckpointEvents)
	num("EASYFTP_AUDIT_CHECKPOINT_SECONDS", &s.CheckpointSeconds)
	num("EASYFTP_AUDIT_SEAL_BATCH", &s.SealBatch)
	num("EASYFTP_AUDIT_SEAL_INTERVAL_MS", &s.SealIntervalMS)
	num("EASYFTP_AUDIT_WEBHOOK_RETRIES", &s.WebhookRetries)
	num("EASYFTP_AUDIT_LAG_TRIP_SECONDS", &s.LagTripSecs)
	num("EASYFTP_AUDIT_VERIFY_INTERVAL_HOURS", &s.VerifyIntervalHours)
	str("EASYFTP_AUDIT_ARCHIVE_DIR", &s.ArchiveDir)
	str("EASYFTP_AUDIT_ANCHOR_FILE", &s.AnchorFile)
	str("EASYFTP_AUDIT_WEBHOOK_URL", &s.WebhookURL)
	if v := strings.TrimSpace(get("EASYFTP_AUDIT_ANCHOR_SINKS")); v != "" {
		s.AnchorSinks = nil
		for _, k := range strings.Split(v, ",") {
			if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
				s.AnchorSinks = append(s.AnchorSinks, k)
			}
		}
	}
	s.WebhookToken = strings.TrimSpace(get("EASYFTP_AUDIT_WEBHOOK_TOKEN"))
	if len(errs) > 0 {
		return errors.New("audit settings: " + strings.Join(errs, "; "))
	}
	return nil
}

// Validate checks ranges and sink configuration and fills derived values.
func (s *Settings) Validate() error {
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if s.RetentionYears < 1 || s.RetentionYears > 100 {
		bad("retention_years must be 1..100")
	}
	if s.OnlineMonths < 2 || s.OnlineMonths > s.RetentionYears*12 {
		bad("online_months must be between 2 and retention_years*12")
	}
	if s.PartitionsAhead < 3 || s.PartitionsAhead > 60 {
		bad("partitions_ahead must be 3..60")
	}
	if s.CheckpointEvents < 1 || s.CheckpointSeconds < 1 {
		bad("checkpoint_events and checkpoint_seconds must be >= 1")
	}
	if s.SealBatch < 1 || s.SealBatch > 100000 {
		bad("seal_batch must be 1..100000")
	}
	if s.SealIntervalMS < 10 {
		bad("seal_interval_ms must be >= 10")
	}
	if s.LagTripSecs < 5 {
		bad("lag_trip_seconds must be >= 5")
	}
	if s.VerifyIntervalHours < 1 {
		bad("verify_interval_hours must be >= 1")
	}
	if s.ArchiveDir == "" {
		bad("archive_dir is required")
	}
	if len(s.AnchorSinks) == 0 {
		bad("at least one anchor sink is required (file or webhook)")
	}
	for _, k := range s.AnchorSinks {
		switch k {
		case "file":
		case "webhook":
			u, err := url.Parse(s.WebhookURL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				bad("webhook sink needs a valid http(s) webhook_url")
			}
		default:
			bad("unknown anchor sink %q", k)
		}
	}
	if s.AnchorFile == "" {
		s.AnchorFile = strings.TrimRight(s.ArchiveDir, "/") + "/anchors.jsonl"
	}
	s.LagTrip = time.Duration(s.LagTripSecs) * time.Second
	if len(errs) > 0 {
		return errors.New("audit settings: " + strings.Join(errs, "; "))
	}
	return nil
}

// Querier is the subset of pgx needed to read app.settings.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Load resolves the effective settings. q may be nil (environment and
// defaults only). Unknown keys in the stored document are rejected so a typo
// cannot silently fall back to a weaker default.
func Load(ctx context.Context, q Querier, get func(string) string) (Settings, error) {
	if get == nil {
		get = os.Getenv
	}
	s := Defaults()
	if err := s.applyEnv(get); err != nil {
		return s, err
	}
	if q != nil {
		var raw []byte
		err := q.QueryRow(ctx, `SELECT value FROM app.settings WHERE section = $1`, Section).Scan(&raw)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return s, fmt.Errorf("audit settings: read app.settings: %w", err)
		default:
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			// Decode over the env-resolved values: only keys present override.
			if err := dec.Decode(&s); err != nil {
				return s, fmt.Errorf("audit settings: invalid stored document: %w", err)
			}
			s.WebhookToken = strings.TrimSpace(get("EASYFTP_AUDIT_WEBHOOK_TOKEN"))
		}
	}
	return s, s.Validate()
}
