// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ---------------------------------------------------------------- capability registry

type staffCapMeta struct{ label, desc, group string }

// staffCapInfo labels the company capabilities for the role matrix.
var staffCapInfo = map[authz.Capability]staffCapMeta{
	authz.CapClientsView:          {"View clients", "See clients, their contacts and users.", "Clients and people"},
	authz.CapClientsManage:        {"Manage clients", "Create, edit, suspend and archive clients.", "Clients and people"},
	authz.CapUsersManage:          {"Manage client users", "Invite, edit, suspend and reset client users.", "Clients and people"},
	authz.CapProjectsViewAll:      {"View all projects", "See every project, whether or not granted.", "Projects"},
	authz.CapProjectsManage:       {"Manage projects", "Create, edit, archive and delete projects.", "Projects"},
	authz.CapProjectsGrantsManage: {"Manage project access", "Grant and revoke project access.", "Projects"},
	authz.CapFilesAccessAll:       {"Access all files", "Open files in every project; also applies to protocol access.", "Files"},
	authz.CapSharesManageAll:      {"Manage all shares", "See and revoke every share link.", "Files"},
	authz.CapAuditView:            {"View audit log", "Read the audit log.", "Audit"},
	authz.CapAuditExport:          {"Export audit log", "Download audit exports.", "Audit"},
	authz.CapAuditVerify:          {"Verify audit log", "Run audit chain verification.", "Audit"},
	authz.CapSettingsManage:       {"Manage settings", "Change portal settings.", "Settings"},
	authz.CapBrandingManage:       {"Manage branding", "Change the portal branding.", "Settings"},
	authz.CapStaffManage:          {"Manage staff", "Create staff and roles. Portal admin only.", "Administration"},
	authz.CapSecurityManage:       {"Manage security", "Change security policy. Portal admin only.", "Administration"},
	authz.CapProtocolsManage:      {"Manage protocols", "Enable file protocols. Portal admin only.", "Administration"},
	authz.CapAuditSettings:        {"Audit settings", "Change audit retention and sinks. Portal admin only.", "Administration"},
	authz.CapOwnershipTransfer:    {"Transfer ownership", "Hand the portal admin role to a staff member. Portal admin only.", "Administration"},
}

// ListCapabilities implements GET /admin/capabilities.
func (s *Server) ListCapabilities(ctx context.Context, _ gen.ListCapabilitiesRequestObject) (gen.ListCapabilitiesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.usersRequireAny(ctx, authz.CapStaffManage, authz.CapUsersManage); err != nil {
		return nil, err
	}
	items := make([]gen.CapabilityInfo, 0, len(companyCaps))
	for _, c := range companyCaps {
		m := staffCapInfo[c]
		items = append(items, gen.CapabilityInfo{
			Key: gen.Capability(c), Label: m.label, Description: ptr(m.desc), Group: ptr(m.group), Delegable: authz.IsDelegable(c),
		})
	}
	return gen.ListCapabilities200JSONResponse{Items: items}, nil
}

// ---------------------------------------------------------------- roles

func staffRoleGen(id pgtype.UUID, name string, caps []string, builtIn bool, members int64, created, updated pgtype.Timestamptz) gen.StaffRole {
	r := gen.StaffRole{Id: gen.Uuid(id.Bytes), Name: name, BuiltIn: builtIn, MemberCount: int(members), Capabilities: make([]gen.Capability, 0, len(caps))}
	for _, c := range caps {
		r.Capabilities = append(r.Capabilities, gen.Capability(c))
	}
	if created.Valid {
		t := created.Time.UTC()
		r.CreatedAt = &t
	}
	if updated.Valid {
		t := updated.Time.UTC()
		r.UpdatedAt = &t
	}
	return r
}

func (s *Server) staffRoleLoad(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (gen.StaffRole, error) {
	r, err := q.GetStaffRole(ctx, id)
	if err != nil {
		return gen.StaffRole{}, err
	}
	return staffRoleGen(r.ID, r.Name, r.Capabilities, r.BuiltIn, r.MemberCount, r.CreatedAt, r.UpdatedAt), nil
}

// staffRoleCheck validates a role document: name and delegable capabilities only.
func staffRoleCheck(b *gen.StaffRoleWrite) (string, []string, error) {
	name := strings.TrimSpace(b.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", nil, validation("name", "invalid", "A name of 1 to 80 characters is required")
	}
	caps := make([]string, 0, len(b.Capabilities))
	for _, c := range b.Capabilities {
		if !slices.Contains(caps, string(c)) {
			caps = append(caps, string(c))
		}
	}
	for _, c := range caps {
		if !slices.Contains(companyCaps, authz.Capability(c)) {
			return "", nil, validation("capabilities", "unknown_capability", "Unknown capability "+c)
		}
	}
	if err := authz.ValidateStaffCapabilities(caps); err != nil {
		p := validation("capabilities", "capability_not_delegable", "Only delegable capabilities may be given to staff roles")
		p.Code = "capability_not_delegable"
		return "", nil, p
	}
	slices.Sort(caps)
	return name, caps, nil
}

// ListStaffRoles implements GET /admin/staff-roles.
func (s *Server) ListStaffRoles(ctx context.Context, _ gen.ListStaffRolesRequestObject) (gen.ListStaffRolesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.usersRequireAny(ctx, authz.CapStaffManage, authz.CapUsersManage); err != nil {
		return nil, err
	}
	rows, err := s.q.ListStaffRoles(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	items := make([]gen.StaffRole, 0, len(rows))
	for _, r := range rows {
		items = append(items, staffRoleGen(r.ID, r.Name, r.Capabilities, r.BuiltIn, r.MemberCount, r.CreatedAt, r.UpdatedAt))
	}
	return gen.ListStaffRoles200JSONResponse{Items: items}, nil
}

// GetStaffRole implements GET /admin/staff-roles/{role_id}.
func (s *Server) GetStaffRole(ctx context.Context, req gen.GetStaffRoleRequestObject) (gen.GetStaffRoleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapStaffManage); err != nil {
		return nil, err
	}
	r, err := s.staffRoleLoad(ctx, s.q, usersPG(req.RoleId))
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetStaffRole200JSONResponse(r), nil
}

// CreateStaffRole implements POST /admin/staff-roles.
func (s *Server) CreateStaffRole(ctx context.Context, req gen.CreateStaffRoleRequestObject) (gen.CreateStaffRoleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapStaffManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	name, caps, err := staffRoleCheck(req.Body)
	if err != nil {
		return nil, err
	}
	id := ids.NewUUID()
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := store.Queries(tx).CreateStaffRole(ctx, sqlc.CreateStaffRoleParams{ID: id, Name: name, Capabilities: caps}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "admin.staff_role.created", audit.OutcomeSuccess,
			auditlog.Object("staff_role", ids.String(id), name), auditlog.NewValue(map[string]any{"name": name, "capabilities": caps})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	r, err := s.staffRoleLoad(ctx, s.q, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CreateStaffRole201JSONResponse(r), nil
}

func roleBuiltInErr() *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: "role_built_in"}
}

// UpdateStaffRole implements PATCH /admin/staff-roles/{role_id}.
func (s *Server) UpdateStaffRole(ctx context.Context, req gen.UpdateStaffRoleRequestObject) (gen.UpdateStaffRoleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapStaffManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	name, caps, err := staffRoleCheck(req.Body)
	if err != nil {
		return nil, err
	}
	id := usersPG(req.RoleId)
	var holders []pgtype.UUID
	err = s.tx(ctx, func(tx pgx.Tx) error {
		holders = nil
		q := store.Queries(tx)
		cur, err := q.GetStaffRole(ctx, id)
		if err != nil {
			return err
		}
		if cur.BuiltIn {
			return roleBuiltInErr()
		}
		if _, err := q.UpdateStaffRole(ctx, sqlc.UpdateStaffRoleParams{ID: id, Name: usersText(name), Capabilities: caps}); err != nil {
			return err
		}
		prev := append([]string(nil), cur.Capabilities...)
		slices.Sort(prev)
		if !slices.Equal(prev, caps) {
			if holders, err = q.ListStaffRoleHolderIDs(ctx, id); err != nil {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "admin.staff_role.changed", audit.OutcomeSuccess,
			auditlog.Object("staff_role", ids.String(id), name),
			auditlog.Previous(map[string]any{"name": cur.Name, "capabilities": prev}),
			auditlog.NewValue(map[string]any{"name": name, "capabilities": caps})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	// Every holder's effective capabilities (files.access_all drives the SFTPGo
	// definition) just changed.
	for _, h := range holders {
		s.prop.UserChanged(ids.String(h))
	}
	r, err := s.staffRoleLoad(ctx, s.q, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateStaffRole200JSONResponse(r), nil
}

// DeleteStaffRole implements DELETE /admin/staff-roles/{role_id}.
func (s *Server) DeleteStaffRole(ctx context.Context, req gen.DeleteStaffRoleRequestObject) (gen.DeleteStaffRoleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapStaffManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	id := usersPG(req.RoleId)
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetStaffRole(ctx, id)
		if err != nil {
			return err
		}
		if cur.BuiltIn {
			return roleBuiltInErr()
		}
		n, err := q.CountStaffWithRole(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return &ProblemError{Status: http.StatusConflict, Code: "role_in_use"}
		}
		if rows, err := q.DeleteStaffRole(ctx, id); err != nil {
			return err
		} else if rows == 0 {
			return store.ErrNotFound
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "admin.staff_role.deleted", audit.OutcomeSuccess,
			auditlog.Object("staff_role", ids.String(id), cur.Name),
			auditlog.Previous(map[string]any{"name": cur.Name, "capabilities": cur.Capabilities})))
	})
	if err != nil {
		if errors.Is(err, store.ErrReferenced) {
			return nil, &ProblemError{Status: http.StatusConflict, Code: "role_in_use"}
		}
		return nil, mapErr(err)
	}
	return gen.DeleteStaffRole204Response{}, nil
}
