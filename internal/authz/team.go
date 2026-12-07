// SPDX-License-Identifier: AGPL-3.0-only

package authz

import "time"

// Scope checks for client-team actions (I8) and company user management.
//
// Convention: the client is ALWAYS the actor's own (derived from the
// session). Any target user or project outside it yields ErrNotFound (404 +
// security.access.denied), never ErrForbidden, so existence is not leaked.

// teamActor checks the actor holds cap and returns their client id.
func teamActor(actor Subject, c Capability) (string, error) {
	if !Can(actor, c) {
		return "", ErrForbidden
	}
	return actor.User.ClientID, nil
}

// teamTarget resolves a target user inside the actor's client. A target in
// another client (or not a client user at all) is ErrNotFound. Acting on
// yourself, or on a master, is ErrForbidden: a master cannot remove or demote
// themselves, and the only way to change master is team.transfer_master.
func teamTarget(clientID string, actorID string, target User) error {
	if target.Kind != KindClient || target.ClientID == "" || target.ClientID != clientID {
		return ErrNotFound
	}
	if target.ID == actorID || target.ClientRole != RoleMember {
		return ErrForbidden
	}
	return nil
}

// CanInviteMember checks team.invite. clientID is the client the request
// names (if any); it must equal the actor's own client or the answer is
// ErrNotFound. Pass "" when the request names no client.
func CanInviteMember(actor Subject, clientID string) error {
	own, err := teamActor(actor, CapTeamInvite)
	if err != nil {
		return err
	}
	if clientID != "" && clientID != own {
		return ErrNotFound
	}
	return nil
}

// CanManageMember checks team.manage: edit, suspend, reactivate, remove a
// member, trigger a password-reset email.
func CanManageMember(actor Subject, target User) error {
	own, err := teamActor(actor, CapTeamManage)
	if err != nil {
		return err
	}
	return teamTarget(own, actor.User.ID, target)
}

// CanSetMemberAccessMode checks team.access for switching a member between
// all_client_projects and selected.
func CanSetMemberAccessMode(actor Subject, target User) error {
	own, err := teamActor(actor, CapTeamAccess)
	if err != nil {
		return err
	}
	return teamTarget(own, actor.User.ID, target)
}

// AccessRequest is a requested per-member project access.
type AccessRequest struct {
	Profile     Profile
	Permissions []string // custom only
}

// CanSetMemberAccess checks team.access for setting one member's access to
// one project: the target is a member of the actor's client; the project is
// granted to the actor's client (active client grant); and the requested
// profile is within the ceiling. Returns ErrExceedsCeiling if it is not.
func CanSetMemberAccess(now time.Time, actor Subject, target User, project Project, grants []Grant, req AccessRequest) error {
	own, err := teamActor(actor, CapTeamAccess)
	if err != nil {
		return err
	}
	if err := teamTarget(own, actor.User.ID, target); err != nil {
		return err
	}
	if project.ID == "" || (project.Status != ProjectActive && project.Status != ProjectArchived) {
		return ErrNotFound
	}
	var ceiling PermSet
	granted := false
	for i := range grants {
		g := &grants[i]
		if g.ProjectID != project.ID || g.PrincipalType != PrincipalClient || g.PrincipalID != own || !grantActive(g, now) {
			continue
		}
		granted = true
		ceiling |= ProfilePerms(g.Profile, g.Permissions)
	}
	if !granted {
		return ErrNotFound
	}
	if !ValidProfile(req.Profile) {
		return ErrInvalid
	}
	var want PermSet
	if req.Profile == ProfileCustom {
		p, err := ParsePerms(req.Permissions)
		if err != nil || p&^PermShare == 0 {
			return ErrInvalid
		}
		want = p &^ PermShare
	} else {
		want = ProfilePerms(req.Profile, nil)
	}
	if !want.SubsetOf(ceiling) {
		return ErrExceedsCeiling
	}
	return nil
}

// CanTransferMaster checks team.transfer_master: the target must be an active
// member of the actor's own client.
func CanTransferMaster(actor Subject, target User) error {
	own, err := teamActor(actor, CapTeamTransferMaster)
	if err != nil {
		return err
	}
	if err := teamTarget(own, actor.User.ID, target); err != nil {
		return err
	}
	if target.Status != UserActive {
		return ErrForbidden
	}
	return nil
}

// CanManageClientUser is the company-side users.manage check: client users of
// any client (create, suspend, reset password). Targets that are not client
// users need staff.manage (see CanManageStaff).
func CanManageClientUser(actor Subject, target User) error {
	if !Can(actor, CapUsersManage) {
		return ErrForbidden
	}
	if target.Kind != KindClient {
		return ErrForbidden
	}
	return nil
}

// CanManageStaff checks staff.manage (non-delegable). The portal admin cannot
// be targeted: it changes only by ownership transfer.
func CanManageStaff(actor Subject, target User) error {
	if !Can(actor, CapStaffManage) {
		return ErrForbidden
	}
	if target.Kind != KindStaff {
		return ErrForbidden
	}
	return nil
}

func grantActive(g *Grant, now time.Time) bool {
	return g.RevokedAt == nil && (g.ExpiresAt == nil || g.ExpiresAt.After(now))
}
