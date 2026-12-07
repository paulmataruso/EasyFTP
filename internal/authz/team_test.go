// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"errors"
	"testing"
)

func TestCapabilityMatrix(t *testing.T) {
	companyDelegable := DelegableCapabilities()
	nonDelegable := []Capability{CapStaffManage, CapSecurityManage, CapProtocolsManage, CapAuditSettings, CapOwnershipTransfer}
	team := []Capability{CapTeamInvite, CapTeamManage, CapTeamAccess, CapTeamActivity, CapTeamTransferMaster, CapTeamProjectsCreate}

	if len(companyDelegable) != 13 {
		t.Fatalf("delegable = %v", companyDelegable)
	}
	for _, c := range nonDelegable {
		if IsDelegable(c) {
			t.Errorf("%s must not be delegable", c)
		}
	}
	for _, c := range team {
		if IsDelegable(c) {
			t.Errorf("%s must not be delegable", c)
		}
	}
	if IsDelegable("nope") {
		t.Error("unknown delegable")
	}

	admin := subj(adminU())
	for _, c := range append(append([]Capability{}, companyDelegable...), nonDelegable...) {
		if !Can(admin, c) {
			t.Errorf("admin lacks %s", c)
		}
	}
	for _, c := range team {
		if Can(admin, c) {
			t.Errorf("admin must not hold %s", c)
		}
	}
	if Can(admin, "nope") {
		t.Error("unknown cap")
	}

	// Staff holds exactly what the role lists, and never non-delegable ones,
	// even if a bad row lists them.
	for _, c := range companyDelegable {
		st := subj(staffU("s", c))
		for _, o := range companyDelegable {
			if Can(st, o) != (o == c) {
				t.Errorf("staff with %s: Can(%s) wrong", c, o)
			}
		}
	}
	bad := subj(staffU("s", append(append([]Capability{}, nonDelegable...), team...)...))
	for _, c := range append(append([]Capability{}, nonDelegable...), team...) {
		if Can(bad, c) {
			t.Errorf("staff must never hold %s", c)
		}
	}

	master, member := subj(masterU("m", cl1)), subj(memberU("o", cl1, AccessSelected))
	for _, c := range team {
		if !Can(master, c) {
			t.Errorf("master lacks %s", c)
		}
		if Can(member, c) {
			t.Errorf("member has %s", c)
		}
	}
	for _, c := range append(append([]Capability{}, companyDelegable...), nonDelegable...) {
		if Can(master, c) || Can(member, c) {
			t.Errorf("client user holds company cap %s", c)
		}
	}

	// Inactive subjects hold nothing.
	for _, s := range []Subject{
		subj(mut3(adminU(), func(u *User) { u.Status = UserSuspended })),
		subj(mut3(staffU("s", CapClientsView), func(u *User) { u.Status = UserDeactivated })),
		subj(mut3(masterU("m", cl1), func(u *User) { u.Status = UserInvited })),
		{User: masterU("m", cl1)}, // no client
		{User: User{ID: "x", Kind: "weird", Status: UserActive}},
	} {
		for _, c := range append(append(companyDelegable, nonDelegable...), team...) {
			if Can(s, c) {
				t.Errorf("inactive subject %+v holds %s", s.User, c)
			}
		}
	}
	sc := subj(masterU("m", cl1))
	sc.Client.Status = ClientSuspended
	if Can(sc, CapTeamManage) {
		t.Error("suspended client master must hold nothing")
	}
	sc = subj(masterU("m", cl1))
	sc.Client.ID = cl2
	if Can(sc, CapTeamManage) {
		t.Error("client mismatch")
	}
	// Master with unset role is nothing.
	if Can(subj(mut3(masterU("m", cl1), func(u *User) { u.ClientRole = "" })), CapTeamManage) {
		t.Error("roleless")
	}

	if ValidateStaffCapabilities([]string{"clients.view", "audit.view"}) != nil {
		t.Error("valid caps rejected")
	}
	for _, c := range []string{"staff.manage", "team.manage", "nope"} {
		if ValidateStaffCapabilities([]string{"clients.view", c}) == nil {
			t.Errorf("%s accepted", c)
		}
	}
}

func TestTeamActivityScope(t *testing.T) {
	tests := []struct {
		s    Subject
		want ActivityScope
	}{
		{subj(masterU("m", cl1)), ActivityClient},
		{subj(memberU("o", cl1, AccessSelected)), ActivitySelf},
		{subj(adminU()), ActivityNone},
		{subj(staffU("s")), ActivityNone},
		{subj(mut3(masterU("m", cl1), func(u *User) { u.Status = UserSuspended })), ActivityNone},
		{subj(mut3(masterU("m", cl1), func(u *User) { u.ClientRole = "" })), ActivityNone},
	}
	for i, c := range tests {
		if got := TeamActivityScope(c.s); got != c.want {
			t.Errorf("%d: got %v want %v", i, got, c.want)
		}
	}
}

func is(err, want error) bool { return errors.Is(err, want) }

func TestI8TeamScope(t *testing.T) {
	dana := subj(masterU("dana", cl1))
	omar := memberU("omar", cl1, AccessSelected)
	priya := masterU("priya", cl2)
	priyaMember := memberU("pm", cl2, AccessSelected)
	staff := staffU("st", CapUsersManage)
	adm := adminU()
	member := subj(omar)

	// Invite.
	if err := CanInviteMember(dana, ""); err != nil {
		t.Error(err)
	}
	if err := CanInviteMember(dana, cl1); err != nil {
		t.Error(err)
	}
	if err := CanInviteMember(dana, cl2); !is(err, ErrNotFound) {
		t.Errorf("cross-client invite: %v", err)
	}
	if err := CanInviteMember(member, cl1); !is(err, ErrForbidden) {
		t.Errorf("member invite: %v", err)
	}
	if err := CanInviteMember(subj(adm), cl1); !is(err, ErrForbidden) {
		t.Errorf("admin invite via team: %v", err)
	}

	// Manage.
	for name, fn := range map[string]func(Subject, User) error{
		"manage": CanManageMember, "accessmode": CanSetMemberAccessMode, "transfer": CanTransferMaster,
	} {
		if err := fn(dana, omar); err != nil {
			t.Errorf("%s own member: %v", name, err)
		}
		for _, other := range []User{priya, priyaMember, staff, adm} {
			if err := fn(dana, other); !is(err, ErrNotFound) {
				t.Errorf("%s other-client/non-client target %s: %v", name, other.ID, err)
			}
		}
		if err := fn(dana, dana.User); !is(err, ErrForbidden) {
			t.Errorf("%s self: %v", name, err)
		}
		if err := fn(member, omar); !is(err, ErrForbidden) {
			t.Errorf("%s by member: %v", name, err)
		}
		if err := fn(subj(adm), omar); !is(err, ErrForbidden) {
			t.Errorf("%s by admin: %v", name, err)
		}
		sus := subj(masterU("dana", cl1))
		sus.Client.Status = ClientSuspended
		if err := fn(sus, omar); !is(err, ErrForbidden) {
			t.Errorf("%s suspended client: %v", name, err)
		}
		// Another master, if data were ever inconsistent, is not manageable.
		if err := fn(dana, masterU("dup", cl1)); !is(err, ErrForbidden) {
			t.Errorf("%s same-client master: %v", name, err)
		}
	}
	// Transfer needs an active target.
	if err := CanTransferMaster(dana, mut3(omar, func(u *User) { u.Status = UserSuspended })); !is(err, ErrForbidden) {
		t.Errorf("transfer to suspended: %v", err)
	}
	// Managing a suspended member (to reactivate) is allowed.
	if err := CanManageMember(dana, mut3(omar, func(u *User) { u.Status = UserSuspended })); err != nil {
		t.Errorf("reactivate: %v", err)
	}
	// A target with empty client_id never matches, even for an actor with empty ClientID.
	if err := CanManageMember(dana, User{ID: "z", Kind: KindClient, ClientRole: RoleMember}); !is(err, ErrNotFound) {
		t.Errorf("empty-client target: %v", err)
	}
}

func TestCanSetMemberAccess(t *testing.T) {
	dana := subj(masterU("dana", cl1))
	omar := memberU("omar", cl1, AccessSelected)
	proj := Project{ID: pj, Status: ProjectActive}
	grants := []Grant{clientGrant(cl1, ProfileContributor)}
	req := func(p Profile, c ...string) AccessRequest { return AccessRequest{p, c} }

	ok := []AccessRequest{req(ProfileContributor), req(ProfileReadOnly), req(ProfileUploadOnly), req(ProfileCustom, "list", "rename")}
	for _, r := range ok {
		if err := CanSetMemberAccess(t0, dana, omar, proj, grants, r); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if err := CanSetMemberAccess(t0, dana, omar, proj, grants, req(ProfileFull)); !is(err, ErrExceedsCeiling) {
		t.Errorf("full over contributor: %v", err)
	}
	if err := CanSetMemberAccess(t0, dana, omar, proj, grants, req(ProfileCustom, "list", "delete")); !is(err, ErrExceedsCeiling) {
		t.Errorf("custom delete: %v", err)
	}
	for _, r := range []AccessRequest{req("bogus"), req(ProfileCustom), req(ProfileCustom, "share"), req(ProfileCustom, "nope")} {
		if err := CanSetMemberAccess(t0, dana, omar, proj, grants, r); !is(err, ErrInvalid) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	// Share in custom is stripped, not counted against the ceiling.
	if err := CanSetMemberAccess(t0, dana, omar, proj, grants, req(ProfileCustom, "list", "share")); err != nil {
		t.Errorf("custom with share: %v", err)
	}
	// Project not granted to this client (or granted to another): 404.
	other := []Grant{clientGrant(cl2, ProfileFull)}
	if err := CanSetMemberAccess(t0, dana, omar, proj, other, req(ProfileReadOnly)); !is(err, ErrNotFound) {
		t.Errorf("other client's project: %v", err)
	}
	if err := CanSetMemberAccess(t0, dana, omar, proj, nil, req(ProfileReadOnly)); !is(err, ErrNotFound) {
		t.Errorf("no grant: %v", err)
	}
	// Direct grant to the actor does not count as the client's ceiling.
	if err := CanSetMemberAccess(t0, dana, omar, proj, []Grant{directGrant("dana", ProfileFull)}, req(ProfileReadOnly)); !is(err, ErrNotFound) {
		t.Errorf("direct grant: %v", err)
	}
	expired := mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.ExpiresAt = tp(t0) })
	revoked := mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.RevokedAt = tp(t0) })
	for _, g := range []Grant{expired, revoked} {
		if err := CanSetMemberAccess(t0, dana, omar, proj, []Grant{g}, req(ProfileReadOnly)); !is(err, ErrNotFound) {
			t.Errorf("inactive grant: %v", err)
		}
	}
	otherProj := []Grant{mut2(clientGrant(cl1, ProfileFull), func(g *Grant) { g.ProjectID = pj2 })}
	if err := CanSetMemberAccess(t0, dana, omar, proj, otherProj, req(ProfileReadOnly)); !is(err, ErrNotFound) {
		t.Errorf("grant on different project: %v", err)
	}
	for _, p := range []Project{{ID: pj, Status: ProjectDeleted}, {}} {
		if err := CanSetMemberAccess(t0, dana, omar, p, grants, req(ProfileReadOnly)); !is(err, ErrNotFound) {
			t.Errorf("project %+v: %v", p, err)
		}
	}
	// Cross-client target and wrong actor.
	if err := CanSetMemberAccess(t0, dana, memberU("pm", cl2, AccessSelected), proj, grants, req(ProfileReadOnly)); !is(err, ErrNotFound) {
		t.Errorf("cross-client target: %v", err)
	}
	if err := CanSetMemberAccess(t0, subj(omar), omar, proj, grants, req(ProfileReadOnly)); !is(err, ErrForbidden) {
		t.Errorf("member acting: %v", err)
	}
	if err := CanSetMemberAccess(t0, subj(adminU()), omar, proj, grants, req(ProfileReadOnly)); !is(err, ErrForbidden) {
		t.Errorf("admin via team: %v", err)
	}
}

func TestCompanyUserManagement(t *testing.T) {
	um := subj(staffU("s", CapUsersManage))
	if err := CanManageClientUser(um, masterU("x", cl2)); err != nil {
		t.Error(err) // any client
	}
	if err := CanManageClientUser(um, staffU("y")); !is(err, ErrForbidden) {
		t.Error("staff target needs staff.manage")
	}
	if err := CanManageClientUser(subj(staffU("s", CapClientsView)), masterU("x", cl1)); !is(err, ErrForbidden) {
		t.Error("no users.manage")
	}
	if err := CanManageClientUser(subj(masterU("m", cl1)), memberU("o", cl1, AccessSelected)); !is(err, ErrForbidden) {
		t.Error("master via company path")
	}
	if err := CanManageClientUser(subj(adminU()), memberU("o", cl2, AccessSelected)); err != nil {
		t.Error(err)
	}
	if err := CanManageStaff(subj(adminU()), staffU("y")); err != nil {
		t.Error(err)
	}
	if err := CanManageStaff(subj(adminU()), adminU()); !is(err, ErrForbidden) {
		t.Error("admin target")
	}
	if err := CanManageStaff(subj(staffU("s", CapUsersManage, CapStaffManage)), staffU("y")); !is(err, ErrForbidden) {
		t.Error("staff must never manage staff")
	}
}
