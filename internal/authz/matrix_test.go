// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"fmt"
	"testing"
	"time"
)

// The oracle below re-implements section 3.4 with string sets and no shared
// code with Evaluate (apart from the profile tables, which are restated), so
// the combinatorial matrix cross-checks the bit-set implementation.

type sset map[string]bool

func newSet(n ...string) sset {
	s := sset{}
	for _, x := range n {
		s[x] = true
	}
	return s
}
func (s sset) clone() sset {
	o := sset{}
	for k := range s {
		o[k] = true
	}
	return o
}
func (s sset) inter(o sset) sset {
	r := sset{}
	for k := range s {
		if o[k] {
			r[k] = true
		}
	}
	return r
}
func (s sset) union(o sset) sset {
	r := s.clone()
	for k := range o {
		r[k] = true
	}
	return r
}

var oracleFull = []string{"list", "download", "upload", "overwrite", "create_dirs", "rename", "delete", "copy"}

func oracleProfile(p Profile) sset {
	switch p {
	case ProfileFull:
		return newSet(oracleFull...)
	case ProfileContributor:
		s := newSet(oracleFull...)
		delete(s, "delete")
		return s
	case ProfileReadOnly:
		return newSet("list", "download")
	case ProfileUploadOnly:
		return newSet("upload", "create_dirs")
	case ProfileCustom:
		return newSet("list", "upload", "download")
	}
	return sset{}
}

func toSet(s sset) PermSet {
	var p PermSet
	for k := range s {
		b, _ := ParsePerm(k)
		p |= b
	}
	return p
}

type matrixCfg struct {
	subject   string // admin, staffAll, staffNone, master, memberAll, memberSel, memberSelNoRow
	ceiling   string // "none" or profile
	canShare  bool
	row       Profile
	rule      string // none, clientsRO, nonAdminsList, principalSelf, otherProject, siblingPath
	status    string // ok, userSusp, clientSusp, expired, revoked, archivedRO, archivedHidden, deleted
	direct    string // none, read_only, upload_only
	sharingOn bool
	pathDeep  bool
}

func (c matrixCfg) build() (Snapshot, string) {
	var u User
	switch c.subject {
	case "admin":
		u = adminU()
	case "staffAll":
		u = staffU("u", CapFilesAccessAll)
	case "staffNone":
		u = staffU("u", CapClientsView)
	case "master":
		u = masterU("u", cl1)
	case "memberAll":
		u = memberU("u", cl1, AccessAllClientProjects)
	default:
		u = memberU("u", cl1, AccessSelected)
	}
	if c.status == "userSusp" {
		u.Status = UserSuspended
	}
	s := snapFor(u)
	s.SharingEnabled = c.sharingOn
	if c.status == "clientSusp" && s.Subject.Client != nil {
		s.Subject.Client.Status = ClientSuspended
	}
	if c.ceiling != "none" {
		g := clientGrant(cl1, Profile(c.ceiling), "list", "upload", "download")
		g.CanShare = c.canShare
		switch c.status {
		case "expired":
			g.ExpiresAt = tp(t0.Add(-time.Second))
		case "revoked":
			g.RevokedAt = tp(t0.Add(-time.Second))
		}
		s.Grants = append(s.Grants, g)
	}
	if c.direct != "none" {
		g := directGrant("u", Profile(c.direct))
		g.CanShare = c.canShare
		switch c.status {
		case "expired":
			g.ExpiresAt = tp(t0)
		case "revoked":
			g.RevokedAt = tp(t0)
		}
		s.Grants = append(s.Grants, g)
	}
	if c.subject == "memberSel" && c.row != "" {
		s.MemberAccess = []MemberAccess{access("u", c.row, "list", "upload", "download")}
	}
	switch c.status {
	case "archivedRO":
		s.Project.Status = ProjectArchived
	case "archivedHidden":
		s.Project.Status = ProjectArchived
		s.Project.ArchivedMode = ArchivedHidden
	case "deleted":
		s.Project.Status = ProjectDeleted
	}
	path := "/Other"
	if c.pathDeep {
		path = "/A/deep/file.txt"
	}
	switch c.rule {
	case "clientsRO":
		s.Rules = []FolderRule{rule("r", "/A", AudienceClients, "list", "download", "share")}
	case "nonAdminsList":
		s.Rules = []FolderRule{rule("r", "/A", AudienceNonAdmins, "list")}
	case "principalSelf":
		s.Rules = []FolderRule{prule("r", "/A", PrincipalUser, "u", "download", "upload")}
	case "otherProject":
		r := rule("r", "/A", AudienceClients, "list")
		r.ProjectID = pj2
		s.Rules = []FolderRule{r}
	case "siblingPath":
		s.Rules = []FolderRule{rule("r", "/Ab", AudienceClients, "list")}
	}
	return s, path
}

func (c matrixCfg) oracle(path string) PermSet {
	isClient := c.subject == "master" || c.subject == "memberAll" || c.subject == "memberSel" || c.subject == "memberSelNoRow"
	if c.status == "userSusp" || (isClient && c.status == "clientSusp") || c.status == "deleted" {
		return 0
	}
	sharingOn := c.sharingOn && true
	if c.subject == "admin" || c.subject == "staffAll" {
		p := newSet(oracleFull...)
		if sharingOn {
			p["share"] = true
		}
		return toSet(p)
	}
	if c.status == "archivedHidden" {
		return 0
	}
	active := c.status != "expired" && c.status != "revoked"
	perms := sset{}
	shareOK := false
	if isClient && c.ceiling != "none" && active {
		ceil := oracleProfile(Profile(c.ceiling))
		var cp sset
		switch c.subject {
		case "master", "memberAll":
			cp = ceil
		case "memberSel":
			if c.row == "" {
				cp = sset{}
			} else {
				cp = ceil.inter(oracleProfile(c.row))
			}
		}
		perms = perms.union(cp)
		memberMaySeeShare := c.subject != "memberSel" || c.row != "read_only"
		if c.canShare && memberMaySeeShare && cp["download"] {
			shareOK = true
		}
	}
	if c.direct != "none" && active {
		dp := oracleProfile(Profile(c.direct))
		perms = perms.union(dp)
		if c.canShare && dp["download"] {
			shareOK = true
		}
	}
	if len(perms) == 0 {
		return 0
	}
	if shareOK && sharingOn && perms["download"] {
		perms["share"] = true
	}
	if c.pathDeep {
		switch c.rule {
		case "clientsRO":
			if isClient {
				perms = perms.inter(newSet("list", "download", "share"))
			}
		case "nonAdminsList":
			perms = perms.inter(newSet("list"))
		case "principalSelf":
			perms = perms.inter(newSet("download", "upload"))
		}
	}
	if c.status == "archivedRO" {
		perms = perms.inter(newSet("list", "download"))
	}
	if perms["share"] && !perms["download"] {
		delete(perms, "share")
	}
	return toSet(perms)
}

func TestMatrixAgainstOracle(t *testing.T) {
	subjects := []string{"admin", "staffAll", "staffNone", "master", "memberAll", "memberSel", "memberSelNoRow"}
	ceilings := []string{"none", "full", "contributor", "read_only", "upload_only", "custom"}
	rows := []Profile{"", ProfileFull, ProfileContributor, ProfileReadOnly, ProfileUploadOnly, ProfileCustom}
	rules := []string{"none", "clientsRO", "nonAdminsList", "principalSelf", "otherProject", "siblingPath"}
	statuses := []string{"ok", "userSusp", "clientSusp", "expired", "revoked", "archivedRO", "archivedHidden", "deleted"}
	directs := []string{"none", "read_only", "upload_only"}
	n := 0
	for _, sub := range subjects {
		for _, ce := range ceilings {
			for _, row := range rows {
				if row != "" && sub != "memberSel" {
					continue
				}
				if sub == "memberSelNoRow" && row != "" {
					continue
				}
				for _, ru := range rules {
					for _, st := range statuses {
						for _, di := range directs {
							for _, cs := range []bool{true, false} {
								for _, so := range []bool{true, false} {
									for _, deep := range []bool{true, false} {
										cfg := matrixCfg{sub, ce, cs, row, ru, st, di, so, deep}
										snap, path := cfg.build()
										got := Evaluate(snap, path, t0).Permissions
										want := cfg.oracle(path)
										n++
										if got != want {
											t.Fatalf("%+v\n got  %v\n want %v", cfg, got, want)
										}
										// Re-evaluation is deterministic.
										if again := Evaluate(snap, path, t0).Permissions; again != got {
											t.Fatalf("non-deterministic: %s", fmt.Sprint(cfg))
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d matrix cases", n)
}
