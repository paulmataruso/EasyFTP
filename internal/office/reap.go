// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// idleAfter is how long a session may be silent before its liveness is asked.
const idleAfter = 10 * time.Minute

// ReapStore is the part of sqlc.Queries the reaper needs.
type ReapStore interface {
	ListIdleOfficeSessions(ctx context.Context, idleBefore pgtype.Timestamptz) ([]sqlc.AppOfficeEditSession, error)
	MarkOfficeSessionChecked(ctx context.Context, id pgtype.UUID) error
	ExpireOfficeSession(ctx context.Context, id pgtype.UUID) error
	PurgeOfficeSessions(ctx context.Context) error
	PurgeConversionJobs(ctx context.Context) error
}

// Reap releases "being edited" locks whose document the Document Server no
// longer holds (a lost callback, a restarted server, an editor that never
// loaded), and drops old rows. An expired session still accepts a late save.
func Reap(ctx context.Context, q ReapStore, ds *Client, now time.Time) error {
	rows, err := q.ListIdleOfficeSessions(ctx, pgtype.Timestamptz{Time: now.Add(-idleAfter), Valid: true})
	if err != nil {
		return err
	}
	for _, s := range rows {
		code, err := ds.Command(ctx, "info", s.DocKey)
		if err != nil {
			return err // server unreachable: keep every lock
		}
		if code == CommandUnknownKey {
			err = q.ExpireOfficeSession(ctx, s.ID)
		} else {
			err = q.MarkOfficeSessionChecked(ctx, s.ID)
		}
		if err != nil {
			return err
		}
	}
	if err := q.PurgeOfficeSessions(ctx); err != nil {
		return err
	}
	return q.PurgeConversionJobs(ctx)
}
