// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"fmt"
	"strings"
)

// PermSet is a set of atomic file permissions (permissions.md section 3.1).
type PermSet uint16

// Atomic permissions. Each constant is a one-element set.
const (
	PermList PermSet = 1 << iota
	PermDownload
	PermUpload
	PermOverwrite
	PermCreateDirs
	PermRename
	PermDelete
	PermCopy
	// PermShare is derived, never part of a profile. See Evaluate and D8.
	PermShare
)

// PermAllFiles is every permission except share.
const PermAllFiles = PermList | PermDownload | PermUpload | PermOverwrite |
	PermCreateDirs | PermRename | PermDelete | PermCopy

// PermAll is every permission including share.
const PermAll = PermAllFiles | PermShare

var permNames = []struct {
	bit  PermSet
	name string
}{
	{PermList, "list"},
	{PermDownload, "download"},
	{PermUpload, "upload"},
	{PermOverwrite, "overwrite"},
	{PermCreateDirs, "create_dirs"},
	{PermRename, "rename"},
	{PermDelete, "delete"},
	{PermCopy, "copy"},
	{PermShare, "share"},
}

// Has reports whether every permission in p is in s.
func (s PermSet) Has(p PermSet) bool { return p != 0 && s&p == p }

// Union returns s plus o.
func (s PermSet) Union(o PermSet) PermSet { return s | o }

// Intersect returns the permissions in both s and o.
func (s PermSet) Intersect(o PermSet) PermSet { return s & o }

// Minus returns s without the permissions in o.
func (s PermSet) Minus(o PermSet) PermSet { return s &^ o }

// SubsetOf reports whether s has nothing that o lacks.
func (s PermSet) SubsetOf(o PermSet) bool { return s&^o == 0 }

// Empty reports whether the set is empty.
func (s PermSet) Empty() bool { return s&PermAll == 0 }

// Names lists the permission names in canonical order.
func (s PermSet) Names() []string {
	var out []string
	for _, p := range permNames {
		if s&p.bit != 0 {
			out = append(out, p.name)
		}
	}
	return out
}

func (s PermSet) String() string {
	if s.Empty() {
		return "{}"
	}
	return "{" + strings.Join(s.Names(), ",") + "}"
}

// ParsePerm parses one permission name.
func ParsePerm(name string) (PermSet, bool) {
	for _, p := range permNames {
		if p.name == name {
			return p.bit, true
		}
	}
	return 0, false
}

// ParsePerms strictly parses a list of permission names; unknown names are an
// error. Use it when validating input.
func ParsePerms(names []string) (PermSet, error) {
	var s PermSet
	for _, n := range names {
		b, ok := ParsePerm(n)
		if !ok {
			return 0, fmt.Errorf("authz: unknown permission %q", n)
		}
		s |= b
	}
	return s, nil
}

// lenientPerms ignores unknown names (fail closed: they add nothing).
func lenientPerms(names []string) PermSet {
	var s PermSet
	for _, n := range names {
		if b, ok := ParsePerm(n); ok {
			s |= b
		}
	}
	return s
}

// Profile is a permission profile stored on grants and member access
// (database.md 4.2 CHECK values).
type Profile string

const (
	ProfileFull        Profile = "full"
	ProfileContributor Profile = "contributor"
	ProfileReadOnly    Profile = "read_only"
	ProfileUploadOnly  Profile = "upload_only"
	ProfileCustom      Profile = "custom"
)

// ProfilePerms expands a profile. Share is never included: it is derived
// (D8). For custom, "share" in the list is ignored for the same reason and
// unknown names add nothing. An unknown profile is the empty set.
func ProfilePerms(p Profile, custom []string) PermSet {
	switch p {
	case ProfileFull:
		return PermAllFiles
	case ProfileContributor:
		return PermAllFiles &^ PermDelete
	case ProfileReadOnly:
		return PermList | PermDownload
	case ProfileUploadOnly:
		return PermUpload | PermCreateDirs
	case ProfileCustom:
		return lenientPerms(custom) &^ PermShare
	}
	return 0
}

// ProfileMaySharePerm reports whether a member's own access profile lets them
// create share links (still subject to the client grant's can_share and the
// sharing switches). Share is derived, never stored, so the rule is: the
// profile must include download and at least one write permission. Read-only
// members (view and download only) therefore never share; full and
// contributor do; custom depends on its permission list.
func ProfileMaySharePerm(p Profile, custom []string) bool {
	ps := ProfilePerms(p, custom)
	return ps.Has(PermDownload) && ps&(PermUpload|PermOverwrite|PermCreateDirs|PermRename|PermDelete|PermCopy) != 0
}

// ValidProfile reports whether p is one of the five known profiles.
func ValidProfile(p Profile) bool {
	switch p {
	case ProfileFull, ProfileContributor, ProfileReadOnly, ProfileUploadOnly, ProfileCustom:
		return true
	}
	return false
}

// SFTPGoPermissions maps a set to SFTPGo per-directory permission names
// (permissions.md 3.1). Share is web-only and is omitted.
func SFTPGoPermissions(s PermSet) []string {
	var out []string
	add := func(p PermSet, names ...string) {
		if s&p != 0 {
			out = append(out, names...)
		}
	}
	add(PermList, "list")
	add(PermDownload, "download")
	add(PermUpload, "upload")
	add(PermOverwrite, "overwrite")
	add(PermCreateDirs, "create_dirs")
	add(PermRename, "rename_files", "rename_dirs")
	add(PermDelete, "delete_files", "delete_dirs")
	add(PermCopy, "copy")
	return out
}
