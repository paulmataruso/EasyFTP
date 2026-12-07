// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"fmt"
	"slices"
)

// Capability is a named action right (permissions.md section 2).
type Capability string

// Company-side capabilities.
const (
	CapClientsView          Capability = "clients.view"
	CapClientsManage        Capability = "clients.manage"
	CapUsersManage          Capability = "users.manage"
	CapProjectsViewAll      Capability = "projects.view_all"
	CapProjectsManage       Capability = "projects.manage"
	CapProjectsGrantsManage Capability = "projects.grants.manage"
	CapFilesAccessAll       Capability = "files.access_all"
	CapSharesManageAll      Capability = "shares.manage_all"
	CapAuditView            Capability = "audit.view"
	CapAuditExport          Capability = "audit.export"
	CapAuditVerify          Capability = "audit.verify"
	CapSettingsManage       Capability = "settings.manage"
	CapBrandingManage       Capability = "branding.manage"

	// Non-delegable: only the portal admin holds these.
	CapStaffManage       Capability = "staff.manage"
	CapSecurityManage    Capability = "security.manage"
	CapProtocolsManage   Capability = "protocols.manage"
	CapAuditSettings     Capability = "audit.settings"
	CapOwnershipTransfer Capability = "ownership.transfer"
)

// Client-team capabilities, held by the client master, confined to their own
// client. Members have none (they see their own activity only; see
// TeamActivityScope).
const (
	CapTeamInvite         Capability = "team.invite"
	CapTeamManage         Capability = "team.manage"
	CapTeamAccess         Capability = "team.access"
	CapTeamActivity       Capability = "team.activity"
	CapTeamTransferMaster Capability = "team.transfer_master"
	// CapTeamProjectsCreate lets the master create projects for their own
	// client (subject to the company setting clients_can_create_projects).
	CapTeamProjectsCreate Capability = "team.projects.create"
)

type side int

const (
	sideCompany side = iota
	sideClient
)

type capInfo struct {
	side      side
	delegable bool
}

var registry = map[Capability]capInfo{
	CapClientsView: {sideCompany, true}, CapClientsManage: {sideCompany, true},
	CapUsersManage: {sideCompany, true}, CapProjectsViewAll: {sideCompany, true},
	CapProjectsManage: {sideCompany, true}, CapProjectsGrantsManage: {sideCompany, true},
	CapFilesAccessAll: {sideCompany, true}, CapSharesManageAll: {sideCompany, true},
	CapAuditView: {sideCompany, true}, CapAuditExport: {sideCompany, true},
	CapAuditVerify: {sideCompany, true}, CapSettingsManage: {sideCompany, true},
	CapBrandingManage: {sideCompany, true},

	CapStaffManage: {sideCompany, false}, CapSecurityManage: {sideCompany, false},
	CapProtocolsManage: {sideCompany, false}, CapAuditSettings: {sideCompany, false},
	CapOwnershipTransfer: {sideCompany, false},

	CapTeamInvite: {sideClient, false}, CapTeamManage: {sideClient, false},
	CapTeamAccess: {sideClient, false}, CapTeamActivity: {sideClient, false},
	CapTeamTransferMaster: {sideClient, false}, CapTeamProjectsCreate: {sideClient, false},
}

// IsDelegable reports whether c may appear in a staff role. Unknown, client
// side and non-delegable capabilities are not delegable.
func IsDelegable(c Capability) bool {
	i, ok := registry[c]
	return ok && i.side == sideCompany && i.delegable
}

// DelegableCapabilities lists every capability a staff role may contain.
func DelegableCapabilities() []Capability {
	var out []Capability
	for c := range registry {
		if IsDelegable(c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// ValidateStaffCapabilities is for the staff-role editor: it rejects unknown,
// non-delegable and client-side capabilities.
func ValidateStaffCapabilities(caps []string) error {
	for _, c := range caps {
		if !IsDelegable(Capability(c)) {
			return fmt.Errorf("authz: capability %q cannot be granted to staff roles", c)
		}
	}
	return nil
}

// Active reports whether the subject may act at all: user active, and for
// client users the client present, matching and active (I7).
func (s Subject) Active() bool {
	return s.inactiveReason() == ""
}

func (s Subject) inactiveReason() ReasonCode {
	u := s.User
	switch u.Kind {
	case KindAdmin, KindStaff, KindClient:
	default:
		return ReasonUserInactive
	}
	if u.Status != UserActive {
		return ReasonUserInactive
	}
	if u.Kind == KindClient {
		if s.Client == nil || u.ClientID == "" || s.Client.ID != u.ClientID || s.Client.Status != ClientActive {
			return ReasonClientInactive
		}
	}
	return ""
}

// Can is the single capability check. An inactive subject has none.
//   - admin: every company capability (including non-delegable ones);
//   - staff: the delegable company capabilities in their role;
//   - client master: the team.* capabilities (scope is checked by the Can*
//     functions in team.go, never here);
//   - client member: none.
func Can(s Subject, c Capability) bool {
	info, ok := registry[c]
	if !ok || !s.Active() {
		return false
	}
	u := s.User
	switch u.Kind {
	case KindAdmin:
		return info.side == sideCompany
	case KindStaff:
		return info.side == sideCompany && info.delegable && slices.Contains(u.Capabilities, c)
	case KindClient:
		return info.side == sideClient && u.ClientRole == RoleMaster
	}
	return false
}

// ActivityScope is how much activity a subject may view.
type ActivityScope int

const (
	ActivityNone   ActivityScope = iota
	ActivitySelf                 // a team member: own activity only
	ActivityClient               // a master: the client's own users within the client's projects
)

// TeamActivityScope implements the team.activity row of section 2.2.
func TeamActivityScope(s Subject) ActivityScope {
	if !s.Active() || s.User.Kind != KindClient {
		return ActivityNone
	}
	switch s.User.ClientRole {
	case RoleMaster:
		return ActivityClient
	case RoleMember:
		return ActivitySelf
	}
	return ActivityNone
}
