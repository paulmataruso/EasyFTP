// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"context"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func pgText(s string) pgtype.Text         { return pgtype.Text{String: s, Valid: true} }
func tstz(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// Retry queues a failed or backing-off message again with a fresh attempt budget (retryEmail).
func (m *Mailer) Retry(ctx context.Context, id pgtype.UUID) (int64, error) {
	return sqlc.New(m.DB).RetryEmail(ctx, id)
}
