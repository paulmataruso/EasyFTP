// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// DBPerms evaluates permissions from the database.
func DBPerms(db sqlc.DBTX, a authz.Authorizer) PermsFunc {
	q := sqlc.New(db)
	return func(ctx context.Context, userID, projectID, path string) (Grant, error) {
		id, err := ids.Parse(userID)
		if err != nil {
			return Grant{}, nil
		}
		u, err := q.GetUserWithRole(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return Grant{}, nil
		}
		if err != nil {
			return Grant{}, err
		}
		if u.Status != "active" {
			return Grant{Username: u.Username}, nil // no permissions; still named in audit events
		}
		d, err := a.Effective(ctx, userID, projectID, path, time.Now())
		if err != nil {
			return Grant{}, err
		}
		return Grant{Perms: d.Permissions, Username: u.Username}, nil
	}
}
