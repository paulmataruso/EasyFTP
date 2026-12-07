// SPDX-License-Identifier: AGPL-3.0-only

// Package authzstore is the PostgreSQL implementation of authz.Store.
package authzstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Store loads authz snapshots. It needs only a pool (or any sqlc.DBTX).
type Store struct{ q *sqlc.Queries }

var _ authz.Store = (*Store)(nil)

// New builds a Store on a pool, connection or transaction.
func New(db sqlc.DBTX) *Store { return &Store{q: store.Queries(db)} }

// LoadSnapshot reads the subject, client, project, grants, the subject's member
// access, folder rules and the global sharing switch in a single statement
// (one round trip; a single statement sees one MVCC snapshot, so no explicit
// REPEATABLE READ transaction is needed). A missing or malformed user or
// project id yields authz.ErrNotFound.
func (s *Store) LoadSnapshot(ctx context.Context, userID, projectID string) (authz.Snapshot, error) {
	uid, err := ids.Parse(userID)
	if err != nil {
		return authz.Snapshot{}, authz.ErrNotFound
	}
	pid, err := ids.Parse(projectID)
	if err != nil {
		return authz.Snapshot{}, authz.ErrNotFound
	}
	row, err := s.q.LoadAuthzSnapshot(ctx, sqlc.LoadAuthzSnapshotParams{UserID: uid, ProjectID: pid})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return authz.Snapshot{}, authz.ErrNotFound
		}
		return authz.Snapshot{}, err
	}
	snap, err := decode(row)
	if err != nil {
		return authz.Snapshot{}, fmt.Errorf("authzstore: decode snapshot: %w", err)
	}
	return snap, nil
}

type jUser struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"display_name"`
	Kind             string   `json:"kind"`
	Status           string   `json:"status"`
	ClientID         *string  `json:"client_id"`
	ClientRole       *string  `json:"client_role"`
	MemberAccessMode *string  `json:"member_access_mode"`
	Capabilities     []string `json:"capabilities"`
}

type jClient struct {
	ID, Name, Status string
}

type jProject struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	ArchivedMode   string `json:"archived_mode"`
	SharingEnabled bool   `json:"sharing_enabled"`
}

type jGrant struct {
	ID            string     `json:"id"`
	ProjectID     string     `json:"project_id"`
	PrincipalType string     `json:"principal_type"`
	PrincipalID   string     `json:"principal_id"`
	Profile       string     `json:"profile"`
	Permissions   []string   `json:"permissions"`
	CanShare      bool       `json:"can_share"`
	ExpiresAt     *time.Time `json:"expires_at"`
	CreatedBy     string     `json:"created_by"`
	RevokedAt     *time.Time `json:"revoked_at"`
}

type jAccess struct {
	UserID      string     `json:"user_id"`
	ProjectID   string     `json:"project_id"`
	Profile     string     `json:"profile"`
	Permissions []string   `json:"permissions"`
	CreatedBy   string     `json:"created_by"`
	RevokedAt   *time.Time `json:"revoked_at"`
}

type jRule struct {
	ID            string   `json:"id"`
	ProjectID     string   `json:"project_id"`
	Path          string   `json:"path"`
	Audience      string   `json:"audience"`
	PrincipalType *string  `json:"principal_type"`
	PrincipalID   *string  `json:"principal_id"`
	Allowed       []string `json:"allowed"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Revision is the access revision (migration 00025). Read it BEFORE loading
// anything it is meant to key.
func (s *Store) Revision(ctx context.Context) (int64, error) { return s.q.GetAccessRev(ctx) }

// LoadSnapshots loads the snapshots of one user for many projects in ONE
// statement. Projects that do not exist are absent from the result; a missing
// user yields an empty map.
func (s *Store) LoadSnapshots(ctx context.Context, userID string, projectIDs []string) (map[string]authz.Snapshot, error) {
	out := map[string]authz.Snapshot{}
	uid, err := ids.Parse(userID)
	if err != nil || len(projectIDs) == 0 {
		return out, nil
	}
	pids := make([]pgtype.UUID, 0, len(projectIDs))
	for _, p := range projectIDs {
		if id, err := ids.Parse(p); err == nil {
			pids = append(pids, id)
		}
	}
	rows, err := s.q.LoadAuthzSnapshotsBatch(ctx, sqlc.LoadAuthzSnapshotsBatchParams{UserID: uid, ProjectIds: pids})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		snap, err := decode(sqlc.LoadAuthzSnapshotRow{Subject: r.Subject, Client: r.Client, Project: r.Project,
			Grants: r.Grants, MemberAccess: r.MemberAccess, Rules: r.Rules, SharingEnabled: r.SharingEnabled})
		if err != nil {
			return nil, fmt.Errorf("authzstore: decode snapshot: %w", err)
		}
		out[ids.String(r.ProjectID)] = snap
	}
	return out, nil
}

func decode(r sqlc.LoadAuthzSnapshotRow) (authz.Snapshot, error) {
	var (
		u      jUser
		c      *jClient
		p      jProject
		grants []jGrant
		access []jAccess
		rules  []jRule
	)
	if err := json.Unmarshal(r.Subject, &u); err != nil {
		return authz.Snapshot{}, err
	}
	if r.Client != nil {
		if err := json.Unmarshal(r.Client, &c); err != nil {
			return authz.Snapshot{}, err
		}
	}
	for _, x := range []struct {
		raw []byte
		dst any
	}{{r.Project, &p}, {r.Grants, &grants}, {r.MemberAccess, &access}, {r.Rules, &rules}} {
		if err := json.Unmarshal(x.raw, x.dst); err != nil {
			return authz.Snapshot{}, err
		}
	}

	user := authz.User{
		ID: u.ID, DisplayName: u.DisplayName,
		Kind: authz.UserKind(u.Kind), Status: authz.UserStatus(u.Status),
		ClientID: str(u.ClientID), ClientRole: authz.ClientRole(str(u.ClientRole)),
		MemberAccessMode: authz.MemberAccessMode(str(u.MemberAccessMode)),
	}
	for _, cp := range u.Capabilities {
		user.Capabilities = append(user.Capabilities, authz.Capability(cp))
	}
	snap := authz.Snapshot{
		Subject: authz.Subject{User: user},
		Project: authz.Project{ID: p.ID, Status: authz.ProjectStatus(p.Status),
			ArchivedMode: authz.ArchivedMode(p.ArchivedMode), SharingEnabled: p.SharingEnabled},
		SharingEnabled: r.SharingEnabled,
	}
	if c != nil {
		snap.Subject.Client = &authz.Client{ID: c.ID, Name: c.Name, Status: authz.ClientStatus(c.Status)}
	}
	for _, g := range grants {
		snap.Grants = append(snap.Grants, authz.Grant{
			ID: g.ID, ProjectID: g.ProjectID, PrincipalType: authz.PrincipalType(g.PrincipalType),
			PrincipalID: g.PrincipalID, Profile: authz.Profile(g.Profile), Permissions: g.Permissions,
			CanShare: g.CanShare, ExpiresAt: g.ExpiresAt, CreatedBy: g.CreatedBy, RevokedAt: g.RevokedAt,
		})
	}
	for _, a := range access {
		snap.MemberAccess = append(snap.MemberAccess, authz.MemberAccess{
			UserID: a.UserID, ProjectID: a.ProjectID, Profile: authz.Profile(a.Profile),
			Permissions: a.Permissions, CreatedBy: a.CreatedBy, RevokedAt: a.RevokedAt,
		})
	}
	for _, fr := range rules {
		snap.Rules = append(snap.Rules, authz.FolderRule{
			ID: fr.ID, ProjectID: fr.ProjectID, Path: fr.Path, Audience: authz.Audience(fr.Audience),
			PrincipalType: authz.PrincipalType(str(fr.PrincipalType)), PrincipalID: str(fr.PrincipalID),
			Allowed: fr.Allowed,
		})
	}
	return snap, nil
}
