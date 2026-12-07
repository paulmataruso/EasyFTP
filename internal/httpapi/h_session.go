// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

var (
	companyCaps = []authz.Capability{
		authz.CapClientsView, authz.CapClientsManage, authz.CapUsersManage, authz.CapProjectsViewAll,
		authz.CapProjectsManage, authz.CapProjectsGrantsManage, authz.CapFilesAccessAll, authz.CapSharesManageAll,
		authz.CapAuditView, authz.CapAuditExport, authz.CapAuditVerify, authz.CapSettingsManage,
		authz.CapBrandingManage, authz.CapStaffManage, authz.CapSecurityManage, authz.CapProtocolsManage,
		authz.CapAuditSettings, authz.CapOwnershipTransfer,
	}
	teamCaps = []authz.Capability{
		authz.CapTeamInvite, authz.CapTeamManage, authz.CapTeamAccess, authz.CapTeamActivity, authz.CapTeamTransferMaster, authz.CapTeamProjectsCreate,
	}
)

// sessionInfo builds the SessionInfo document (login, accept, reauth, getSession).
func (c *core) sessionInfo(ctx context.Context, u *authn.User, s *authn.Session) (gen.SessionInfo, error) {
	id, err := ids.Parse(u.ID)
	if err != nil {
		return gen.SessionInfo{}, err
	}
	row, err := c.q.GetUserWithRole(ctx, id)
	if err != nil {
		return gen.SessionInfo{}, err
	}
	subj := authz.Subject{User: authz.User{
		ID: u.ID, Kind: authz.UserKind(row.Kind), Status: authz.UserStatus(row.Status),
		ClientRole: authz.ClientRole(row.ClientRole.String),
	}}
	for _, cp := range row.StaffCapabilities {
		subj.User.Capabilities = append(subj.User.Capabilities, authz.Capability(cp))
	}
	info := gen.SessionInfo{CsrfToken: c.d.CSRF.Token(s), Capabilities: []gen.Capability{}}

	su := gen.SessionUser{
		AllowedProtocols: []gen.Protocol{}, DisplayName: row.DisplayName, Id: gen.Uuid(row.ID.Bytes),
		Kind: gen.UserKind(row.Kind), MustChangePassword: row.MustChangePassword, Status: gen.UserStatus(row.Status),
		Username: row.Username, Preferences: &gen.UserPreferences{Theme: ptr(gen.Theme(row.ThemePreference))},
	}
	for _, p := range row.AllowedProtocols {
		su.AllowedProtocols = append(su.AllowedProtocols, gen.Protocol(p))
	}
	if row.Email.Valid {
		su.Email = &row.Email.String
	}
	if row.StaffRoleID.Valid {
		su.StaffRole = &gen.StaffRoleRef{Id: gen.Uuid(row.StaffRoleID.Bytes), Name: row.StaffRoleName.String}
	}
	sharing, err := c.q.GlobalSharingEnabled(ctx)
	if err != nil {
		return gen.SessionInfo{}, err
	}
	uploadReq := true
	if row.ClientID.Valid {
		cl, err := c.q.GetClient(ctx, row.ClientID)
		if err != nil {
			return gen.SessionInfo{}, err
		}
		su.Client = &gen.ClientRef{Id: gen.Uuid(cl.ID.Bytes), Name: cl.Name}
		role := gen.ClientRole(row.ClientRole.String)
		su.ClientRole = &role
		subj.Client = &authz.Client{ID: ids.String(cl.ID), Status: authz.ClientStatus(cl.Status)}
		subj.User.ClientID = ids.String(cl.ID)
		sharing = sharing && cl.SharingEnabled
		uploadReq = cl.UploadRequestsEnabled
	}
	info.User = su
	canCreate := false
	if subj.User.Kind == authz.KindClient && authz.Can(subj, authz.CapTeamProjectsCreate) {
		pol, err := c.clientProjectPolicy(ctx)
		if err != nil {
			return gen.SessionInfo{}, err
		}
		canCreate = pol.Enabled
	}

	for _, cp := range companyCaps {
		if authz.Can(subj, cp) {
			info.Capabilities = append(info.Capabilities, gen.Capability(cp))
		}
	}
	if subj.User.Kind == authz.KindClient {
		cc := []gen.ClientCapability{}
		for _, cp := range teamCaps {
			if authz.Can(subj, cp) {
				cc = append(cc, gen.ClientCapability(cp))
			}
		}
		info.ClientCapabilities = &cc
	}

	info.Session.Id = gen.Uuid(mustUUID(s.ID))
	info.Session.CreatedAt = s.CreatedAt.UTC()
	info.Session.IdleExpiresAt = s.IdleExpiresAt.UTC()
	info.Session.AbsoluteExpiresAt = s.AbsoluteExpiresAt.UTC()
	if until, ok := c.reauth.get(s.ID); ok && c.now().Before(until) {
		t := until.UTC()
		info.Session.ReauthValidUntil = &t
	}

	if info.Features.ProtocolsAvailable, err = c.acctProtocolsAvailable(ctx, row.AllowedProtocols, row.ClientID); err != nil {
		return gen.SessionInfo{}, err
	}
	info.Features.SharingEnabled = sharing
	info.Features.CanCreateProjects = ptr(canCreate)
	info.Features.ClamavEnabled = ptr(c.d.ClamAV)
	info.Features.InsecureTransport = ptr(c.d.TLSMode == "http")
	info.Features.UploadRequestsEnabled = ptr(uploadReq && sharing)
	emailOK, err := c.emailConfigured(ctx)
	if err != nil {
		return gen.SessionInfo{}, err
	}
	info.Features.EmailConfigured = ptr(emailOK)
	trashDays, err := c.trashRetentionDays(ctx)
	if err != nil {
		return gen.SessionInfo{}, err
	}
	info.Features.TrashRetentionDays = ptr(trashDays)
	if subj.User.Kind != authz.KindClient {
		gs, err := c.acctGlobalProtocols(ctx)
		if err != nil {
			return gen.SessionInfo{}, err
		}
		enabled := []gen.Protocol{}
		for _, p := range []gen.Protocol{gen.ProtocolSftp, gen.ProtocolFtps, gen.ProtocolFtp, gen.ProtocolWebdav} {
			if gs.enabled[string(p)] {
				enabled = append(enabled, p)
			}
		}
		info.Features.ProtocolsEnabled = &enabled
	}
	return info, nil
}

func ptr[T any](v T) *T { return &v }

func mustUUID(s string) [16]byte {
	u, _ := ids.Parse(s)
	return u.Bytes
}

// GetSession implements GET /auth/session.
func (s *Server) GetSession(ctx context.Context, _ gen.GetSessionRequestObject) (gen.GetSessionResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	info, err := s.sessionInfo(ctx, p.User, p.Session)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetSession200JSONResponse(info), nil
}

// withCookie wraps a response so a Set-Cookie header is sent with it.
type cookieHeader struct{ cookie *http.Cookie }

func (c cookieHeader) apply(w http.ResponseWriter) {
	if c.cookie != nil {
		http.SetCookie(w, c.cookie)
	}
}
