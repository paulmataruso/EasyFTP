// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"path"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/store"
)

// filesNodeActivitySQL selects the audit events about one node. It selects no
// IP address, user agent or metadata column. Client users additionally get only
// the client-visible event types (I5).
const filesNodeActivitySQL = `
SELECT e.id, e.recorded_at, e.event_type, e.outcome, e.actor_user_id, e.actor_username, e.actor_role,
  e.project_id, e.object_type, e.object_id, e.object_name, e.object_path, e.target_path, e.source,
  u.display_name, p.code, p.name
FROM audit.events e
LEFT JOIN app.users u ON u.id = e.actor_user_id
LEFT JOIN app.projects p ON p.id = e.project_id
WHERE e.project_id = $1::uuid AND e.object_id = $2::uuid
  AND (NOT $3::boolean OR e.event_type = ANY($4::text[]))
  AND ($5::timestamptz IS NULL OR (e.recorded_at, e.id) < ($5::timestamptz, $6::uuid))
ORDER BY e.recorded_at DESC, e.id DESC
LIMIT $7`

// ListNodeActivity implements GET /nodes/{node_id}/activity.
func (s *Server) ListNodeActivity(ctx context.Context, req gen.ListNodeActivityRequestObject) (gen.ListNodeActivityResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	_, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermList)
	if err != nil {
		return nil, err
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	pp := store.PageParams{}
	if req.Params.Cursor != nil {
		pp.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		pp.Limit = *req.Params.Limit
	}
	afterTS, afterID, err := teamDecodeActivityCursor(pp.Cursor)
	if err != nil {
		return nil, validation("cursor", "invalid", "The cursor is not valid")
	}
	clientOnly := subj.User.Kind == authz.KindClient
	rows, err := s.d.DB.Query(ctx, filesNodeActivitySQL, n.ProjectID, n.ID, clientOnly, teamClientVisibleTypes(), afterTS, afterID, pp.Lim())
	if err != nil {
		return nil, mapErr(store.MapError(err))
	}
	defer rows.Close()
	size := int(pp.Lim()) - 1
	page := gen.ActivityPage{Items: []gen.ActivityItem{}}
	var lastTS time.Time
	var lastID pgtype.UUID
	for rows.Next() {
		var (
			id, actorID, projID, objID                              pgtype.UUID
			recorded                                                time.Time
			evType, outcome, source                                 string
			actorName, actorRole, objType, objName, objPath, target pgtype.Text
			display, pcode, pname                                   pgtype.Text
		)
		if err := rows.Scan(&id, &recorded, &evType, &outcome, &actorID, &actorName, &actorRole, &projID, &objType, &objID,
			&objName, &objPath, &target, &source, &display, &pcode, &pname); err != nil {
			return nil, mapErr(store.MapError(err))
		}
		if len(page.Items) == size { // the probe row: there is a next page
			page.NextCursor = ptr(teamEncodeActivityCursor(lastTS, lastID))
			break
		}
		it := gen.ActivityItem{Id: gen.Uuid(id.Bytes), OccurredAt: recorded.UTC(), EventType: evType,
			Action: teamActivityAction(evType), Outcome: gen.Outcome(outcome), Channel: teamChannel(source)}
		switch {
		case display.Valid && display.String != "":
			it.Actor.DisplayName = display.String
		case actorName.Valid && actorName.String != "":
			it.Actor.DisplayName = actorName.String
		default:
			it.Actor.DisplayName = "Unknown"
		}
		if actorID.Valid {
			u := gen.Uuid(actorID.Bytes)
			it.Actor.UserId = &u
		}
		if actorRole.Valid && actorRole.String != "" {
			it.Actor.Role = ptr(actorRole.String)
		}
		o := struct {
			Id   *gen.Uuid `json:"id"`
			Name *string   `json:"name"`
			Type *string   `json:"type"`
		}{}
		if objID.Valid {
			u := gen.Uuid(objID.Bytes)
			o.Id = &u
		}
		if objName.Valid {
			o.Name = ptr(objName.String)
		}
		if objType.Valid {
			o.Type = ptr(objType.String)
		}
		it.Object = &o
		if projID.Valid {
			ref := teamProjectRef(projID, pcode.String, pname.String)
			it.Project = &ref
		}
		if objPath.Valid && objPath.String != "" {
			loc := objPath.String
			if objType.String == "file" {
				loc = path.Dir(loc)
			}
			it.Location = &loc
		}
		if target.Valid && target.String != "" {
			it.Summary = ptr("to " + target.String)
		}
		page.Items = append(page.Items, it)
		lastTS, lastID = recorded, id
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(store.MapError(err))
	}
	return gen.ListNodeActivity200JSONResponse(page), nil
}
