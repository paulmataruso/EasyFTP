// SPDX-License-Identifier: AGPL-3.0-only

package auditcfg

import (
	"context"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultsAreTheDocumentedOnes(t *testing.T) {
	s, err := Load(context.Background(), nil, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.RetentionYears != 7 || s.OnlineMonths != 24 || s.PartitionsAhead != 12 || s.CheckpointEvents != 1000 || s.CheckpointSeconds != 60 ||
		len(s.AnchorSinks) != 1 || s.AnchorSinks[0] != "file" || s.ArchiveDir != "/srv/easyftp/audit-archive" ||
		s.AnchorFile != "/srv/easyftp/audit-archive/anchors.jsonl" {
		t.Fatalf("%+v", s)
	}
}

func TestEnvOverridesAndValidation(t *testing.T) {
	s, err := Load(context.Background(), nil, env(map[string]string{
		"EASYFTP_AUDIT_RETENTION_YEARS": "10", "EASYFTP_AUDIT_ANCHOR_SINKS": "file, webhook",
		"EASYFTP_AUDIT_WEBHOOK_URL": "https://siem.example/ingest", "EASYFTP_AUDIT_WEBHOOK_TOKEN": "t",
		"EASYFTP_AUDIT_ARCHIVE_DIR": "/data/a"}))
	if err != nil || s.RetentionYears != 10 || len(s.AnchorSinks) != 2 || s.WebhookToken != "t" || s.AnchorFile != "/data/a/anchors.jsonl" {
		t.Fatalf("%+v %v", s, err)
	}
	for name, m := range map[string]map[string]string{
		"webhook without url": {"EASYFTP_AUDIT_ANCHOR_SINKS": "webhook"},
		"unknown sink":        {"EASYFTP_AUDIT_ANCHOR_SINKS": "s3"},
		"bad number":          {"EASYFTP_AUDIT_ONLINE_MONTHS": "x"},
		"online > retention":  {"EASYFTP_AUDIT_RETENTION_YEARS": "1", "EASYFTP_AUDIT_ONLINE_MONTHS": "24"},
		"no sinks":            {"EASYFTP_AUDIT_ANCHOR_SINKS": ","},
	} {
		if _, err := Load(context.Background(), nil, env(m)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load(context.Background(), nil, env(map[string]string{"EASYFTP_AUDIT_WEBHOOK_URL": "https://x"})); err != nil {
		t.Fatal(err)
	}
	if err := (&Settings{}).Validate(); err == nil || !strings.Contains(err.Error(), "retention_years") {
		t.Fatal(err)
	}
}
