// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Enumerations mirroring the CHECK constraints in database.md section 5.
type (
	Outcome   string
	Severity  string
	ActorType string
	Source    string
)

const (
	OutcomeSuccess Outcome = "success"
	OutcomeFailure Outcome = "failure"
	OutcomeDenied  Outcome = "denied"
	OutcomePartial Outcome = "partial"
	OutcomeUnknown Outcome = "unknown"

	SevDebug    Severity = "debug"
	SevInfo     Severity = "info"
	SevNotice   Severity = "notice"
	SevWarning  Severity = "warning"
	SevCritical Severity = "critical"

	ActorUser      ActorType = "user"
	ActorShareLink ActorType = "share_link"
	ActorAnonymous ActorType = "anonymous"
	ActorSystem    ActorType = "system"
)

var (
	allOutcomes   = []Outcome{OutcomeSuccess, OutcomeFailure, OutcomeDenied, OutcomePartial, OutcomeUnknown}
	allSeverities = []Severity{SevDebug, SevInfo, SevNotice, SevWarning, SevCritical}
	allActors     = []ActorType{ActorUser, ActorShareLink, ActorAnonymous, ActorSystem}
	allSources    = []Source{"web", "api", "share", "sftp", "scp", "ftp", "ftps", "webdav", "worker", "system", "cli", "reconciler"}
	allCategories = []string{"auth", "account", "project", "file", "folder", "share", "admin", "security", "system", "audit"}
)

// Event field names usable in Def.RequiredFields.
const (
	FClientID      = "client_id"
	FProjectID     = "project_id"
	FObjectType    = "object_type"
	FObjectID      = "object_id"
	FObjectPath    = "object_path"
	FTargetPath    = "target_path"
	FTransferID    = "transfer_id"
	FCorrelationID = "correlation_id"
	FSourceIP      = "source_ip"
	FSessionRef    = "session_ref"
)

// Def declares one event type (audit-system.md section 2.1).
type Def struct {
	Type     string
	Category string
	// Severity is the default severity; an event may carry a higher one.
	Severity Severity
	// ClientVisible: may appear in the client activity endpoint (section 10,
	// D2 default). The endpoint additionally strips IPs and user agents.
	ClientVisible bool
	// Security marks events that feed alerting / the security dashboard.
	Security bool
	// ActorTypes lists the permitted actor_type values.
	ActorTypes []ActorType
	// Outcomes lists permitted outcomes (never empty after registration).
	Outcomes []Outcome
	// RequiredFields are event columns that must be non-empty.
	RequiredFields []string
	// RequiredMetadata keys must be present in metadata.
	RequiredMetadata []string
	// MetadataKeys is the allow-list of metadata keys (RequiredMetadata and the
	// common keys are always allowed). Other keys are rejected at write time.
	MetadataKeys []string
	// MetadataEnums restricts the value of a metadata key.
	MetadataEnums map[string][]string
}

// commonMetadata keys are accepted on every event type.
var commonMetadata = []string{"recovered", "source_ts_ns", "completeness", "reason", "count", "note", "protocol", "duration_ms"}

var categoryMetadata = map[string][]string{
	"auth":     {"method", "attempts", "window_seconds", "session_count", "target_username", "mfa", "lockout_seconds"},
	"account":  {"fields", "role", "protocols", "email_domain", "invited_by", "reason_code", "onboarding", "must_change_password", "activated"},
	"project":  {"fields", "role", "permissions", "quota_bytes", "used_bytes", "percent", "mode"},
	"file":     {"bytes", "size", "byte_range", "disposition", "checksum_sha256", "scan_result", "scanner", "version_id", "items", "range_count", "mime_type", "bytes_sent", "unverifiable", "target", "job_id", "session_id", "mode", "request_id", "signer_email", "signer_name", "signature_kind", "page", "result_node_id", "recipient_email"},
	"folder":   {"items", "permissions", "recursive"},
	"share":    {"expires_at", "permissions", "downloads", "attempts", "max_attempts", "items", "email_domain"},
	"admin":    {"fields", "role", "cidr", "rule", "action"},
	"security": {"rule", "cidr", "attempts", "window_seconds", "detail", "path_hash", "signature", "bytes", "size", "expected_size", "actual_size", "expected_checksum", "actual_checksum", "scanner", "threat", "deactivated_by", "backfilled_events", "downtime_seconds", "items", "mode", "limit", "bucket"},
	"system":   {"job", "job_id", "transport", "attempt", "bytes", "free_bytes", "threshold", "kind", "items", "version", "result", "target", "size", "partition", "channel", "backfilled_events"},
	"audit":    {"from_seq", "to_seq", "first_bad_seq", "result", "format", "filter", "partition", "path", "archive", "anchor_kind", "anchor_ref", "chain_seq", "events", "section", "retention_days", "sink", "fields"},
}

var registry = map[string]*Def{}

type opt func(*Def)

func clientVisible() opt { return func(d *Def) { d.ClientVisible = true } }
func security() opt      { return func(d *Def) { d.Security = true } }
func sev(s Severity) opt { return func(d *Def) { d.Severity = s } }
func actors(a ...ActorType) opt {
	return func(d *Def) { d.ActorTypes = a }
}
func req(f ...string) opt       { return func(d *Def) { d.RequiredFields = append(d.RequiredFields, f...) } }
func outcomes(o ...Outcome) opt { return func(d *Def) { d.Outcomes = o } }

// def registers every prefix+"."+suffix (or the bare name when prefix is "").
func def(category string, opts []opt, names ...string) {
	for _, n := range names {
		if _, dup := registry[n]; dup {
			panic("audit: duplicate event type " + n)
		}
		if !strings.HasPrefix(n, category+".") {
			panic("audit: event type " + n + " not in category " + category)
		}
		d := &Def{Type: n, Category: category, Severity: SevInfo}
		for _, o := range opts {
			o(d)
		}
		if d.ActorTypes == nil {
			d.ActorTypes = []ActorType{ActorUser, ActorSystem}
		}
		if d.Outcomes == nil {
			d.Outcomes = defaultOutcomes(n)
		}
		d.MetadataKeys = append(slices.Clone(d.MetadataKeys), categoryMetadata[category]...)
		registry[n] = d
	}
}

func defaultOutcomes(t string) []Outcome {
	switch {
	case strings.HasSuffix(t, ".started"):
		return []Outcome{OutcomeSuccess}
	case strings.HasSuffix(t, ".failed"):
		return []Outcome{OutcomeFailure, OutcomeDenied}
	case strings.HasSuffix(t, ".completed"):
		return []Outcome{OutcomeSuccess, OutcomePartial, OutcomeUnknown}
	case strings.HasSuffix(t, ".interrupted"):
		return []Outcome{OutcomePartial, OutcomeUnknown}
	}
	return slices.Clone(allOutcomes)
}

func exp(prefix string, suffixes ...string) []string {
	r := make([]string, len(suffixes))
	for i, s := range suffixes {
		r[i] = prefix + "." + s
	}
	return r
}

func cat(parts ...[]string) []string { return slices.Concat(parts...) }

func init() {
	anyActor := []ActorType{ActorUser, ActorShareLink, ActorAnonymous, ActorSystem}
	fileScope := []string{FClientID, FProjectID, FObjectPath}

	// auth
	def("auth", []opt{clientVisible(), actors(ActorUser), outcomes(OutcomeSuccess)}, "auth.login.succeeded")
	def("auth", []opt{clientVisible(), security(), sev(SevWarning), actors(ActorUser, ActorAnonymous), outcomes(OutcomeFailure, OutcomeDenied)}, "auth.login.failed")
	def("auth", []opt{actors(ActorUser, ActorSystem)}, "auth.logout", "auth.session.expired", "auth.session.revoked")
	// SFTP, FTP(S) and WebDAV connections (SFTPGo connect and disconnect hooks). The connect hook
	// runs before authentication, so its actor is anonymous.
	def("auth", []opt{actors(ActorUser, ActorAnonymous), outcomes(OutcomeSuccess)}, "auth.protocol_session.started", "auth.protocol_session.ended")
	def("auth", []opt{security(), sev(SevNotice), actors(ActorUser, ActorSystem)}, "auth.password.changed", "auth.password.reset.completed")
	def("auth", []opt{security(), sev(SevNotice), actors(ActorUser, ActorAnonymous, ActorSystem)}, "auth.password.reset.requested")
	def("auth", []opt{security(), sev(SevWarning), actors(ActorUser, ActorAnonymous, ActorSystem)}, "auth.account.locked")
	def("auth", []opt{security(), sev(SevNotice), actors(ActorUser, ActorSystem)}, "auth.account.unlocked")

	// account
	userObj := []opt{req(FObjectType, FObjectID)}
	def("account", userObj, cat(exp("account.user", "created", "updated", "activated", "suspended", "reactivated", "deactivated", "deleted"),
		exp("account.invitation", "sent", "accepted"))...)
	def("account", []opt{req(FObjectType, FObjectID), security(), sev(SevNotice)}, "account.user.role.changed", "account.user.protocols.changed", "account.user.password.reset_by_admin", "account.user.password.set_by_admin")
	registry["account.user.created"].MetadataEnums = map[string][]string{"onboarding": {"invitation", "password"}}
	def("account", []opt{req(FClientID, FObjectType, FObjectID)}, exp("account.client", "created", "updated", "suspended", "reactivated", "archived", "deleted")...)
	def("account", []opt{req(FClientID, FObjectType, FObjectID), clientVisible()}, exp("account.team.member", "invited", "updated", "suspended", "reactivated", "removed")...)
	def("account", []opt{req(FClientID), clientVisible()}, "account.team.access.changed")
	def("account", []opt{req(FClientID), security(), sev(SevNotice)}, "account.client.master.transferred")
	def("account", []opt{security(), sev(SevNotice)}, "account.admin.master.transferred")

	// project
	proj := []opt{req(FClientID, FProjectID)}
	def("project", proj, "project.created", "project.updated", "project.archived", "project.unarchived", "project.deleted", "project.purged",
		"project.grant.added", "project.grant.changed", "project.grant.revoked", "project.quota.changed", "project.quota.warning", "project.sharing.changed")

	// file
	xfer := cat(fileScope, []string{FTransferID})
	def("file", []opt{clientVisible(), actors(anyActor...), req(xfer...)},
		cat(exp("file.upload", "started", "completed", "failed", "cancelled", "abandoned"),
			exp("file.download", "started", "completed", "failed", "interrupted"))...)
	def("file", []opt{clientVisible(), actors(anyActor...), req(FClientID, FProjectID, FCorrelationID)}, exp("file.download.bulk", "started", "completed", "failed")...)
	def("file", []opt{clientVisible(), actors(anyActor...), req(fileScope...)}, "file.previewed", "file.deleted", "file.restored", "file.purged")
	def("file", []opt{clientVisible(), actors(anyActor...), req(append(slices.Clone(fileScope), FTargetPath)...)}, "file.renamed", "file.moved", "file.copied")
	def("file", []opt{clientVisible(), req(fileScope...)}, "file.version.created", "file.version.restored", "file.version.purged")
	def("file", []opt{clientVisible(), req(fileScope...)}, "file.office.opened", "file.office.saved", "file.office.save_failed",
		"file.conversion.requested", "file.conversion.completed", "file.conversion.failed")
	// PDF signing: the signer is external, so viewed, signed and declined are anonymous.
	def("file", []opt{clientVisible(), actors(anyActor...), req(fileScope...)}, "file.signature.requested", "file.signature.viewed",
		"file.signature.signed", "file.signature.declined", "file.signature.canceled")
	// Email Encrypted: whoever opens or guesses is external, so anonymous.
	def("file", []opt{clientVisible(), actors(anyActor...), req(fileScope...)}, "file.encrypted_share.requested",
		"file.encrypted_share.opened", "file.encrypted_share.revoked")
	def("file", []opt{clientVisible(), security(), sev(SevWarning), actors(anyActor...), req(fileScope...),
		outcomes(OutcomeDenied, OutcomeFailure)}, "file.encrypted_share.failed")
	def("file", []opt{req(fileScope...), actors(ActorSystem)}, "file.scan.completed", "file.scan.skipped")
	def("file", []opt{req(fileScope...), security(), sev(SevWarning), actors(ActorUser)}, "file.download.override_scan")
	def("file", []opt{req(fileScope...), sev(SevNotice), actors(ActorSystem)}, "file.change.detected")

	// folder
	fold := []opt{clientVisible(), actors(ActorUser, ActorShareLink, ActorSystem), req(fileScope...)}
	def("folder", fold, exp("folder", "created", "deleted", "restored", "renamed", "moved", "copied", "permissions.changed")...)
	// moved/renamed/copied also need target_path
	for _, t := range []string{"folder.renamed", "folder.moved", "folder.copied"} {
		registry[t].RequiredFields = append(registry[t].RequiredFields, FTargetPath)
	}

	// share
	shareObj := []opt{req(FObjectType, FObjectID)}
	def("share", shareObj, "share.link.created", "share.link.updated", "share.link.revoked")
	def("share", []opt{req(FObjectType, FObjectID), actors(ActorSystem)}, "share.link.expired")
	def("share", []opt{req(FObjectType, FObjectID), actors(ActorShareLink, ActorAnonymous, ActorUser)}, "share.link.accessed")
	def("share", []opt{req(FObjectType, FObjectID), security(), sev(SevWarning), actors(ActorShareLink, ActorAnonymous)}, "share.password.failed", "share.link.locked", "share.email_otp.failed")
	def("share", []opt{req(FObjectType, FObjectID), actors(ActorShareLink, ActorAnonymous)}, "share.email_otp.sent", "share.email_otp.verified")

	// admin
	def("admin", []opt{security(), sev(SevNotice)}, "admin.settings.changed")
	registry["admin.settings.changed"].RequiredMetadata = []string{"section"}
	registry["admin.settings.changed"].MetadataEnums = map[string][]string{"section": {"protocols", "security", "upload", "email", "storage", "retention", "antivirus", "backup", "session", "audit", "transport", "sharing"}}
	def("admin", []opt{sev(SevNotice)}, "admin.branding.changed")
	def("admin", []opt{security(), sev(SevNotice)}, "admin.staff_role.created", "admin.staff_role.changed", "admin.staff_role.deleted", "admin.ip_rule.changed")

	// security
	sc := []opt{security(), actors(anyActor...), sev(SevWarning)}
	def("security", sc, "security.access.denied", "security.path.invalid", "security.path.traversal_attempt", "security.ratelimit.triggered",
		"security.ip.blocked", "security.file.released", "security.sftpgo.drift_detected", "security.symlink.detected", "security.hook.rejected", "security.suspicious_activity")
	def("security", sc, "security.auth.failures.aggregated")
	registry["security.auth.failures.aggregated"].RequiredMetadata = []string{"count"}
	def("security", []opt{security(), actors(anyActor...), sev(SevCritical)}, "security.malware.detected", "security.file.quarantined", "security.integrity.mismatch", "security.kill_switch.activated")
	def("security", []opt{security(), actors(ActorSystem, ActorUser), sev(SevNotice)}, "security.kill_switch.deactivated")
	def("security", []opt{security(), actors(ActorSystem), sev(SevWarning)}, "security.insecure_transport")
	def("security", sc, "security.weak_password_bootstrap")
	registry["security.access.denied"].Outcomes = []Outcome{OutcomeDenied}

	// system
	sysOpts := []opt{actors(ActorSystem)}
	def("system", sysOpts, cat(exp("system.job", "started", "completed", "failed"), exp("system.backup", "completed", "failed"),
		exp("system.notification", "sent", "failed"), []string{"system.trash.purged", "system.versions.purged", "system.sftpgo.resynced", "system.startup", "system.shutdown", "system.restore.reconciled"})...)
	def("system", []opt{actors(ActorSystem), sev(SevWarning)}, "system.disk.low")
	registry["system.startup"].RequiredMetadata = []string{"transport"}

	// audit
	def("audit", []opt{security(), sev(SevNotice), actors(ActorUser)}, "audit.accessed", "audit.exported", "audit.settings.changed")
	def("audit", []opt{actors(ActorUser, ActorSystem)}, "audit.verification.completed")
	def("audit", []opt{actors(ActorSystem)}, "audit.checkpoint.anchored", "audit.archive.created")
	def("audit", []opt{security(), sev(SevNotice), actors(ActorSystem)}, "audit.partition.dropped")

	for _, d := range registry {
		sort.Strings(d.MetadataKeys)
	}
}

// reservedPrefixes are catalogue families the doc reserves but does not define
// (MFA deferred, D3). They are deliberately NOT registered: events of these
// types are rejected until the catalogue is extended.
var reservedPrefixes = []string{"auth.mfa.", "auth.app_password."}

// IsReserved reports whether t belongs to a reserved, not-yet-defined family.
func IsReserved(t string) bool {
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// Lookup returns a deep copy of the declaration of event type t.
func Lookup(t string) (Def, bool) {
	d, ok := registry[t]
	if !ok {
		return Def{}, false
	}
	return d.clone(), true
}

func (d *Def) clone() Def {
	c := *d
	c.ActorTypes = slices.Clone(d.ActorTypes)
	c.Outcomes = slices.Clone(d.Outcomes)
	c.RequiredFields = slices.Clone(d.RequiredFields)
	c.RequiredMetadata = slices.Clone(d.RequiredMetadata)
	c.MetadataKeys = slices.Clone(d.MetadataKeys)
	if d.MetadataEnums != nil {
		c.MetadataEnums = make(map[string][]string, len(d.MetadataEnums))
		for k, v := range d.MetadataEnums {
			c.MetadataEnums[k] = slices.Clone(v)
		}
	}
	return c
}

// MustRegistered returns the declaration of t and panics if t is not in the
// catalogue. Intended for package-level declarations of routes, hooks, jobs and
// CLI commands so that a CI test can enumerate them and fail on unknown types.
func MustRegistered(t string) Def {
	d, ok := Lookup(t)
	if !ok {
		panic(fmt.Sprintf("audit: event type %q is not in the catalogue", t))
	}
	return d
}

// Types returns every registered event type, sorted.
func Types() []string {
	r := make([]string, 0, len(registry))
	for t := range registry {
		r = append(r, t)
	}
	sort.Strings(r)
	return r
}

// Defs returns every declaration, sorted by type.
func Defs() []Def {
	ts := Types()
	r := make([]Def, len(ts))
	for i, t := range ts {
		r[i] = registry[t].clone()
	}
	return r
}

func (d Def) allowsMetadata(k string) bool {
	return slices.Contains(commonMetadata, k) || slices.Contains(d.RequiredMetadata, k) || slices.Contains(d.MetadataKeys, k)
}
