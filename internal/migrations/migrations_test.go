// SPDX-License-Identifier: AGPL-3.0-only

package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestLatestMatchesFiles(t *testing.T) {
	got, err := Latest()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := fs.ReadDir(embedded, "sql")
	if got != int64(len(entries)) {
		t.Fatalf("latest %d with %d files (versions must be contiguous)", got, len(entries))
	}
}

func TestEveryMigrationHasUpAndDown(t *testing.T) {
	entries, _ := fs.ReadDir(embedded, "sql")
	for _, e := range entries {
		b, _ := fs.ReadFile(embedded, "sql/"+e.Name())
		s := string(b)
		if !strings.Contains(s, "-- +goose Up") || !strings.Contains(s, "-- +goose Down") {
			t.Errorf("%s lacks Up or Down", e.Name())
		}
		if strings.Contains(strings.ToUpper(s), "CREATE EXTENSION") {
			t.Errorf("%s creates an extension (needs superuser)", e.Name())
		}
	}
}
