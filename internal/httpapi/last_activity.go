// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// The newest audit event per project or per client, for the "Last activity"
// column of the admin lists. One index probe per id (events_project and
// events_client are (id, recorded_at DESC)). The audit schema is outside sqlc.
const (
	lastActivityByProjectSQL = `SELECT i.id, (SELECT e.recorded_at FROM audit.events e
  WHERE e.project_id = i.id ORDER BY e.recorded_at DESC LIMIT 1)
FROM unnest($1::uuid[]) AS i(id)`
	lastActivityByClientSQL = `SELECT i.id, (SELECT e.recorded_at FROM audit.events e
  WHERE e.client_id = i.id ORDER BY e.recorded_at DESC LIMIT 1)
FROM unnest($1::uuid[]) AS i(id)`
)

func (s *Server) lastActivity(ctx context.Context, query string, idList []pgtype.UUID) (map[pgtype.UUID]time.Time, error) {
	out := make(map[pgtype.UUID]time.Time, len(idList))
	if len(idList) == 0 {
		return out, nil
	}
	rows, err := s.d.DB.Query(ctx, query, idList)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id pgtype.UUID
		var at pgtype.Timestamptz
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		if at.Valid {
			out[id] = at.Time.UTC()
		}
	}
	return out, rows.Err()
}

func lastActivityPtr(m map[pgtype.UUID]time.Time, id pgtype.UUID) *time.Time {
	if t, ok := m[id]; ok {
		return &t
	}
	return nil
}
