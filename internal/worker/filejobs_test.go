// SPDX-License-Identifier: AGPL-3.0-only

package worker

import "testing"

func TestFileJobsRegistration(t *testing.T) {
	names := func(f *FileJobs) map[string]bool {
		m := map[string]bool{}
		for _, j := range f.Jobs() {
			if j.Interval <= 0 || j.Run == nil {
				t.Fatalf("job %s malformed", j.Name)
			}
			m[j.Name] = true
		}
		return m
	}
	base := names(&FileJobs{})
	for _, n := range []string{"trash_purge", "versions_purge", "quarantine_purge"} {
		if !base[n] {
			t.Errorf("missing %s", n)
		}
	}
	if base["file_scan"] || base["index_reconcile"] {
		t.Error("optional jobs registered without their dependencies")
	}
}
