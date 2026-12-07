// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"context"
	"errors"
	"time"
)

// Store is implemented by the SQL layer. LoadSnapshot returns the subject,
// project, the project's grants, the subject's member access, the project's
// folder rules and the global sharing switch. It returns ErrNotFound if the
// user or project does not exist.
type Store interface {
	LoadSnapshot(ctx context.Context, userID, projectID string) (Snapshot, error)
}

// Authorizer evaluates decisions against a Store.
type Authorizer struct{ Store Store }

// Effective loads a snapshot and evaluates it. A missing user or project is a
// denied decision (Visible() == false), not an error, so callers answer 404
// uniformly (I3). Store failures are returned and must be treated as deny.
func (a Authorizer) Effective(ctx context.Context, userID, projectID, path string, now time.Time) (Decision, error) {
	snap, err := a.Store.LoadSnapshot(ctx, userID, projectID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			var d Decision
			d.Path = path
			d.add(Reason{Code: ReasonNoSuchProject})
			return d, nil
		}
		return Decision{}, err
	}
	return Evaluate(snap, path, now), nil
}

// Require evaluates and checks one permission: nil, ErrNotFound or ErrForbidden.
// For rename/move or copy, call it for both source and destination paths.
func (a Authorizer) Require(ctx context.Context, userID, projectID, path string, p PermSet, now time.Time) error {
	d, err := a.Effective(ctx, userID, projectID, path, now)
	if err != nil {
		return err
	}
	return d.Require(p)
}
