// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"context"
	"errors"
	"testing"
)

type fakeStore struct {
	snap Snapshot
	err  error
}

func (f fakeStore) LoadSnapshot(_ context.Context, userID, projectID string) (Snapshot, error) {
	return f.snap, f.err
}

func TestAuthorizer(t *testing.T) {
	ctx := context.Background()
	a := Authorizer{Store: fakeStore{snap: snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileReadOnly))}}
	d, err := a.Effective(ctx, "dana", pj, "/x", t0)
	if err != nil || d.Permissions != readOnly|PermShare || d.Path != "/x" {
		t.Fatalf("%v %v", d, err)
	}
	if err := a.Require(ctx, "dana", pj, "/x", PermDownload, t0); err != nil {
		t.Error(err)
	}
	if err := a.Require(ctx, "dana", pj, "/x", PermUpload, t0); !errors.Is(err, ErrForbidden) {
		t.Error(err)
	}
	nf := Authorizer{Store: fakeStore{err: ErrNotFound}}
	d, err = nf.Effective(ctx, "dana", "nope", "/", t0)
	if err != nil || d.Visible() || !d.HasReason(ReasonNoSuchProject) {
		t.Errorf("%v %v", d, err)
	}
	if err := nf.Require(ctx, "dana", "nope", "/", PermList, t0); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	boom := errors.New("db down")
	bad := Authorizer{Store: fakeStore{err: boom}}
	d, err = bad.Effective(ctx, "dana", pj, "/", t0)
	if !errors.Is(err, boom) || d.Visible() {
		t.Errorf("%v %v", d, err)
	}
	if err := bad.Require(ctx, "dana", pj, "/", PermList, t0); !errors.Is(err, boom) {
		t.Error(err)
	}
}
