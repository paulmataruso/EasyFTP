// SPDX-License-Identifier: AGPL-3.0-only

package authz

import "time"

// ReasonCode is a structured explanation; the UI phrases it.
type ReasonCode string

const (
	// Denials.
	ReasonInvalidPath    ReasonCode = "invalid_path"
	ReasonNoSuchProject  ReasonCode = "no_such_project"
	ReasonUserInactive   ReasonCode = "user_inactive"   // invited, suspended, deactivated
	ReasonClientInactive ReasonCode = "client_inactive" // client suspended or archived
	ReasonProjectDeleted ReasonCode = "project_deleted"
	ReasonArchivedHidden ReasonCode = "archived_hidden"
	ReasonNoGrant        ReasonCode = "no_active_grant"
	ReasonRoleInvalid    ReasonCode = "client_role_invalid"
	// Grants (Permissions = what the grant's profile gives).
	ReasonAccessAll    ReasonCode = "access_all" // admin or staff with files.access_all
	ReasonClientGrant  ReasonCode = "client_grant"
	ReasonDirectGrant  ReasonCode = "direct_grant"
	ReasonGrantExpired ReasonCode = "grant_expired"
	ReasonGrantRevoked ReasonCode = "grant_revoked"
	// Member access.
	ReasonMemberAllProjects ReasonCode = "member_all_client_projects"
	ReasonMemberSelected    ReasonCode = "member_selected" // Profile/SetBy; Removed = narrowed off the ceiling
	ReasonMemberNotSelected ReasonCode = "member_not_selected"
	// Narrowing.
	ReasonFolderRule       ReasonCode = "folder_rule" // RuleID/RulePath; Removed
	ReasonArchivedReadOnly ReasonCode = "archived_read_only"
	// Sharing (D8).
	ReasonShareGlobalOff     ReasonCode = "share_global_off"
	ReasonShareProjectOff    ReasonCode = "share_project_off"
	ReasonShareWithheld      ReasonCode = "share_withheld_by_grant" // can_share = false
	ReasonShareNeedsDownload ReasonCode = "share_needs_download"
)

// Reason is one step in a decision.
type Reason struct {
	Code        ReasonCode
	GrantID     string
	Profile     Profile
	Permissions PermSet // permissions this step provides or leaves
	Removed     PermSet // permissions this step took away
	SetBy       string  // user id that created the grant or member access
	RuleID      string
	RulePath    string
	ExpiresAt   *time.Time
	RevokedAt   *time.Time
}

// Decision is the result of Evaluate.
type Decision struct {
	Path        string  // normalised
	Permissions PermSet // effective at Path
	Reasons     []Reason
	// ValidUntil is the earliest expiry among the grants that contribute
	// access, or nil. Caches (e.g. SFTPGo user definitions) must not outlive it.
	ValidUntil *time.Time
}

// Visible reports whether the subject has any permission at all. When false
// the caller answers 404, never 403.
func (d Decision) Visible() bool { return !d.Permissions.Empty() }

// Has reports whether every permission in p is allowed.
func (d Decision) Has(p PermSet) bool { return d.Permissions.Has(p) }

// Require returns nil if p is allowed, ErrNotFound if the subject has no
// access at all here (I3), otherwise ErrForbidden.
func (d Decision) Require(p PermSet) error {
	switch {
	case d.Permissions.Empty():
		return ErrNotFound
	case !d.Permissions.Has(p):
		return ErrForbidden
	}
	return nil
}

// CanShare reports the share permission (D8).
func (d Decision) CanShare() bool { return d.Permissions.Has(PermShare) }

func (d *Decision) add(r Reason) { d.Reasons = append(d.Reasons, r) }

// Has reports whether a reason with code c is present.
func (d Decision) HasReason(c ReasonCode) bool {
	for _, r := range d.Reasons {
		if r.Code == c {
			return true
		}
	}
	return false
}
