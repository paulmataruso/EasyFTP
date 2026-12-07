// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"math/rand"
	"testing"
	"time"
)

// chooser abstracts a source of choices: math/rand for property tests, a byte
// stream for fuzzing.
type chooser interface{ n(k int) int }

type randChooser struct{ r *rand.Rand }

func (c randChooser) n(k int) int { return c.r.Intn(k) }

type byteChooser struct {
	b []byte
	i int
}

func (c *byteChooser) n(k int) int {
	if c.i >= len(c.b) {
		return 0
	}
	v := int(c.b[c.i])
	c.i++
	return v % k
}

var (
	genProfiles = []Profile{ProfileFull, ProfileContributor, ProfileReadOnly, ProfileUploadOnly, ProfileCustom, "bogus"}
	genPerms    = []string{"list", "download", "upload", "overwrite", "create_dirs", "rename", "delete", "copy", "share", "junk"}
	genPaths    = []string{"/", "/A", "/A/b", "/A/b/c.txt", "/B", "/a", "/Ab", "/A/../x", "A//b/", ""}
	genKinds    = []UserKind{KindAdmin, KindStaff, KindClient, KindClient, KindClient}
)

func genPermList(c chooser) []string {
	var out []string
	for i, k := 0, c.n(5); i < k; i++ {
		out = append(out, genPerms[c.n(len(genPerms))])
	}
	return out
}

func genTime(c chooser) *time.Time {
	switch c.n(4) {
	case 0:
		return tp(t0.Add(-time.Hour))
	case 1:
		return tp(t0)
	case 2:
		return tp(t0.Add(time.Hour))
	}
	return nil
}

func genSnapshot(c chooser) Snapshot {
	u := User{ID: "u", Kind: genKinds[c.n(len(genKinds))], Status: []UserStatus{UserActive, UserActive, UserActive, UserSuspended, UserInvited, UserDeactivated}[c.n(6)]}
	switch u.Kind {
	case KindClient:
		u.ClientID = cl1
		u.ClientRole = []ClientRole{RoleMaster, RoleMember, RoleMember, RoleNone}[c.n(4)]
		u.MemberAccessMode = []MemberAccessMode{AccessAllClientProjects, AccessSelected, ""}[c.n(3)]
	case KindStaff:
		if c.n(3) == 0 {
			u.Capabilities = []Capability{CapFilesAccessAll}
		}
		if c.n(4) == 0 {
			u.Capabilities = append(u.Capabilities, CapStaffManage)
		}
	}
	s := snapFor(u)
	if u.Kind == KindClient {
		s.Subject.Client.Status = []ClientStatus{ClientActive, ClientActive, ClientSuspended, ClientArchived}[c.n(4)]
	}
	s.Project.Status = []ProjectStatus{ProjectActive, ProjectActive, ProjectArchived, ProjectDeleted}[c.n(4)]
	s.Project.ArchivedMode = []ArchivedMode{ArchivedReadOnly, ArchivedHidden}[c.n(2)]
	s.Project.SharingEnabled = c.n(4) != 0
	s.SharingEnabled = c.n(4) != 0
	for i, k := 0, c.n(5); i < k; i++ {
		g := Grant{ID: "g", ProjectID: []string{pj, pj, pj2}[c.n(3)], Profile: genProfiles[c.n(len(genProfiles))],
			Permissions: genPermList(c), CanShare: c.n(3) != 0, ExpiresAt: genTime(c), CreatedBy: "co"}
		if c.n(5) == 0 {
			g.RevokedAt = genTime(c)
		}
		if c.n(2) == 0 {
			g.PrincipalType, g.PrincipalID = PrincipalClient, []string{cl1, cl2}[c.n(2)]
		} else {
			g.PrincipalType, g.PrincipalID = PrincipalUser, []string{"u", "other"}[c.n(2)]
		}
		s.Grants = append(s.Grants, g)
	}
	for i, k := 0, c.n(3); i < k; i++ {
		m := MemberAccess{UserID: []string{"u", "other"}[c.n(2)], ProjectID: []string{pj, pj2}[c.n(2)],
			Profile: genProfiles[c.n(len(genProfiles))], Permissions: genPermList(c)}
		if c.n(4) == 0 {
			m.RevokedAt = tp(t0)
		}
		s.MemberAccess = append(s.MemberAccess, m)
	}
	for i, k := 0, c.n(4); i < k; i++ {
		r := FolderRule{ID: string(rune('a' + i)), ProjectID: []string{pj, pj, pj2}[c.n(3)], Path: genPaths[c.n(len(genPaths))],
			Audience: []Audience{AudienceClients, AudienceNonAdmins, AudiencePrincipal, "weird"}[c.n(4)], Allowed: genPermList(c)}
		r.PrincipalType, r.PrincipalID = []PrincipalType{PrincipalUser, PrincipalClient, "x"}[c.n(3)], []string{"u", cl1, "o"}[c.n(3)]
		s.Rules = append(s.Rules, r)
	}
	return s
}

func isBypass(s Snapshot) bool { return Can(s.Subject, CapFilesAccessAll) }

func clone(s Snapshot) Snapshot {
	s.Grants = append([]Grant(nil), s.Grants...)
	s.MemberAccess = append([]MemberAccess(nil), s.MemberAccess...)
	s.Rules = append([]FolderRule(nil), s.Rules...)
	return s
}

// checkInvariants asserts the properties from permissions.md for one case.
func checkInvariants(t *testing.T, s Snapshot, path string) {
	t.Helper()
	d := Evaluate(s, path, t0)
	u := s.Subject.User
	fail := func(format string, a ...any) {
		t.Helper()
		t.Fatalf(format+"\nsnapshot: %+v\npath %q decision %v reasons %+v", append(a, s, path, d.Permissions, d.Reasons)...)
	}

	if d.Permissions&^PermAll != 0 {
		fail("stray bits")
	}
	if d.Permissions.Has(PermShare) && !d.Permissions.Has(PermDownload) {
		fail("share without download")
	}
	if d.Permissions.Has(PermShare) && (!s.SharingEnabled || !s.Project.SharingEnabled) {
		fail("share with a sharing switch off (D8)")
	}
	// Determinism.
	if d2 := Evaluate(clone(s), path, t0); d2.Permissions != d.Permissions {
		fail("non-deterministic")
	}
	// Suspended subject / client, deleted project, bad path: nothing, for everyone.
	_, perr := NormalizePath(path)
	inactive := u.Status != UserActive ||
		(u.Kind == KindClient && s.Subject.Client.Status != ClientActive)
	if (inactive || s.Project.Status == ProjectDeleted || perr != nil) && d.Permissions != 0 {
		fail("inactive/deleted/invalid must get nothing")
	}
	if d.Permissions == 0 {
		return
	}
	if isBypass(s) {
		return
	}

	// Folder rules never widen.
	noRules := clone(s)
	noRules.Rules = nil
	if base := Evaluate(noRules, path, t0).Permissions; !d.Permissions.SubsetOf(base) {
		fail("folder rules widened: base %v", base)
	}
	// Archived is read-only.
	if s.Project.Status == ProjectArchived && !d.Permissions.SubsetOf(PermList|PermDownload) {
		fail("archived exceeds read-only")
	}
	// Without grants nothing flows: remove every grant and member row.
	none := clone(s)
	none.Grants = nil
	if got := Evaluate(none, path, t0).Permissions; got != 0 {
		fail("access without any grant")
	}
	// Other clients' grants and other users' rows are irrelevant (I1/I8).
	rel := clone(s)
	rel.Grants = rel.Grants[:0:0]
	for _, g := range s.Grants {
		mine := g.ProjectID == s.Project.ID &&
			((g.PrincipalType == PrincipalClient && u.Kind == KindClient && g.PrincipalID == u.ClientID) ||
				(g.PrincipalType == PrincipalUser && g.PrincipalID == u.ID))
		if mine {
			rel.Grants = append(rel.Grants, g)
		}
	}
	rel.MemberAccess = rel.MemberAccess[:0:0]
	for _, m := range s.MemberAccess {
		if m.UserID == u.ID && m.ProjectID == s.Project.ID {
			rel.MemberAccess = append(rel.MemberAccess, m)
		}
	}
	if got := Evaluate(rel, path, t0).Permissions; got != d.Permissions {
		fail("unrelated grants or member rows changed the result: %v", got)
	}

	// Member never exceeds the ceiling: with no direct grants a member's
	// permissions are a subset of the same snapshot evaluated as a master.
	if u.Kind == KindClient && u.ClientRole == RoleMember {
		noDirect := clone(s)
		noDirect.Grants = nil
		for _, g := range s.Grants {
			if g.PrincipalType == PrincipalClient {
				noDirect.Grants = append(noDirect.Grants, g)
			}
		}
		asMember := Evaluate(noDirect, path, t0).Permissions
		asMaster := noDirect
		asMaster.Subject.User.ClientRole = RoleMaster
		ceiling := Evaluate(asMaster, path, t0).Permissions
		if !asMember.SubsetOf(ceiling) {
			fail("member %v exceeds ceiling %v", asMember, ceiling)
		}
		// Selected mode with no rows: nothing from the ceiling.
		if u.MemberAccessMode != AccessAllClientProjects {
			noRows := clone(noDirect)
			noRows.MemberAccess = nil
			if got := Evaluate(noRows, path, t0).Permissions; got != 0 {
				fail("selected member without rows got %v", got)
			}
		}
	}

	// D8: without any can_share grant there is no share.
	anyShare := false
	for _, g := range s.Grants {
		anyShare = anyShare || g.CanShare
	}
	if !anyShare && d.Permissions.Has(PermShare) {
		fail("share without can_share")
	}
	// Suspending the client or user removes everything.
	su := clone(s)
	su.Subject.User.Status = UserSuspended
	if Evaluate(su, path, t0).Permissions != 0 {
		fail("suspended user still has access")
	}
	// Expiry: at a time past every expiry, only non-expiring grants remain,
	// so access can only shrink.
	if later := Evaluate(s, path, t0.Add(1000*time.Hour)).Permissions; !later.SubsetOf(d.Permissions) {
		fail("access grew with time: %v", later)
	}
}

func TestPropertyRandom(t *testing.T) {
	r := rand.New(rand.NewSource(20261206))
	for i := 0; i < 60000; i++ {
		s := genSnapshot(randChooser{r})
		checkInvariants(t, s, genPaths[r.Intn(len(genPaths))])
	}
}

func FuzzEvaluateInvariants(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{2, 0, 1, 0, 0, 2, 3, 0, 0, 1, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{3, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 3, 2, 1, 0, 4, 4, 4, 4, 1, 1, 1, 1, 2, 2, 2, 9, 9, 9})
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20; i++ {
		b := make([]byte, 80)
		r.Read(b)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &byteChooser{b: data}
		s := genSnapshot(c)
		checkInvariants(t, s, genPaths[c.n(len(genPaths))])
	})
}

// A suspended client takes the whole team with it, including masters and
// direct grants (I7), across all subject shapes.
func TestSuspendedClientGetsNothing(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 5000; i++ {
		s := genSnapshot(randChooser{r})
		if s.Subject.User.Kind != KindClient {
			continue
		}
		s.Subject.Client.Status = ClientSuspended
		if p := Evaluate(s, "/A", t0).Permissions; p != 0 {
			t.Fatalf("%+v got %v", s, p)
		}
	}
}

// D8 exhaustively: share iff download, can_share, and both switches on.
func TestShareRulesD8(t *testing.T) {
	for _, prof := range []Profile{ProfileFull, ProfileContributor, ProfileReadOnly, ProfileUploadOnly, ProfileCustom} {
		for _, cs := range []bool{true, false} {
			for _, ps := range []bool{true, false} {
				for _, gs := range []bool{true, false} {
					g := clientGrant(cl1, prof, "list", "download")
					g.CanShare = cs
					s := snapFor(masterU("m", cl1), g)
					s.Project.SharingEnabled, s.SharingEnabled = ps, gs
					want := ProfilePerms(prof, g.Permissions).Has(PermDownload) && cs && ps && gs
					if got := eval(s, "/").CanShare(); got != want {
						t.Errorf("%s can_share=%v proj=%v global=%v: got %v want %v", prof, cs, ps, gs, got, want)
					}
				}
			}
		}
	}
}
