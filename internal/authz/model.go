// SPDX-License-Identifier: AGPL-3.0-only

package authz

import (
	"errors"
	"time"
)

// Errors. ErrNotFound means "respond 404" (I3: not permitted and nonexistent
// are indistinguishable); ErrForbidden means the resource is visible to the
// caller but the action is not allowed.
var (
	ErrNotFound       = errors.New("authz: not found")
	ErrForbidden      = errors.New("authz: forbidden")
	ErrInvalid        = errors.New("authz: invalid request")
	ErrExceedsCeiling = errors.New("authz: exceeds client ceiling")
	ErrInvalidPath    = errors.New("authz: invalid path")
)

type UserKind string

const (
	KindAdmin  UserKind = "admin"
	KindStaff  UserKind = "staff"
	KindClient UserKind = "client"
)

type ClientRole string

const (
	RoleNone   ClientRole = ""
	RoleMaster ClientRole = "master"
	RoleMember ClientRole = "member"
)

type UserStatus string

const (
	UserInvited     UserStatus = "invited"
	UserActive      UserStatus = "active"
	UserSuspended   UserStatus = "suspended"
	UserDeactivated UserStatus = "deactivated"
)

type ClientStatus string

const (
	ClientActive    ClientStatus = "active"
	ClientSuspended ClientStatus = "suspended"
	ClientArchived  ClientStatus = "archived"
)

type ProjectStatus string

const (
	ProjectActive   ProjectStatus = "active"
	ProjectArchived ProjectStatus = "archived"
	ProjectDeleted  ProjectStatus = "deleted"
)

type ArchivedMode string

const (
	ArchivedReadOnly ArchivedMode = "read_only"
	ArchivedHidden   ArchivedMode = "hidden"
)

type MemberAccessMode string

const (
	AccessAllClientProjects MemberAccessMode = "all_client_projects"
	AccessSelected          MemberAccessMode = "selected"
)

type PrincipalType string

const (
	PrincipalClient PrincipalType = "client"
	PrincipalUser   PrincipalType = "user"
)

type Audience string

const (
	AudienceClients   Audience = "clients"
	AudienceNonAdmins Audience = "non_admins"
	AudiencePrincipal Audience = "principal"
	// AudienceClientMembers is client users other than the client master.
	AudienceClientMembers Audience = "client_members"
)

// User mirrors app.users plus the resolved capabilities of the staff role.
type User struct {
	ID          string
	DisplayName string
	Kind        UserKind
	Status      UserStatus
	// ClientID and ClientRole are set iff Kind == KindClient.
	ClientID         string
	ClientRole       ClientRole
	MemberAccessMode MemberAccessMode // members only
	// Capabilities is staff_roles.capabilities of the user's role (staff only).
	// Non-delegable and unknown entries are ignored.
	Capabilities []Capability
}

// Client mirrors app.clients.
type Client struct {
	ID     string
	Name   string
	Status ClientStatus
}

// Subject is the actor: a user and, for client users, their client.
type Subject struct {
	User   User
	Client *Client
}

// Project mirrors app.projects.
type Project struct {
	ID             string
	Status         ProjectStatus
	ArchivedMode   ArchivedMode
	SharingEnabled bool
}

// Grant mirrors app.project_grants.
type Grant struct {
	ID            string
	ProjectID     string
	PrincipalType PrincipalType
	PrincipalID   string
	Profile       Profile
	Permissions   []string // profile == custom only
	CanShare      bool
	ExpiresAt     *time.Time
	CreatedBy     string
	RevokedAt     *time.Time
}

// MemberAccess mirrors app.client_member_access.
type MemberAccess struct {
	UserID      string
	ProjectID   string
	Profile     Profile
	Permissions []string
	CreatedBy   string
	RevokedAt   *time.Time
}

// FolderRule mirrors app.folder_rules.
type FolderRule struct {
	ID            string
	ProjectID     string
	Path          string
	Audience      Audience
	PrincipalType PrincipalType
	PrincipalID   string
	Allowed       []string // intersection mask
}

// Snapshot is everything needed to evaluate one (subject, project). A SQL
// layer fills it; slices may contain unrelated rows, which are ignored.
type Snapshot struct {
	Subject      Subject
	Project      Project
	Grants       []Grant        // grants on the project (any principal, any state)
	MemberAccess []MemberAccess // for the subject (any project)
	Rules        []FolderRule   // rules on the project
	// SharingEnabled is the global sharing switch. The zero value is off, so a
	// loader that forgets to set it fails closed. D8 default is on.
	SharingEnabled bool
}
