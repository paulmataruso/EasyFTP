// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

const (
	cl1 = "client-1"
	cl2 = "client-2"
	pj  = "proj-1"
	pj2 = "proj-2"
)

func tp(t time.Time) *time.Time { return &t }

func adminU() User {
	return User{ID: "admin", Kind: KindAdmin, Status: UserActive}
}

func staffU(id string, caps ...Capability) User {
	return User{ID: id, Kind: KindStaff, Status: UserActive, Capabilities: caps}
}

func masterU(id, client string) User {
	return User{ID: id, Kind: KindClient, Status: UserActive, ClientID: client, ClientRole: RoleMaster}
}

func memberU(id, client string, mode MemberAccessMode) User {
	return User{ID: id, Kind: KindClient, Status: UserActive, ClientID: client, ClientRole: RoleMember, MemberAccessMode: mode}
}

func subj(u User) Subject {
	s := Subject{User: u}
	if u.Kind == KindClient {
		s.Client = &Client{ID: u.ClientID, Name: "Client " + u.ClientID, Status: ClientActive}
	}
	return s
}

func snapFor(u User, grants ...Grant) Snapshot {
	return Snapshot{
		Subject:        subj(u),
		Project:        Project{ID: pj, Status: ProjectActive, ArchivedMode: ArchivedReadOnly, SharingEnabled: true},
		Grants:         grants,
		SharingEnabled: true,
	}
}

func clientGrant(client string, p Profile, custom ...string) Grant {
	return Grant{ID: "cg-" + client, ProjectID: pj, PrincipalType: PrincipalClient, PrincipalID: client,
		Profile: p, Permissions: custom, CanShare: true, CreatedBy: "company"}
}

func directGrant(user string, p Profile, custom ...string) Grant {
	return Grant{ID: "dg-" + user, ProjectID: pj, PrincipalType: PrincipalUser, PrincipalID: user,
		Profile: p, Permissions: custom, CanShare: true, CreatedBy: "company"}
}

func access(user string, p Profile, custom ...string) MemberAccess {
	return MemberAccess{UserID: user, ProjectID: pj, Profile: p, Permissions: custom, CreatedBy: "dana"}
}

func rule(id, path string, aud Audience, allowed ...string) FolderRule {
	return FolderRule{ID: id, ProjectID: pj, Path: path, Audience: aud, Allowed: allowed}
}

func eval(s Snapshot, path string) Decision { return Evaluate(s, path, t0) }

const (
	full        = PermAllFiles
	contributor = PermAllFiles &^ PermDelete
	readOnly    = PermList | PermDownload
	uploadOnly  = PermUpload | PermCreateDirs
)
