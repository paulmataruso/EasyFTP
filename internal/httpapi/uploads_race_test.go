// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"sync"
	"testing"
)

// Uploading a folder sends its files in parallel; each upload creates the
// missing folders of its path. The ones that lose the race to create the same
// folder must use it, not fail with name_conflict.
func TestUploadsEnsureDirsParallel(t *testing.T) {
	u := uploadsSetup(t)
	ctx := context.Background()
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = upEnsureDirs(ctx, u.svc, u.adminActor(), u.pFull.ID, "/Closeout/Warranties")
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
	}
	for _, p := range []string{"/Closeout", "/Closeout/Warranties"} {
		node, err := u.svc.GetByPath(ctx, u.pFull.ID, p)
		if err != nil || node.Kind != "dir" {
			t.Fatalf("%s: %+v %v", p, node, err)
		}
	}
	var dirs int
	if err := u.pool.QueryRow(ctx, "SELECT count(*) FROM app.file_nodes WHERE project_id = $1 AND kind = 'dir'", u.pFull.ID).Scan(&dirs); err != nil {
		t.Fatal(err)
	}
	if dirs != 2 {
		t.Fatalf("want 2 folders, got %d", dirs)
	}
}
