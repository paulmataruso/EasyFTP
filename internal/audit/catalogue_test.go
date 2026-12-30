// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"strings"
	"testing"
)

// Every type literally listed in audit-system.md section 2.1.
var docTypes = strings.Fields(`
auth.protocol_session.started auth.protocol_session.ended auth.login.succeeded auth.login.failed auth.logout auth.session.expired auth.session.revoked auth.password.changed
auth.password.reset.requested auth.password.reset.completed auth.account.locked auth.account.unlocked
account.user.created account.user.updated account.user.activated account.user.suspended account.user.reactivated
account.user.deactivated account.user.deleted account.user.role.changed account.user.protocols.changed
account.user.password.reset_by_admin account.user.password.set_by_admin account.invitation.sent account.invitation.accepted account.client.created
account.client.updated account.client.suspended account.client.reactivated account.client.archived account.client.deleted
account.team.member.invited account.team.member.updated account.team.member.suspended account.team.member.reactivated
account.team.member.removed account.team.access.changed account.client.master.transferred account.admin.master.transferred
project.created project.updated project.archived project.unarchived project.deleted project.purged project.grant.added
project.grant.changed project.grant.revoked project.quota.changed project.quota.warning project.sharing.changed
file.upload.started file.upload.completed file.upload.failed file.upload.cancelled file.upload.abandoned
file.download.started file.download.completed file.download.failed file.download.interrupted
file.download.bulk.started file.download.bulk.completed file.download.bulk.failed file.previewed file.deleted
file.restored file.purged file.renamed file.moved file.copied file.version.created file.version.restored
file.version.purged file.office.opened file.office.saved file.office.save_failed
file.conversion.requested file.conversion.completed file.conversion.failed
file.signature.requested file.signature.viewed file.signature.signed file.signature.declined file.signature.canceled
file.encrypted_share.requested file.encrypted_share.opened file.encrypted_share.revoked file.encrypted_share.failed
file.scan.completed file.scan.skipped file.download.override_scan file.change.detected
folder.created folder.deleted folder.restored folder.renamed folder.moved folder.copied folder.permissions.changed
share.link.created share.link.updated share.link.revoked share.link.expired share.link.accessed share.password.failed
share.link.locked share.email_otp.sent share.email_otp.verified share.email_otp.failed
admin.settings.changed admin.branding.changed admin.staff_role.created admin.staff_role.changed admin.staff_role.deleted admin.ip_rule.changed
security.access.denied security.path.invalid security.path.traversal_attempt security.auth.failures.aggregated
security.ratelimit.triggered security.ip.blocked security.malware.detected security.file.quarantined security.file.released
security.sftpgo.drift_detected security.insecure_transport security.weak_password_bootstrap security.symlink.detected security.integrity.mismatch
security.hook.rejected security.suspicious_activity security.kill_switch.activated security.kill_switch.deactivated
system.job.started system.job.completed system.job.failed system.trash.purged system.versions.purged
system.backup.completed system.backup.failed system.notification.sent system.notification.failed system.sftpgo.resynced
system.startup system.shutdown system.restore.reconciled system.disk.low
audit.accessed audit.exported audit.verification.completed audit.checkpoint.anchored audit.archive.created
audit.partition.dropped audit.settings.changed`)

func TestCatalogueCoversDoc(t *testing.T) {
	seen := map[string]bool{}
	for _, ty := range docTypes {
		if seen[ty] {
			t.Errorf("test list duplicates %s", ty)
		}
		seen[ty] = true
		d, ok := Lookup(ty)
		if !ok {
			t.Errorf("%s missing from catalogue", ty)
			continue
		}
		if !strings.HasPrefix(ty, d.Category+".") || len(d.ActorTypes) == 0 || len(d.Outcomes) == 0 || d.Severity == "" {
			t.Errorf("%s: incomplete def %+v", ty, d)
		}
	}
	for _, ty := range Types() {
		if !seen[ty] {
			t.Errorf("catalogue has %s which the doc does not list", ty)
		}
	}
	if len(Types()) != len(docTypes) {
		t.Errorf("%d registered vs %d documented", len(Types()), len(docTypes))
	}
}

func TestReservedAndMustRegistered(t *testing.T) {
	for _, r := range []string{"auth.mfa.enrolled", "auth.app_password.created"} {
		if !IsReserved(r) {
			t.Errorf("%s not reserved", r)
		}
		if _, ok := Lookup(r); ok {
			t.Errorf("%s must not be registered", r)
		}
	}
	if d := MustRegistered("file.upload.completed"); d.Category != "file" || !d.ClientVisible {
		t.Errorf("bad def %+v", d)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("MustRegistered did not panic")
		}
	}()
	MustRegistered("nope.nothing.here")
}

func TestLookupReturnsCopy(t *testing.T) {
	d, _ := Lookup("file.upload.started")
	d.RequiredFields[0] = "hacked"
	d2, _ := Lookup("file.upload.started")
	if d2.RequiredFields[0] == "hacked" {
		t.Fatal("Lookup leaked internal slices")
	}
}

func TestSecurityAndClientFlags(t *testing.T) {
	for _, ty := range Types() {
		d, _ := Lookup(ty)
		if strings.HasPrefix(ty, "security.") && !d.Security {
			t.Errorf("%s must be security relevant", ty)
		}
		if strings.HasPrefix(ty, "security.") || strings.HasPrefix(ty, "admin.") || strings.HasPrefix(ty, "audit.") || strings.HasPrefix(ty, "system.") {
			if d.ClientVisible {
				t.Errorf("%s must never be client visible", ty)
			}
		}
	}
	if d, _ := Lookup("auth.login.failed"); !d.Security || !d.ClientVisible {
		t.Error("login failed flags")
	}
}

func TestSettingsChangedSectionEnum(t *testing.T) {
	d, ok := Lookup("admin.settings.changed")
	if !ok {
		t.Fatal("admin.settings.changed missing")
	}
	// Every settings section of the API must be an allowed value.
	for _, sec := range []string{"protocols", "transport", "security", "session", "upload", "email", "storage", "retention", "antivirus", "sharing", "backup", "audit"} {
		found := false
		for _, v := range d.MetadataEnums["section"] {
			found = found || v == sec
		}
		if !found {
			t.Errorf("section %q not in the enum", sec)
		}
	}
}
