// SPDX-License-Identifier: AGPL-3.0-only

package capture

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// PGResolver resolves users and projects with direct queries. The inputs come
// from SFTPGo, so the username is matched case-insensitively (citext) and the
// storage key must be a UUID (ProjectOf guarantees it).
type PGResolver struct {
	DB interface {
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	}
}

// User implements Resolver.
func (p PGResolver) User(ctx context.Context, username string) (*UserInfo, error) {
	var u UserInfo
	var clientID, clientRole, staffRole *string
	err := p.DB.QueryRow(ctx, `SELECT u.id::text, u.username::text, u.kind, u.client_id::text, u.client_role, sr.name
		FROM app.users u LEFT JOIN app.staff_roles sr ON sr.id = u.staff_role_id
		WHERE u.username = $1`, strings.TrimSpace(username)).Scan(&u.ID, &u.Username, &u.Kind, &clientID, &clientRole, &staffRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnknownUser
	}
	if err != nil {
		return nil, err
	}
	if clientID != nil {
		u.ClientID = *clientID
	}
	switch u.Kind {
	case "admin":
		u.Role = "portal_admin"
	case "staff":
		if staffRole != nil {
			u.Role = "staff:" + *staffRole
		}
	case "client":
		if clientRole != nil && *clientRole == "master" {
			u.Role = "client_master"
		} else {
			u.Role = "client_member"
		}
	}
	return &u, nil
}

// ProjectByStorageKey implements Resolver.
func (p PGResolver) ProjectByStorageKey(ctx context.Context, key string) (*ProjectInfo, error) {
	var pi ProjectInfo
	err := p.DB.QueryRow(ctx, `SELECT id::text, primary_client_id::text FROM app.projects WHERE storage_key = $1::uuid`, key).Scan(&pi.ID, &pi.ClientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnknownProject
	}
	if err != nil {
		return nil, err
	}
	return &pi, nil
}
