// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"testing"
	"time"
)

func TestProfilePerms(t *testing.T) {
	tests := []struct {
		p      Profile
		custom []string
		want   PermSet
	}{
		{ProfileFull, nil, PermList | PermDownload | PermUpload | PermOverwrite | PermCreateDirs | PermRename | PermDelete | PermCopy},
		{ProfileContributor, nil, PermList | PermDownload | PermUpload | PermOverwrite | PermCreateDirs | PermRename | PermCopy},
		{ProfileReadOnly, nil, PermList | PermDownload},
		{ProfileUploadOnly, nil, PermUpload | PermCreateDirs},
		{ProfileCustom, []string{"list", "rename"}, PermList | PermRename},
		{ProfileCustom, []string{"list", "bogus"}, PermList},
		{ProfileCustom, []string{"share"}, 0},
		{ProfileCustom, nil, 0},
		{ProfileFull, []string{"list"}, full}, // custom list ignored for built-ins
		{"admin", nil, 0},
		{"", nil, 0},
	}
	for _, c := range tests {
		if got := ProfilePerms(c.p, c.custom); got != c.want {
			t.Errorf("ProfilePerms(%q,%v) = %v, want %v", c.p, c.custom, got, c.want)
		}
	}
	for _, p := range []Profile{ProfileFull, ProfileContributor, ProfileReadOnly, ProfileUploadOnly} {
		if ProfilePerms(p, nil).Has(PermShare) {
			t.Errorf("profile %s must not contain share", p)
		}
	}
}

type evalCase struct {
	name string
	snap Snapshot
	path string
	want PermSet
}

func mut(s Snapshot, f func(*Snapshot)) Snapshot { f(&s); return s }

func TestEvaluateTable(t *testing.T) {
	master := masterU("dana", cl1)
	memAll := memberU("omar", cl1, AccessAllClientProjects)
	memSel := memberU("lee", cl1, AccessSelected)
	staffNone := staffU("sam")
	suspendedUser := func(u User) User { u.Status = UserSuspended; return u }
	sus := func(s Snapshot) Snapshot {
		s.Subject.Client = &Client{ID: s.Subject.User.ClientID, Status: ClientSuspended}
		return s
	}
	withAccess := func(s Snapshot, m ...MemberAccess) Snapshot { s.MemberAccess = m; return s }
	withRules := func(s Snapshot, r ...FolderRule) Snapshot { s.Rules = r; return s }
	cgFull := clientGrant(cl1, ProfileFull)

	cases := []evalCase{
		// Company side.
		{"admin gets everything incl share", snapFor(adminU()), "/", PermAll},
		{"staff with files.access_all gets everything", snapFor(staffU("pm", CapFilesAccessAll)), "/x", PermAll},
		{"staff without access_all and no grant gets nothing", snapFor(staffNone), "/", 0},
		{"staff with projects.manage only gets no files", snapFor(staffU("pm", CapProjectsManage, CapProjectsViewAll)), "/", 0},
		{"staff non-delegable cap in role does not give access_all", snapFor(staffU("pm", CapStaffManage)), "/", 0},
		{"staff via direct read_only", snapFor(staffNone, directGrant("sam", ProfileReadOnly)), "/", readOnly | PermShare},
		{"staff ignores client grants", snapFor(staffNone, cgFull), "/", 0},
		{"admin global sharing off", mut(snapFor(adminU()), func(s *Snapshot) { s.SharingEnabled = false }), "/", PermAllFiles},
		{"admin project sharing off", mut(snapFor(adminU()), func(s *Snapshot) { s.Project.SharingEnabled = false }), "/", PermAllFiles},
		{"admin ignores folder rules", withRules(snapFor(adminU()), rule("r", "/", AudienceNonAdmins, "list")), "/", PermAll},
		{"admin ignores archive", mut(snapFor(adminU()), func(s *Snapshot) { s.Project.Status = ProjectArchived }), "/", PermAll},
		{"admin on deleted project gets nothing", mut(snapFor(adminU()), func(s *Snapshot) { s.Project.Status = ProjectDeleted }), "/", 0},
		{"suspended admin gets nothing", snapFor(suspendedUser(adminU())), "/", 0},

		// Master x profile.
		{"master full", snapFor(master, cgFull), "/", full | PermShare},
		{"master contributor", snapFor(master, clientGrant(cl1, ProfileContributor)), "/", contributor | PermShare},
		{"master read_only", snapFor(master, clientGrant(cl1, ProfileReadOnly)), "/", readOnly | PermShare},
		{"master upload_only has no share (no download)", snapFor(master, clientGrant(cl1, ProfileUploadOnly)), "/", uploadOnly},
		{"master custom with download shares", snapFor(master, clientGrant(cl1, ProfileCustom, "download", "copy")), "/", PermDownload | PermCopy | PermShare},
		{"master custom without download cannot share", snapFor(master, clientGrant(cl1, ProfileCustom, "list", "upload", "share")), "/", PermList | PermUpload},
		{"master custom empty", snapFor(master, clientGrant(cl1, ProfileCustom)), "/", 0},
		{"unknown profile", snapFor(master, clientGrant(cl1, "weird")), "/", 0},
		{"master no grant", snapFor(master), "/", 0},
		{"can_share=false withholds share", snapFor(master, mut2(cgFull, func(g *Grant) { g.CanShare = false })), "/", full},
		{"global sharing off", mut(snapFor(master, cgFull), func(s *Snapshot) { s.SharingEnabled = false }), "/", full},
		{"project sharing off", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.SharingEnabled = false }), "/", full},
		{"other client's grant is ignored", snapFor(master, clientGrant(cl2, ProfileFull)), "/", 0},
		{"grant on another project is ignored", snapFor(master, mut2(cgFull, func(g *Grant) { g.ProjectID = pj2 })), "/", 0},
		{"master with member mask rows ignored", withAccess(snapFor(master, cgFull), access("dana", ProfileReadOnly)), "/", full | PermShare},

		// Members.
		{"member all mode = ceiling", snapFor(memAll, clientGrant(cl1, ProfileContributor)), "/", contributor | PermShare},
		{"member selected, not selected = nothing", snapFor(memSel, cgFull), "/", 0},
		{"member selected read_only within full", withAccess(snapFor(memSel, cgFull), access("lee", ProfileReadOnly)), "/", readOnly},
		{"member selected full capped by read_only ceiling", withAccess(snapFor(memSel, clientGrant(cl1, ProfileReadOnly)), access("lee", ProfileFull)), "/", readOnly | PermShare},
		{"member selected contributor within full", withAccess(snapFor(memSel, cgFull), access("lee", ProfileContributor)), "/", contributor | PermShare},
		{"member selected upload_only within full", withAccess(snapFor(memSel, cgFull), access("lee", ProfileUploadOnly)), "/", uploadOnly},
		{"member selected upload_only over read_only ceiling = only common", withAccess(snapFor(memSel, clientGrant(cl1, ProfileReadOnly)), access("lee", ProfileUploadOnly)), "/", 0},
		{"member selected custom", withAccess(snapFor(memSel, cgFull), access("lee", ProfileCustom, "list", "download", "delete")), "/", PermList | PermDownload | PermDelete | PermShare},
		{"member selected custom view-only cannot share", withAccess(snapFor(memSel, cgFull), access("lee", ProfileCustom, "list", "download")), "/", PermList | PermDownload},
		{"member selected upload only never shares", withAccess(snapFor(memSel, cgFull), access("lee", ProfileUploadOnly)), "/", PermUpload | PermCreateDirs},
		{"member selected contributor shares", withAccess(snapFor(memSel, cgFull), access("lee", ProfileContributor)), "/", full&^PermDelete | PermShare},
		{"member row for another project", withAccess(snapFor(memSel, cgFull), MemberAccess{UserID: "lee", ProjectID: pj2, Profile: ProfileFull}), "/", 0},
		{"member row for another user", withAccess(snapFor(memSel, cgFull), access("someone", ProfileFull)), "/", 0},
		{"member revoked row", withAccess(snapFor(memSel, cgFull), MemberAccess{UserID: "lee", ProjectID: pj, Profile: ProfileFull, RevokedAt: tp(t0)}), "/", 0},
		{"member row but client grant revoked: ceiling empty", withAccess(snapFor(memSel, mut2(cgFull, func(g *Grant) { g.RevokedAt = tp(t0) })), access("lee", ProfileFull)), "/", 0},
		{"member with unset mode fails closed", withAccess(snapFor(memberU("lee", cl1, ""), cgFull)), "/", 0},
		{"member selected with can_share=false", withAccess(snapFor(memSel, mut2(cgFull, func(g *Grant) { g.CanShare = false })), access("lee", ProfileFull)), "/", full},
		{"member selected upload_only + direct read_only", withAccess(snapFor(memSel, cgFull, directGrant("lee", ProfileReadOnly)), access("lee", ProfileUploadOnly)), "/", uploadOnly | readOnly | PermShare},
		{"client user with no role", snapFor(User{ID: "x", Kind: KindClient, Status: UserActive, ClientID: cl1}, cgFull), "/", 0},

		// Direct on top.
		{"master read_only + direct full", snapFor(master, clientGrant(cl1, ProfileReadOnly), directGrant("dana", ProfileFull)), "/", full | PermShare},
		{"member not selected but direct upload_only", snapFor(memSel, cgFull, directGrant("lee", ProfileUploadOnly)), "/", uploadOnly},
		{"direct for another user ignored", snapFor(memSel, directGrant("other", ProfileFull)), "/", 0},
		{"direct can_share=false, ceiling shares", snapFor(master, clientGrant(cl1, ProfileReadOnly), mut2(directGrant("dana", ProfileFull), func(g *Grant) { g.CanShare = false })), "/", full | PermShare},
		{"direct can_share=false only source", snapFor(staffNone, mut2(directGrant("sam", ProfileFull), func(g *Grant) { g.CanShare = false })), "/", full},
		{"ceiling no-share + direct upload_only share-true: no download in direct", snapFor(master, mut2(clientGrant(cl1, ProfileReadOnly), func(g *Grant) { g.CanShare = false }), directGrant("dana", ProfileUploadOnly)), "/", readOnly | uploadOnly},

		// Statuses.
		{"user suspended", snapFor(suspendedUser(master), cgFull), "/", 0},
		{"user invited", snapFor(mut3(master, func(u *User) { u.Status = UserInvited }), cgFull), "/", 0},
		{"user deactivated", snapFor(mut3(master, func(u *User) { u.Status = UserDeactivated }), cgFull), "/", 0},
		{"client suspended", sus(snapFor(master, cgFull)), "/", 0},
		{"client suspended kills direct too", sus(snapFor(master, cgFull, directGrant("dana", ProfileFull))), "/", 0},
		{"client archived", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Subject.Client.Status = ClientArchived }), "/", 0},
		{"client missing", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Subject.Client = nil }), "/", 0},
		{"client mismatch", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Subject.Client.ID = cl2 }), "/", 0},
		{"grant expired exactly now", snapFor(master, mut2(cgFull, func(g *Grant) { g.ExpiresAt = tp(t0) })), "/", 0},
		{"grant expired earlier", snapFor(master, mut2(cgFull, func(g *Grant) { g.ExpiresAt = tp(t0.Add(-time.Hour)) })), "/", 0},
		{"grant expires later", snapFor(master, mut2(cgFull, func(g *Grant) { g.ExpiresAt = tp(t0.Add(time.Nanosecond)) })), "/", full | PermShare},
		{"grant revoked", snapFor(master, mut2(cgFull, func(g *Grant) { g.RevokedAt = tp(t0.Add(-time.Hour)) })), "/", 0},
		{"expired direct leaves ceiling", snapFor(master, clientGrant(cl1, ProfileReadOnly), mut2(directGrant("dana", ProfileFull), func(g *Grant) { g.ExpiresAt = tp(t0) })), "/", readOnly | PermShare},
		{"revoked direct leaves ceiling", snapFor(master, clientGrant(cl1, ProfileReadOnly), mut2(directGrant("dana", ProfileFull), func(g *Grant) { g.RevokedAt = tp(t0) })), "/", readOnly | PermShare},
		{"project archived read_only", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.Status = ProjectArchived }), "/", readOnly},
		{"project archived hidden", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.Status = ProjectArchived; s.Project.ArchivedMode = ArchivedHidden }), "/", 0},
		{"project archived narrows direct", mut(snapFor(staffNone, directGrant("sam", ProfileFull)), func(s *Snapshot) { s.Project.Status = ProjectArchived }), "/", readOnly},
		{"project archived upload_only leaves nothing", mut(snapFor(master, clientGrant(cl1, ProfileUploadOnly)), func(s *Snapshot) { s.Project.Status = ProjectArchived }), "/", 0},
		{"project deleted", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.Status = ProjectDeleted }), "/", 0},
		{"project unknown status", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.Status = "weird" }), "/", 0},
		{"project empty id", mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.ID = "" }), "/", 0},

		// Folder rules.
		{"clients rule narrows at path", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list", "download")), "/A", readOnly},
		{"clients rule narrows below path", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list", "download")), "/A/b/c.pdf", readOnly},
		{"rule does not apply to sibling", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list")), "/B", full | PermShare},
		{"rule does not apply to string-prefix sibling", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list")), "/Abc", full | PermShare},
		{"rule does not apply to parent", withRules(snapFor(master, cgFull), rule("r", "/A/B", AudienceClients, "list")), "/A", full | PermShare},
		{"rule matches case-insensitively", withRules(snapFor(master, cgFull), rule("r", "/Contract Documents", AudienceClients, "list", "download")), "/contract documents/x", readOnly},
		{"rule path unnormalised in data", withRules(snapFor(master, cgFull), rule("r", "A//", AudienceClients, "list")), "/A/x", PermList},
		{"rule keeps share when allowed lists it", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list", "download", "share")), "/A", readOnly | PermShare},
		{"rule removing download removes share", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "list", "upload", "share")), "/A", PermList | PermUpload},
		{"rule cannot widen", withRules(snapFor(master, clientGrant(cl1, ProfileReadOnly)), rule("r", "/A", AudienceClients, "list", "download", "upload", "delete", "share")), "/A", readOnly | PermShare},
		{"rule empty allowed removes all", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients)), "/A", 0},
		{"rule with unknown perm names only narrows", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClients, "bogus")), "/A", 0},
		{"clients rule does not hit staff", withRules(snapFor(staffNone, directGrant("sam", ProfileFull)), rule("r", "/A", AudienceClients, "list")), "/A", full | PermShare},
		{"non_admins rule hits staff", withRules(snapFor(staffNone, directGrant("sam", ProfileFull)), rule("r", "/A", AudienceNonAdmins, "list")), "/A", PermList},
		{"non_admins rule hits clients", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceNonAdmins, "list")), "/A", PermList},
		{"client_members rule misses the master", withRules(snapFor(master, cgFull), rule("r", "/A", AudienceClientMembers, "list")), "/A", full | PermShare},
		{"client_members rule hits members", withRules(snapFor(memAll, cgFull), rule("r", "/A", AudienceClientMembers, "list")), "/A", PermList},
		{"client_members rule misses staff", withRules(snapFor(staffNone, directGrant("sam", ProfileFull)), rule("r", "/A", AudienceClientMembers, "list")), "/A", full | PermShare},
		{"principal user rule hits that user", withRules(snapFor(master, cgFull), prule("r", "/A", PrincipalUser, "dana", "list")), "/A", PermList},
		{"principal user rule misses others", withRules(snapFor(master, cgFull), prule("r", "/A", PrincipalUser, "other", "list")), "/A", full | PermShare},
		{"principal client rule hits client users", withRules(snapFor(memAll, cgFull), prule("r", "/A", PrincipalClient, cl1, "list")), "/A", PermList},
		{"principal client rule misses other client", withRules(snapFor(memAll, cgFull), prule("r", "/A", PrincipalClient, cl2, "list")), "/A", full | PermShare},
		{"principal client rule does not hit staff with same id", withRules(snapFor(staffNone, directGrant("sam", ProfileFull)), prule("r", "/A", PrincipalClient, "sam", "list")), "/A", full | PermShare},
		{"malformed principal type applies to all", withRules(snapFor(master, cgFull), prule("r", "/A", "x", "dana", "list")), "/A", PermList},
		{"unknown audience applies to all", withRules(snapFor(master, cgFull), rule("r", "/A", "weird", "list")), "/A", PermList},
		{"malformed rule path applies everywhere", withRules(snapFor(master, cgFull), rule("r", "/A/../B", AudienceClients, "list")), "/Z", PermList},
		{"stacked rules intersect", withRules(snapFor(master, cgFull), rule("r1", "/A", AudienceClients, "list", "download", "upload"), rule("r2", "/A/B", AudienceClients, "list", "download", "delete")), "/A/B/c", PermList | PermDownload},
		{"deeper rule cannot widen shallower", withRules(snapFor(master, cgFull), rule("r1", "/A", AudienceClients, "list"), rule("r2", "/A/B", AudienceClients, "list", "download", "upload")), "/A/B", PermList},
		{"rule for other project ignored", withRules(snapFor(master, cgFull), mut4(rule("r", "/", AudienceClients, "list"), func(r *FolderRule) { r.ProjectID = pj2 })), "/", full | PermShare},
		{"root rule applies everywhere", withRules(snapFor(master, cgFull), rule("r", "/", AudienceClients, "list")), "/a/b", PermList},
		{"rule narrows member selected", withRules(withAccess(snapFor(memSel, cgFull), access("lee", ProfileContributor)), rule("r", "/A", AudienceClients, "list", "download")), "/A", readOnly},
		{"rule narrows direct too", withRules(snapFor(staffNone, directGrant("sam", ProfileFull)), rule("r", "/A", AudienceNonAdmins, "list")), "/A/x", PermList},
		{"rule + archive", withRules(mut(snapFor(master, cgFull), func(s *Snapshot) { s.Project.Status = ProjectArchived }), rule("r", "/A", AudienceClients, "list")), "/A", PermList},

		// Paths.
		{"path without leading slash", snapFor(master, cgFull), "A/b", full | PermShare},
		{"path dotdot invalid", snapFor(master, cgFull), "/A/../B", 0},
		{"path backslash invalid", snapFor(master, cgFull), `/A\B`, 0},
		{"path NUL invalid", snapFor(master, cgFull), "/A\x00", 0},
		{"admin invalid path still denied", snapFor(adminU()), "/../x", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(c.snap, c.path, t0)
			if got.Permissions != c.want {
				t.Fatalf("got %v, want %v\nreasons: %+v", got.Permissions, c.want, got.Reasons)
			}
			if got.Visible() == (c.want == 0) {
				t.Fatalf("Visible() inconsistent")
			}
		})
	}
}

func mut2(g Grant, f func(*Grant)) Grant                { f(&g); return g }
func mut3(u User, f func(*User)) User                   { f(&u); return u }
func mut4(r FolderRule, f func(*FolderRule)) FolderRule { f(&r); return r }
func prule(id, path string, pt PrincipalType, pid string, allowed ...string) FolderRule {
	r := rule(id, path, AudiencePrincipal, allowed...)
	r.PrincipalType, r.PrincipalID = pt, pid
	return r
}

func hasCode(d Decision, c ReasonCode) *Reason {
	for i := range d.Reasons {
		if d.Reasons[i].Code == c {
			return &d.Reasons[i]
		}
	}
	return nil
}

func TestReasons(t *testing.T) {
	memSel := memberU("lee", cl1, AccessSelected)
	s := snapFor(memSel, clientGrant(cl1, ProfileFull))
	s.MemberAccess = []MemberAccess{access("lee", ProfileContributor)}
	d := eval(s, "/")
	// "Contributor, set by Dana Whitfield within the client's Full access"
	if r := hasCode(d, ReasonClientGrant); r == nil || r.Profile != ProfileFull || r.GrantID != "cg-"+cl1 || r.SetBy != "company" {
		t.Errorf("client grant reason: %+v", r)
	}
	if r := hasCode(d, ReasonMemberSelected); r == nil || r.Profile != ProfileContributor || r.SetBy != "dana" || r.Removed != PermDelete {
		t.Errorf("member reason: %+v", r)
	}

	// Not selected.
	d = eval(snapFor(memSel, clientGrant(cl1, ProfileFull)), "/")
	if hasCode(d, ReasonMemberNotSelected) == nil || d.Visible() {
		t.Errorf("want member_not_selected, got %+v", d.Reasons)
	}
	// All projects.
	d = eval(snapFor(memberU("o", cl1, AccessAllClientProjects), clientGrant(cl1, ProfileFull)), "/")
	if hasCode(d, ReasonMemberAllProjects) == nil {
		t.Errorf("want member_all_client_projects")
	}

	// Folder rule.
	s = snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileFull))
	s.Rules = []FolderRule{rule("r1", "/Contract Documents", AudienceClients, "list", "download")}
	d = eval(s, "/Contract Documents/a.pdf")
	r := hasCode(d, ReasonFolderRule)
	if r == nil || r.RuleID != "r1" || r.RulePath != "/Contract Documents" || r.Removed != (full&^readOnly)|PermShare {
		t.Errorf("folder rule reason: %+v", r)
	}

	// Expiry and revocation reasons.
	exp := t0.Add(-time.Minute)
	s = snapFor(masterU("dana", cl1), mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.ExpiresAt = &exp }))
	d = eval(s, "/")
	if r := hasCode(d, ReasonGrantExpired); r == nil || r.ExpiresAt == nil || !r.ExpiresAt.Equal(exp) || d.Visible() {
		t.Errorf("expired: %+v", d.Reasons)
	}
	s = snapFor(masterU("dana", cl1), mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.RevokedAt = &exp }))
	if hasCode(eval(s, "/"), ReasonGrantRevoked) == nil {
		t.Errorf("want grant_revoked")
	}

	// Suspension.
	u := masterU("dana", cl1)
	u.Status = UserSuspended
	if hasCode(eval(snapFor(u, clientGrant(cl1, ProfileFull)), "/"), ReasonUserInactive) == nil {
		t.Errorf("want user_inactive")
	}
	s = snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileFull))
	s.Subject.Client.Status = ClientSuspended
	if hasCode(eval(s, "/"), ReasonClientInactive) == nil {
		t.Errorf("want client_inactive")
	}

	// No grant, archived, deleted, share reasons.
	if hasCode(eval(snapFor(masterU("dana", cl1)), "/"), ReasonNoGrant) == nil {
		t.Errorf("want no_active_grant")
	}
	s = snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileFull))
	s.Project.Status = ProjectArchived
	if r := hasCode(eval(s, "/"), ReasonArchivedReadOnly); r == nil || r.Removed != (full&^readOnly)|PermShare {
		t.Errorf("archived reason: %+v", r)
	}
	s.Project.ArchivedMode = ArchivedHidden
	if hasCode(eval(s, "/"), ReasonArchivedHidden) == nil {
		t.Errorf("want archived_hidden")
	}
	s.Project.Status = ProjectDeleted
	if hasCode(eval(s, "/"), ReasonProjectDeleted) == nil {
		t.Errorf("want project_deleted")
	}
	s = snapFor(masterU("dana", cl1), mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.CanShare = false }))
	s.SharingEnabled, s.Project.SharingEnabled = false, false
	d = eval(s, "/")
	for _, c := range []ReasonCode{ReasonShareGlobalOff, ReasonShareProjectOff, ReasonShareWithheld} {
		if hasCode(d, c) == nil {
			t.Errorf("want %s in %+v", c, d.Reasons)
		}
	}
	if hasCode(eval(snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileUploadOnly)), "/"), ReasonShareNeedsDownload) == nil {
		t.Errorf("want share_needs_download")
	}
	if hasCode(eval(snapFor(adminU()), "/"), ReasonAccessAll) == nil {
		t.Errorf("want access_all")
	}
	if d := eval(snapFor(masterU("d", cl1)), "/../x"); hasCode(d, ReasonInvalidPath) == nil {
		t.Errorf("want invalid_path")
	}
}

func TestValidUntil(t *testing.T) {
	e1, e2 := t0.Add(time.Hour), t0.Add(2*time.Hour)
	s := snapFor(masterU("dana", cl1),
		mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.ExpiresAt = &e2 }),
		mut2(directGrant("dana", ProfileReadOnly), func(g *Grant) { g.ExpiresAt = &e1 }))
	d := eval(s, "/")
	if d.ValidUntil == nil || !d.ValidUntil.Equal(e1) {
		t.Errorf("ValidUntil = %v, want %v", d.ValidUntil, e1)
	}
	if d := eval(snapFor(masterU("dana", cl1), clientGrant(cl1, ProfileFull)), "/"); d.ValidUntil != nil {
		t.Errorf("unexpected ValidUntil")
	}
}

func TestPathNormalisation(t *testing.T) {
	ok := map[string]string{"": "/", "/": "/", "a": "/a", "/a/": "/a", "//a///b/./c": "/a/b/c", "/Contract Documents": "/Contract Documents"}
	for in, want := range ok {
		if got, err := NormalizePath(in); err != nil || got != want {
			t.Errorf("NormalizePath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "/a/..", "a\\b", "a\x00", "a\nb", "a\x7f", "\xff"} {
		if _, err := NormalizePath(in); err == nil {
			t.Errorf("NormalizePath(%q) should fail", in)
		}
	}
	if !hasPathPrefix("/", "/a") || !hasPathPrefix("/a", "/a") || hasPathPrefix("/a/b", "/a") || hasPathPrefix("/a", "/ab") {
		t.Errorf("hasPathPrefix wrong")
	}
}

func TestDecisionRequire(t *testing.T) {
	d := eval(snapFor(masterU("d", cl1), clientGrant(cl1, ProfileReadOnly)), "/")
	if err := d.Require(PermList); err != nil {
		t.Error(err)
	}
	if err := d.Require(PermDelete); err != ErrForbidden {
		t.Errorf("got %v want ErrForbidden", err)
	}
	if err := d.Require(PermList | PermDelete); err != ErrForbidden {
		t.Errorf("got %v want ErrForbidden", err)
	}
	if err := eval(snapFor(masterU("d", cl1)), "/").Require(PermList); err != ErrNotFound {
		t.Errorf("got %v want ErrNotFound", err)
	}
	if !d.CanShare() || !d.Has(PermShare) {
		t.Error("read_only should share")
	}
}

func TestPermSetBasics(t *testing.T) {
	s := PermList | PermDownload
	if s.String() != "{list,download}" || PermSet(0).String() != "{}" {
		t.Error(s.String())
	}
	if !s.Has(PermList) || s.Has(PermList|PermUpload) || s.Has(0) {
		t.Error("Has")
	}
	if s.Union(PermUpload) != s|PermUpload || s.Intersect(PermList) != PermList || s.Minus(PermList) != PermDownload {
		t.Error("ops")
	}
	if !PermList.SubsetOf(s) || s.SubsetOf(PermList) {
		t.Error("subset")
	}
	if _, err := ParsePerms([]string{"list", "nope"}); err == nil {
		t.Error("ParsePerms must reject unknown")
	}
	if p, err := ParsePerms([]string{"list", "share"}); err != nil || p != PermList|PermShare {
		t.Error("ParsePerms")
	}
	if p, ok := ParsePerm("bogus"); ok || p != 0 {
		t.Error("ParsePerm bogus")
	}
	got := SFTPGoPermissions(full)
	want := []string{"list", "download", "upload", "overwrite", "create_dirs", "rename_files", "rename_dirs", "delete_files", "delete_dirs", "copy"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sftpgo %v", got)
		}
	}
	if len(SFTPGoPermissions(PermShare)) != 0 {
		t.Error("share is web only")
	}
	for _, p := range []Profile{ProfileFull, ProfileCustom} {
		if !ValidProfile(p) {
			t.Error(p)
		}
	}
	if ValidProfile("x") {
		t.Error("x")
	}
}
