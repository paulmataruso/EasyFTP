// SPDX-License-Identifier: AGPL-3.0-only

package authzstore

import (
	"context"
	"sync"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const cachedMax = 4096

// Cached is an authz.Store for the SFTPGo hooks: it keeps loaded snapshots in
// memory keyed by (user, project) and the access revision (migration 00025),
// which moves, atomically with the change, on every write to a user, client,
// role, project, grant, member access, folder rule, ip rule or setting.
//
// Every LoadSnapshot reads the revision first (one cheap statement), so an
// entry is only served while no such change has committed since the revision
// it was loaded under: a revoked grant is never served after the revision
// moves. Snapshots carry no clock; expiry (grant expires_at) is applied by
// authz.Evaluate with the caller's "now", so it stays exact. Entries are
// shared and must be treated as read-only (Evaluate does).
type Cached struct {
	s *Store

	mu sync.Mutex
	m  map[[2]string]cachedSnap
}

type cachedSnap struct {
	rev  int64
	snap authz.Snapshot
}

var _ authz.Store = (*Cached)(nil)

// NewCached builds a revision-keyed cache on a pool or connection.
func NewCached(db sqlc.DBTX) *Cached { return &Cached{s: New(db), m: map[[2]string]cachedSnap{}} }

// LoadSnapshot implements authz.Store.
func (c *Cached) LoadSnapshot(ctx context.Context, userID, projectID string) (authz.Snapshot, error) {
	rev, err := c.s.Revision(ctx)
	if err != nil {
		return authz.Snapshot{}, err
	}
	k := [2]string{userID, projectID}
	c.mu.Lock()
	e, ok := c.m[k]
	c.mu.Unlock()
	if ok && e.rev == rev {
		return e.snap, nil
	}
	snap, err := c.s.LoadSnapshot(ctx, userID, projectID)
	if err != nil {
		return authz.Snapshot{}, err
	}
	c.mu.Lock()
	if len(c.m) >= cachedMax {
		c.m = map[[2]string]cachedSnap{}
	}
	c.m[k] = cachedSnap{rev: rev, snap: snap}
	c.mu.Unlock()
	return snap, nil
}
