// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"sort"
	"time"
)

type contribution struct {
	perms PermSet
	share bool // this grant allows sharing (can_share and download in its contribution)
}

// Evaluate computes the effective permissions of s.Subject on s.Project at
// path (permissions.md section 3.4), with reasons. It is pure: now is the
// only clock.
//
// Resolutions of ambiguity in the spec:
//   - a deleted project yields nothing for everyone, including files.access_all;
//   - files.access_all bypasses folder rules, archive narrowing and the
//     archived-hidden mode (as the algorithm's early return says) but not the
//     sharing switches;
//   - share is derived, not part of any profile (D8): present iff the final
//     set has download AND some contributing grant has can_share AND the
//     project and global sharing switches are on. Folder rules and archive
//     masks may still remove it (a rule's allowed list is an intersection mask).
func Evaluate(s Snapshot, path string, now time.Time) Decision {
	var d Decision
	p, err := NormalizePath(path)
	if err != nil {
		d.Path = path
		d.add(Reason{Code: ReasonInvalidPath})
		return d
	}
	d.Path = p
	u := s.Subject.User

	if c := s.Subject.inactiveReason(); c != "" {
		d.add(Reason{Code: c})
		return d
	}
	if s.Project.ID == "" || (s.Project.Status != ProjectActive && s.Project.Status != ProjectArchived) {
		d.add(Reason{Code: ReasonProjectDeleted})
		return d
	}

	// Portal admin and privileged staff.
	if Can(s.Subject, CapFilesAccessAll) {
		d.add(Reason{Code: ReasonAccessAll, Permissions: PermAllFiles})
		perms := PermAllFiles
		if applySharing(&d, s, perms, true) {
			perms |= PermShare
		}
		d.Permissions = perms
		return d
	}

	if s.Project.Status == ProjectArchived && s.Project.ArchivedMode == ArchivedHidden {
		d.add(Reason{Code: ReasonArchivedHidden})
		return d
	}

	var contribs []contribution
	var perms PermSet
	noteContrib := func(c contribution, expires *time.Time) {
		if c.perms.Empty() {
			return
		}
		contribs = append(contribs, c)
		perms |= c.perms
		if expires != nil && (d.ValidUntil == nil || expires.Before(*d.ValidUntil)) {
			t := *expires
			d.ValidUntil = &t
		}
	}

	// Classify grants for this project and subject.
	var clientGrants, directGrants []*Grant
	for i := range s.Grants {
		g := &s.Grants[i]
		if g.ProjectID != s.Project.ID {
			continue
		}
		switch {
		case g.PrincipalType == PrincipalClient && u.Kind == KindClient && u.ClientID != "" && g.PrincipalID == u.ClientID:
			clientGrants = append(clientGrants, g)
		case g.PrincipalType == PrincipalUser && g.PrincipalID == u.ID:
			directGrants = append(directGrants, g)
		}
	}
	grantState := func(g *Grant) bool {
		switch {
		case g.RevokedAt != nil:
			d.add(Reason{Code: ReasonGrantRevoked, GrantID: g.ID, Profile: g.Profile, SetBy: g.CreatedBy, RevokedAt: g.RevokedAt})
			return false
		case !grantActive(g, now):
			d.add(Reason{Code: ReasonGrantExpired, GrantID: g.ID, Profile: g.Profile, SetBy: g.CreatedBy, ExpiresAt: g.ExpiresAt})
			return false
		}
		return true
	}

	// Client side: ceiling, then member narrowing.
	if u.Kind == KindClient {
		var mask PermSet     // member mask; masters use PermAll
		memberShares := true // the member's own profile allows sharing; masters and all-projects members inherit the grant
		var memberRows []*MemberAccess
		switch u.ClientRole {
		case RoleMaster:
			mask = PermAll
		case RoleMember:
			if u.MemberAccessMode == AccessAllClientProjects {
				mask = PermAll
			} else { // selected, or unset (fail closed)
				memberShares = false
				for i := range s.MemberAccess {
					m := &s.MemberAccess[i]
					if m.UserID == u.ID && m.ProjectID == s.Project.ID && m.RevokedAt == nil {
						memberRows = append(memberRows, m)
						mask |= ProfilePerms(m.Profile, m.Permissions)
						memberShares = memberShares || ProfileMaySharePerm(m.Profile, m.Permissions)
					}
				}
			}
		default:
			d.add(Reason{Code: ReasonRoleInvalid})
		}
		anyCeiling := false
		for _, g := range clientGrants {
			if !grantState(g) {
				continue
			}
			gp := ProfilePerms(g.Profile, g.Permissions)
			d.add(Reason{Code: ReasonClientGrant, GrantID: g.ID, Profile: g.Profile, Permissions: gp, SetBy: g.CreatedBy, ExpiresAt: g.ExpiresAt})
			if gp.Empty() {
				continue
			}
			anyCeiling = true
			cp := gp & mask
			noteContrib(contribution{perms: cp, share: g.CanShare && memberShares && cp.Has(PermDownload)}, g.ExpiresAt)
		}
		if anyCeiling {
			switch {
			case u.ClientRole == RoleMember && u.MemberAccessMode == AccessAllClientProjects:
				d.add(Reason{Code: ReasonMemberAllProjects})
			case u.ClientRole == RoleMember:
				if len(memberRows) == 0 {
					d.add(Reason{Code: ReasonMemberNotSelected})
				}
				for _, m := range memberRows {
					mp := ProfilePerms(m.Profile, m.Permissions)
					d.add(Reason{Code: ReasonMemberSelected, Profile: m.Profile, Permissions: mp, SetBy: m.CreatedBy,
						Removed: ceilingOf(clientGrants, now) &^ mp})
				}
			}
		}
	}

	// Direct grants, added on top.
	for _, g := range directGrants {
		if !grantState(g) {
			continue
		}
		gp := ProfilePerms(g.Profile, g.Permissions)
		d.add(Reason{Code: ReasonDirectGrant, GrantID: g.ID, Profile: g.Profile, Permissions: gp, SetBy: g.CreatedBy, ExpiresAt: g.ExpiresAt})
		noteContrib(contribution{perms: gp, share: g.CanShare && gp.Has(PermDownload)}, g.ExpiresAt)
	}

	if perms.Empty() {
		d.ValidUntil = nil
		if len(d.Reasons) == 0 || !(d.HasReason(ReasonGrantExpired) || d.HasReason(ReasonGrantRevoked) || d.HasReason(ReasonClientGrant) || d.HasReason(ReasonDirectGrant)) {
			d.add(Reason{Code: ReasonNoGrant})
		}
		return d
	}

	shareSource := false
	for _, c := range contribs {
		shareSource = shareSource || c.share
	}
	if applySharing(&d, s, perms, shareSource) {
		perms |= PermShare
	}

	// Folder rules, shallowest first. All matching rules intersect, so a deeper
	// rule can never widen what a shallower one removed.
	rules := make([]*FolderRule, 0, len(s.Rules))
	for i := range s.Rules {
		r := &s.Rules[i]
		if r.ProjectID == s.Project.ID && ruleMatches(r, s.Subject, p) {
			rules = append(rules, r)
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		di, dj := ruleDepth(rules[i]), ruleDepth(rules[j])
		if di != dj {
			return di < dj
		}
		return rules[i].ID < rules[j].ID
	})
	for _, r := range rules {
		allowed := lenientPerms(r.Allowed)
		if removed := perms &^ allowed; removed != 0 {
			perms &= allowed
			d.add(Reason{Code: ReasonFolderRule, RuleID: r.ID, RulePath: r.Path, Permissions: perms, Removed: removed})
		}
	}

	if s.Project.Status == ProjectArchived {
		const ro = PermList | PermDownload
		if removed := perms &^ ro; removed != 0 {
			perms &= ro
			d.add(Reason{Code: ReasonArchivedReadOnly, Permissions: perms, Removed: removed})
		}
	}

	if perms.Has(PermShare) && !perms.Has(PermDownload) {
		perms &^= PermShare
		d.add(Reason{Code: ReasonShareNeedsDownload})
	}
	d.Permissions = perms
	return d
}

// ceilingOf is the union of active client-grant permissions (for reasons).
func ceilingOf(gs []*Grant, now time.Time) PermSet {
	var c PermSet
	for _, g := range gs {
		if grantActive(g, now) {
			c |= ProfilePerms(g.Profile, g.Permissions)
		}
	}
	return c
}

// applySharing reports whether share may be added to perms (D8) and records
// why not.
func applySharing(d *Decision, s Snapshot, perms PermSet, source bool) bool {
	ok := true
	if !s.SharingEnabled {
		d.add(Reason{Code: ReasonShareGlobalOff})
		ok = false
	}
	if !s.Project.SharingEnabled {
		d.add(Reason{Code: ReasonShareProjectOff})
		ok = false
	}
	if !perms.Has(PermDownload) {
		d.add(Reason{Code: ReasonShareNeedsDownload})
		return false
	}
	if !source {
		d.add(Reason{Code: ReasonShareWithheld})
		ok = false
	}
	return ok
}

func ruleDepth(r *FolderRule) int {
	p, err := NormalizePath(r.Path)
	if err != nil {
		return 0
	}
	return len(pathSegments(p))
}

// ruleMatches: path prefix (segment-wise) and audience. Malformed rules (bad
// path, unknown audience, bad principal) match everyone, which can only
// narrow.
func ruleMatches(r *FolderRule, s Subject, path string) bool {
	if rp, err := NormalizePath(r.Path); err == nil && !hasPathPrefix(rp, path) {
		return false
	}
	u := s.User
	switch r.Audience {
	case AudienceClients:
		return u.Kind == KindClient
	case AudienceNonAdmins:
		return u.Kind != KindAdmin
	case AudienceClientMembers:
		return u.Kind == KindClient && u.ClientRole != RoleMaster
	case AudiencePrincipal:
		switch r.PrincipalType {
		case PrincipalUser:
			return r.PrincipalID == u.ID
		case PrincipalClient:
			return u.Kind == KindClient && r.PrincipalID == u.ClientID
		}
	}
	return true
}
