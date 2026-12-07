// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/notify"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authnstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ------------------------------------------------------------------ helpers

var usersNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

func usersPG(id gen.Uuid) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte(id), Valid: true} }

func usersConflict(code string) *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: code}
}

// usersErr adds the identity invariants to mapErr.
func usersErr(err error) error {
	switch {
	case errors.Is(err, store.ErrMasterExists):
		return usersConflict("master_exists")
	case errors.Is(err, store.ErrPortalAdminTaken):
		return usersConflict("admin_exists")
	}
	return mapErr(err)
}

// usersRequireAny records the decision and requires at least one of caps.
func (s *Server) usersRequireAny(ctx context.Context, caps ...authz.Capability) (authz.Subject, error) {
	markDecided(ctx)
	subj, err := s.subjectOf(ctx)
	if err != nil {
		return subj, err
	}
	for _, c := range caps {
		if authz.Can(subj, c) {
			return subj, nil
		}
	}
	return authz.Subject{}, s.authz.deny(ctx, "capability:"+string(caps[0]))
}

func (s *Server) subjectOf(ctx context.Context) (authz.Subject, error) {
	if _, ok := authnUser(ctx); !ok {
		return authz.Subject{}, errUnauthenticated()
	}
	return s.subject(ctx)
}

func authnUser(ctx context.Context) (*authn.User, bool) { return authn.UserFromContext(ctx) }

// usersAuthorizeTarget applies the "by kind" rule: client users need
// users.manage, staff staff.manage, and the portal admin can only be touched by
// the portal admin. protocols selects protocols.manage for staff and admin.
// Anything else is the uniform 404.
func (s *Server) usersAuthorizeTarget(ctx context.Context, subj authz.Subject, kind string, protocols bool) error {
	ok := false
	switch authz.UserKind(kind) {
	case authz.KindClient:
		ok = authz.Can(subj, authz.CapUsersManage)
	case authz.KindStaff:
		ok = authz.Can(subj, authz.CapStaffManage) && (!protocols || authz.Can(subj, authz.CapProtocolsManage))
	case authz.KindAdmin:
		ok = subj.User.Kind == authz.KindAdmin && authz.Can(subj, authz.CapStaffManage) && (!protocols || authz.Can(subj, authz.CapProtocolsManage))
	}
	if !ok {
		return s.authz.deny(ctx, "user_target")
	}
	return nil
}

var usersAllKinds = []string{"admin", "staff", "client"}

// usersLoad reads one user row with everything the documents need.
func usersLoad(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (sqlc.ListUsersAPIRow, error) {
	rows, err := q.ListUsersAPI(ctx, sqlc.ListUsersAPIParams{Kinds: usersAllKinds, OnlyID: id, Lim: 1})
	if err != nil {
		return sqlc.ListUsersAPIRow{}, err
	}
	if len(rows) == 0 {
		return sqlc.ListUsersAPIRow{}, store.ErrNotFound
	}
	return rows[0], nil
}

func usersTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

func usersHasCap(r sqlc.ListUsersAPIRow, c authz.Capability) bool {
	return slices.Contains(r.StaffCapabilities, string(c))
}

func usersAccessSummary(r sqlc.ListUsersAPIRow) (gen.FileAccessScope, string) {
	if r.Kind == "admin" || (r.Kind == "staff" && usersHasCap(r, authz.CapFilesAccessAll)) {
		return gen.FileAccessScopeAllProjects, "All projects"
	}
	switch n := r.ProjectCount; {
	case n == 0:
		return gen.FileAccessScopeGrantedProjects, "No projects"
	case n == 1:
		return gen.FileAccessScopeGrantedProjects, r.ProjectName
	case n == 2:
		return gen.FileAccessScopeGrantedProjects, "Both projects"
	default:
		return gen.FileAccessScopeGrantedProjects, strconv.FormatInt(n, 10) + " projects"
	}
}

func usersProtocols(p []string) []gen.Protocol {
	out := make([]gen.Protocol, 0, len(p))
	for _, x := range p {
		out = append(out, gen.Protocol(x))
	}
	return out
}

func usersSummary(r sqlc.ListUsersAPIRow) gen.UserSummary {
	fa, text := usersAccessSummary(r)
	u := gen.UserSummary{
		Id: gen.Uuid(r.ID.Bytes), Kind: gen.UserKind(r.Kind), Username: r.Username, DisplayName: r.DisplayName,
		Status: gen.UserStatus(r.Status), AllowedProtocols: usersProtocols(r.AllowedProtocols),
		FileAccess: &fa, ProjectAccessSummary: &text, CreatedAt: r.CreatedAt.Time.UTC(),
		LastLoginAt: usersTime(r.LastLoginAt),
	}
	if r.Email.Valid {
		u.Email = &r.Email.String
	}
	if r.ClientID.Valid {
		u.Client = &gen.ClientRef{Id: gen.Uuid(r.ClientID.Bytes), Name: r.ClientName.String}
	}
	if r.ClientRole.Valid {
		cr := gen.ClientRole(r.ClientRole.String)
		u.ClientRole = &cr
	}
	if r.StaffRoleID.Valid {
		u.StaffRole = &gen.StaffRoleRef{Id: gen.Uuid(r.StaffRoleID.Bytes), Name: r.StaffRoleName.String}
	}
	return u
}

func (s *Server) usersDetail(r sqlc.ListUsersAPIRow) gen.UserDetail {
	sm := usersSummary(r)
	d := gen.UserDetail{
		Id: sm.Id, Kind: sm.Kind, Username: sm.Username, Email: sm.Email, DisplayName: sm.DisplayName, Status: sm.Status,
		Client: sm.Client, ClientRole: sm.ClientRole, StaffRole: sm.StaffRole, AllowedProtocols: sm.AllowedProtocols,
		FileAccess: sm.FileAccess, ProjectAccessSummary: sm.ProjectAccessSummary, LastLoginAt: sm.LastLoginAt, CreatedAt: sm.CreatedAt,
		MustChangePassword: ptr(r.MustChangePassword), FailedLoginCount: ptr(int(r.FailedLoginCount)),
		PasswordChangedAt: usersTime(r.PasswordChangedAt), UpdatedAt: usersTime(r.UpdatedAt),
	}
	if r.LockedUntil.Valid && r.LockedUntil.Time.After(s.now()) {
		d.LockedUntil = usersTime(r.LockedUntil)
	}
	if r.MemberAccessMode.Valid {
		m := gen.MemberAccessMode(r.MemberAccessMode.String)
		d.MemberAccessMode = &m
	}
	if r.InviteSentAt.Valid && r.InviteExpiresAt.Valid {
		d.Invitation = &gen.InvitationState{SentAt: r.InviteSentAt.Time.UTC(), ExpiresAt: r.InviteExpiresAt.Time.UTC(),
			Expired: !r.InviteExpiresAt.Time.After(s.now())}
	}
	if r.CreatedBy.Valid && r.CreatedByDisplayName.Valid {
		ref := gen.UserRef{Id: gen.Uuid(r.CreatedBy.Bytes), DisplayName: r.CreatedByDisplayName.String}
		if r.CreatedByUsername != "" {
			ref.Username = &r.CreatedByUsername
		}
		d.CreatedBy = &ref
	}
	return d
}

// usersDetailByID reloads a user after a mutation.
func (s *Server) usersDetailByID(ctx context.Context, id pgtype.UUID) (gen.UserDetail, error) {
	r, err := usersLoad(ctx, s.q, id)
	if err != nil {
		return gen.UserDetail{}, usersErr(err)
	}
	return s.usersDetail(r), nil
}

func usersAuditOpts(r sqlc.AppUser, extra ...auditlog.Option) []auditlog.Option {
	opts := []auditlog.Option{auditlog.Object("user", ids.String(r.ID), r.Username)}
	if r.ClientID.Valid {
		opts = append(opts, auditlog.Client(ids.String(r.ClientID)))
	}
	return append(opts, extra...)
}

// usersTarget loads the target row, applies the by-kind authorization and
// returns it. A missing user is the same 404 as a denial.
func (s *Server) usersTarget(ctx context.Context, subj authz.Subject, id gen.Uuid, protocols bool) (sqlc.ListUsersAPIRow, error) {
	row, err := usersLoad(ctx, s.q, usersPG(id))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return row, s.authz.deny(ctx, "user_target")
		}
		return row, mapErr(err)
	}
	if err := s.usersAuthorizeTarget(ctx, subj, row.Kind, protocols); err != nil {
		return row, err
	}
	return row, nil
}

func usersValidEmail(e string) (string, bool) {
	e = strings.ToLower(strings.TrimSpace(e))
	if e == "" || len(e) > 254 {
		return "", false
	}
	a, err := mail.ParseAddress(e)
	if err != nil || a.Address != e || a.Name != "" {
		return "", false
	}
	return e, true
}

func usersValidName(n string) (string, bool) {
	n = strings.TrimSpace(n)
	return n, n != "" && utf8.RuneCountInString(n) <= 200
}

func usersValidProtocols(in *[]gen.Protocol) ([]string, error) {
	out := []string{}
	if in == nil {
		return out, nil
	}
	for _, p := range *in {
		switch p {
		case gen.ProtocolSftp, gen.ProtocolFtps, gen.ProtocolFtp, gen.ProtocolWebdav:
		default:
			return nil, validation("allowed_protocols", "invalid", "Unknown protocol "+string(p))
		}
		if !slices.Contains(out, string(p)) {
			out = append(out, string(p))
		}
	}
	sort.Strings(out)
	return out, nil
}

func usersWithin(want, allowed []string) bool {
	for _, p := range want {
		if !slices.Contains(allowed, p) {
			return false
		}
	}
	return true
}

func usersCleanUsername(given *string, email string) (string, error) {
	var u string
	switch {
	case given != nil && (strings.TrimSpace(*given) != "" || email != ""):
		u = strings.ToLower(strings.TrimSpace(*given))
	case email == "":
		return "", validation("username", "required", "Enter a username")
	default:
		u = strings.ToLower(email[:strings.LastIndexByte(email, '@')])
	}
	if !usersNameRe.MatchString(u) {
		return "", validation("username", "invalid", "Use 3 to 64 letters, digits, dots, dashes or underscores")
	}
	return u, nil
}

// usersOptEmail validates a create request's optional email. Without an
// initial password the email is required (the invitation goes there).
func usersOptEmail(in *string, hasPassword bool) (string, error) {
	if in == nil || strings.TrimSpace(*in) == "" {
		if hasPassword {
			return "", nil
		}
		return "", validation("email", "required", "Enter an email address")
	}
	e, ok := usersValidEmail(*in)
	if !ok {
		return "", validation("email", "invalid", "Enter a valid email address")
	}
	return e, nil
}

func usersOptText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

// usersPassword is an admin-set password that passed the policy, hashed.
type usersPassword struct {
	hash       string
	mustChange bool
}

// usersPrepPassword validates and hashes an InitialPassword (nil in: nil out).
// field is the full field name the policy violations are reported on.
func (s *Server) usersPrepPassword(ctx context.Context, field string, in *gen.InitialPassword, username, email string) (*usersPassword, error) {
	if in == nil {
		return nil, nil
	}
	if in.Password == nil {
		return nil, validation(field, "required", "Enter a password")
	}
	if vs := s.policy().Validate(*in.Password, authn.PolicyContext{Username: username, Email: email}); len(vs) > 0 {
		return nil, policyProblem(field, vs)
	}
	hash, err := s.d.Hasher.Hash(ctx, *in.Password)
	if err != nil {
		return nil, mapErr(err)
	}
	return &usersPassword{hash: hash, mustChange: in.MustChangePassword == nil || *in.MustChangePassword}, nil
}

// usersActivateWithPassword gives a freshly created (invited, passwordless)
// user the admin-set password and flips it to active, in tx.
func usersActivateWithPassword(ctx context.Context, tx pgx.Tx, id pgtype.UUID, pw *usersPassword) (sqlc.AppUser, error) {
	return store.Queries(tx).SetUserPassword(ctx, sqlc.SetUserPasswordParams{
		ID: id, PasswordHash: pgtype.Text{String: pw.hash, Valid: true}, MustChangePassword: pw.mustChange, SecurityStamp: newStamp()})
}

// usersOnboardingAudit is the audit meta for account.user.created.
func usersOnboardingMeta(pw *usersPassword) []auditlog.Option {
	if pw == nil {
		return []auditlog.Option{auditlog.Meta("onboarding", "invitation")}
	}
	return []auditlog.Option{auditlog.Meta("onboarding", "password"), auditlog.Meta("must_change_password", pw.mustChange)}
}

// usersInvite issues an invitation token and queues the email, in tx.
func (s *Server) usersInvite(ctx context.Context, tx pgx.Tx, u sqlc.AppUser, inviter, clientName string) error {
	raw, exp, err := s.txTokens(tx).Issue(ctx, ids.String(u.ID), authn.PurposeInvite)
	if err != nil {
		return err
	}
	tpl := "invitation_staff"
	data := map[string]any{
		"name": u.DisplayName, "inviter": inviter, "token": raw,
		"expires": exp.UTC().Format("2 Jan 2006 15:04 MST"), "expires_at": exp.UTC().Format(time.RFC3339),
		"link": strings.TrimRight(s.d.PublicURL, "/") + "/invite/" + raw, "username": u.Username,
	}
	if u.Kind == "client" {
		tpl = "invitation_client"
		data["client"] = clientName
	}
	return s.outbox(ctx, tx, u.Email.String, tpl, data)
}

func usersInviteAudit(ctx context.Context, u sqlc.AppUser) *audit.Event {
	return auditlog.New(ctx, "account.invitation.sent", audit.OutcomeSuccess, usersAuditOpts(u, auditlog.Meta("email_domain", usersDomain(u.Email.String)))...)
}

func usersDomain(email string) string {
	if i := strings.LastIndexByte(email, '@'); i >= 0 {
		return email[i+1:]
	}
	return ""
}

// ------------------------------------------------------------------ list / get

// ListUsers implements GET /admin/users.
func (s *Server) ListUsers(ctx context.Context, req gen.ListUsersRequestObject) (gen.ListUsersResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapClientsView, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	var kinds []string
	if authz.Can(subj, authz.CapUsersManage) || authz.Can(subj, authz.CapClientsView) {
		kinds = append(kinds, "client")
	}
	if authz.Can(subj, authz.CapStaffManage) {
		kinds = append(kinds, "staff", "admin")
	}
	p := req.Params
	pp := store.PageParams{}
	if p.Cursor != nil {
		pp.Cursor = *p.Cursor
	}
	if p.Limit != nil {
		pp.Limit = *p.Limit
	}
	after, err := pp.After()
	if err != nil {
		return nil, validation("cursor", "invalid", "The cursor is not valid")
	}
	if p.Kind != nil {
		switch *p.Kind {
		case gen.UserKindAdmin, gen.UserKindStaff, gen.UserKindClient:
		default:
			return nil, validation("kind", "invalid", "Unknown kind")
		}
		kinds = slices.DeleteFunc(kinds, func(k string) bool { return k != string(*p.Kind) })
	}
	params := sqlc.ListUsersAPIParams{Kinds: kinds, After: after, Lim: pp.Lim()}
	if p.ClientId != nil {
		params.ClientID = usersPG(*p.ClientId)
	}
	if p.Status != nil {
		switch *p.Status {
		case gen.UserStatusActive, gen.UserStatusInvited, gen.UserStatusSuspended, gen.UserStatusDeactivated:
		default:
			return nil, validation("status", "invalid", "Unknown status")
		}
		params.Status = store.Text(string(*p.Status))
	}
	if p.Q != nil {
		params.Q = store.Like(strings.TrimSpace(*p.Q))
	}
	rows, err := s.q.ListUsersAPI(ctx, params)
	if err != nil {
		return nil, mapErr(err)
	}
	page := store.NewPage(rows, pp, func(r sqlc.ListUsersAPIRow) pgtype.UUID { return r.ID })
	out := gen.UserSummaryPage{Items: make([]gen.UserSummary, 0, len(page.Items))}
	for _, r := range page.Items {
		out.Items = append(out.Items, usersSummary(r))
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return gen.ListUsers200JSONResponse(out), nil
}

// GetUser implements GET /admin/users/{user_id}.
func (s *Server) GetUser(ctx context.Context, req gen.GetUserRequestObject) (gen.GetUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	return gen.GetUser200JSONResponse(s.usersDetail(row)), nil
}

// ------------------------------------------------------------------ create

// CreateStaffUser implements POST /admin/users/staff.
func (s *Server) CreateStaffUser(ctx context.Context, req gen.CreateStaffUserRequestObject) (gen.CreateStaffUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	email, err := usersOptEmail(b.Email, b.InitialPassword != nil)
	if err != nil {
		return nil, err
	}
	name, ok := usersValidName(b.DisplayName)
	if !ok {
		return nil, validation("display_name", "invalid", "A name of 1 to 200 characters is required")
	}
	username, err := usersCleanUsername(b.Username, email)
	if err != nil {
		return nil, err
	}
	pw, err := s.usersPrepPassword(ctx, "initial_password.password", b.InitialPassword, username, email)
	if err != nil {
		return nil, err
	}
	protocols, err := usersValidProtocols(b.AllowedProtocols)
	if err != nil {
		return nil, err
	}
	id := ids.NewUUID()
	actorID := usersMustPG(subj.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		role, err := q.GetStaffRole(ctx, usersPG(b.StaffRoleId))
		if errors.Is(err, store.ErrNotFound) {
			return validation("staff_role_id", "not_found", "That role does not exist")
		}
		if err != nil {
			return err
		}
		if authz.ValidateStaffCapabilities(role.Capabilities) != nil {
			return validation("staff_role_id", "capability_not_delegable", "That role holds non-delegable capabilities")
		}
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Kind: "staff", Username: username, Email: usersOptText(email), DisplayName: name, Status: "invited",
			StaffRoleID: role.ID, AllowedProtocols: protocols, SecurityStamp: newStamp(), CreatedBy: actorID,
		})
		if err != nil {
			return err
		}
		created := auditlog.New(ctx, "account.user.created", audit.OutcomeSuccess,
			usersAuditOpts(u, append(usersOnboardingMeta(pw), auditlog.Meta("role", role.Name))...)...)
		if pw != nil {
			if _, err := usersActivateWithPassword(ctx, tx, u.ID, pw); err != nil {
				return err
			}
			return s.writeAudit(ctx, tx, created)
		}
		if err := s.usersInvite(ctx, tx, u, subj.User.DisplayName, ""); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, created, usersInviteAudit(ctx, u))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(id))
	d, err := s.usersDetailByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return gen.CreateStaffUser201JSONResponse(d), nil
}

type usersAccessPlan struct {
	project pgtype.UUID
	profile string
	perms   []string
}

// usersPlanAccess validates MemberAccessWrite against the client's grant
// ceiling (I8: a member never exceeds what the client was granted).
func usersPlanAccess(ctx context.Context, q *sqlc.Queries, clientID pgtype.UUID, now time.Time, w *gen.MemberAccessWrite) ([]usersAccessPlan, error) {
	if w.Mode != gen.Selected {
		return nil, nil
	}
	if w.Projects == nil {
		return nil, validation("access.projects", "required", "Choose the projects for selected access")
	}
	grants, err := q.ListGrantsForPrincipal(ctx, sqlc.ListGrantsForPrincipalParams{PrincipalType: "client", PrincipalID: clientID})
	if err != nil {
		return nil, err
	}
	ceiling := map[pgtype.UUID]authz.PermSet{}
	for _, g := range grants {
		if g.RevokedAt.Valid || (g.ExpiresAt.Valid && !g.ExpiresAt.Time.After(now)) || g.ProjectStatus == "deleted" {
			continue
		}
		ceiling[g.ProjectID] |= authz.ProfilePerms(authz.Profile(g.Profile), g.Permissions)
	}
	var plans []usersAccessPlan
	seen := map[pgtype.UUID]bool{}
	for _, pr := range *w.Projects {
		pid := usersPG(pr.ProjectId)
		c, granted := ceiling[pid]
		if !granted {
			return nil, validation("access.projects", "project_not_granted", "The client has no access to that project")
		}
		if seen[pid] {
			continue
		}
		seen[pid] = true
		prof := authz.Profile(pr.Profile)
		if !authz.ValidProfile(prof) {
			return nil, validation("access.projects", "invalid_profile", "Unknown profile")
		}
		var want authz.PermSet
		var custom []string
		if prof == authz.ProfileCustom {
			var names []string
			if pr.Permissions != nil {
				for _, p := range *pr.Permissions {
					names = append(names, string(p))
				}
			}
			ps, err := authz.ParsePerms(names)
			if err != nil || ps&^authz.PermShare == 0 {
				return nil, validation("access.projects", "invalid_permissions", "Custom access needs valid permissions")
			}
			want = ps &^ authz.PermShare
			custom = want.Names()
		} else {
			want = authz.ProfilePerms(prof, nil)
		}
		if !want.SubsetOf(c) {
			return nil, &ProblemError{Status: http.StatusBadRequest, Code: "exceeds_ceiling",
				Detail: "The requested access is above what the client was granted"}
		}
		plans = append(plans, usersAccessPlan{project: pid, profile: string(prof), perms: custom})
	}
	return plans, nil
}

// CreateClientUser implements POST /admin/clients/{client_id}/users.
func (s *Server) CreateClientUser(ctx context.Context, req gen.CreateClientUserRequestObject) (gen.CreateClientUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapUsersManage)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	email, err := usersOptEmail(b.Email, b.InitialPassword != nil)
	if err != nil {
		return nil, err
	}
	name, ok := usersValidName(b.DisplayName)
	if !ok {
		return nil, validation("display_name", "invalid", "A name of 1 to 200 characters is required")
	}
	username, err := usersCleanUsername(b.Username, email)
	if err != nil {
		return nil, err
	}
	pw, err := s.usersPrepPassword(ctx, "initial_password.password", b.InitialPassword, username, email)
	if err != nil {
		return nil, err
	}
	protocols, err := usersValidProtocols(b.AllowedProtocols)
	if err != nil {
		return nil, err
	}
	mode := gen.AllClientProjects
	if b.Access != nil {
		switch b.Access.Mode {
		case gen.AllClientProjects, gen.Selected:
			mode = b.Access.Mode
		default:
			return nil, validation("access.mode", "invalid", "Unknown access mode")
		}
	}
	cid := usersPG(req.ClientId)
	id := ids.NewUUID()
	actorID := usersMustPG(subj.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cl, err := q.GetClient(ctx, cid)
		if err != nil {
			return err
		}
		if cl.Status == "archived" {
			return usersConflict("client_archived")
		}
		if b.AllowedProtocols == nil {
			protocols = append([]string{}, cl.AllowedProtocols...) // default: what the client has
		}
		if !usersWithin(protocols, cl.AllowedProtocols) {
			return validation("allowed_protocols", "protocol_not_allowed", "The client is not allowed those protocols")
		}
		// The first user of a client without a master becomes the master.
		role := pgtype.Text{String: "member", Valid: true}
		accessMode := pgtype.Text{String: string(mode), Valid: true}
		var plans []usersAccessPlan
		if _, err := q.GetClientMaster(ctx, cid); errors.Is(err, store.ErrNotFound) {
			role = pgtype.Text{String: "master", Valid: true}
			accessMode = pgtype.Text{}
			protocols = append([]string{}, cl.AllowedProtocols...) // a master holds the client's full set
		} else if err != nil {
			return err
		} else if b.Access != nil {
			if plans, err = usersPlanAccess(ctx, q, cid, s.now(), b.Access); err != nil {
				return err
			}
		}
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Kind: "client", Username: username, Email: usersOptText(email), DisplayName: name, Status: "invited",
			ClientID: cid, ClientRole: role, MemberAccessMode: accessMode, AllowedProtocols: protocols,
			SecurityStamp: newStamp(), CreatedBy: actorID,
		})
		if err != nil {
			return err
		}
		for _, pl := range plans {
			if _, err := q.UpsertMemberAccess(ctx, sqlc.UpsertMemberAccessParams{
				UserID: u.ID, ProjectID: pl.project, Profile: pl.profile, Permissions: pl.perms, CreatedBy: actorID}); err != nil {
				return err
			}
		}
		created := auditlog.New(ctx, "account.user.created", audit.OutcomeSuccess,
			usersAuditOpts(u, append(usersOnboardingMeta(pw), auditlog.Meta("role", role.String))...)...)
		if pw != nil {
			if _, err := usersActivateWithPassword(ctx, tx, u.ID, pw); err != nil {
				return err
			}
			return s.writeAudit(ctx, tx, created)
		}
		if err := s.usersInvite(ctx, tx, u, subj.User.DisplayName, cl.Name); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, created, usersInviteAudit(ctx, u))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(id))
	d, err := s.usersDetailByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return gen.CreateClientUser201JSONResponse(d), nil
}

// ------------------------------------------------------------------ update / delete

// UpdateUser implements PATCH /admin/users/{user_id}.
func (s *Server) UpdateUser(ctx context.Context, req gen.UpdateUserRequestObject) (gen.UpdateUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	params := sqlc.UpdateUserParams{ID: row.ID}
	var fields []string
	prev, next := map[string]any{}, map[string]any{}
	if b.DisplayName != nil {
		n, ok := usersValidName(*b.DisplayName)
		if !ok {
			return nil, validation("display_name", "invalid", "A name of 1 to 200 characters is required")
		}
		params.DisplayName = usersText(n)
		fields = append(fields, "display_name")
		prev["display_name"], next["display_name"] = row.DisplayName, n
	}
	if b.Email != nil {
		e, ok := usersValidEmail(*b.Email)
		if !ok {
			return nil, validation("email", "invalid", "Enter a valid email address")
		}
		params.SetEmail, params.Email = true, usersText(e)
		fields = append(fields, "email")
	}
	if b.Username != nil {
		u := strings.ToLower(strings.TrimSpace(*b.Username))
		if !usersNameRe.MatchString(u) {
			return nil, validation("username", "invalid", "Use 3 to 64 letters, digits, dots, dashes or underscores")
		}
		params.Username = usersText(u)
		fields = append(fields, "username")
		prev["username"], next["username"] = row.Username, u
	}
	if len(fields) == 0 {
		return nil, validation("body", "no_changes", "Nothing to change")
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.GetUserForUpdate(ctx, row.ID); err != nil {
			return err
		}
		u, err := q.UpdateUser(ctx, params)
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.updated", audit.OutcomeSuccess,
			usersAuditOpts(u, auditlog.Meta("fields", fields), auditlog.Previous(prev), auditlog.NewValue(next))...))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(row.ID))
	d, err := s.usersDetailByID(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return gen.UpdateUser200JSONResponse(d), nil
}

// DeleteUser implements DELETE /admin/users/{user_id}: only an invited user who
// never signed in can be removed; everyone else is deactivated.
func (s *Server) DeleteUser(ctx context.Context, req gen.DeleteUserRequestObject) (gen.DeleteUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	notDeletable := usersConflict("user_not_deletable")
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.Kind == "admin" {
			return usersConflict("admin_protected")
		}
		if cur.Status != "invited" || cur.LastLoginAt.Valid || cur.PasswordHash.Valid {
			return notDeletable
		}
		if cur.ClientRole.String == "master" {
			return usersConflict("master_protected")
		}
		n, err := q.DeleteUser(ctx, cur.ID)
		if err != nil {
			if errors.Is(err, store.ErrReferenced) {
				return notDeletable
			}
			return err
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.deleted", audit.OutcomeSuccess, usersAuditOpts(cur)...))
	})
	if err != nil {
		if errors.Is(err, store.ErrReferenced) {
			return nil, notDeletable
		}
		return nil, usersErr(err)
	}
	s.prop.UserSuspended(ids.String(row.ID))
	return gen.DeleteUser204Response{}, nil
}

// ------------------------------------------------------------------ staff role / protocols

// SetUserStaffRole implements PUT /admin/users/{user_id}/staff-role.
func (s *Server) SetUserStaffRole(ctx context.Context, req gen.SetUserStaffRoleRequestObject) (gen.SetUserStaffRoleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if row.Kind != "staff" {
		return nil, validation("user_id", "not_staff", "Only staff members have a staff role")
	}
	rid := usersPG(req.Body.StaffRoleId)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		role, err := q.GetStaffRole(ctx, rid)
		if errors.Is(err, store.ErrNotFound) {
			return validation("staff_role_id", "not_found", "That role does not exist")
		}
		if err != nil {
			return err
		}
		// Non-delegable capabilities never reach staff, whatever the table holds.
		if authz.ValidateStaffCapabilities(role.Capabilities) != nil {
			return validation("staff_role_id", "capability_not_delegable", "That role holds non-delegable capabilities")
		}
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.Kind != "staff" {
			return validation("user_id", "not_staff", "Only staff members have a staff role")
		}
		u, err := q.SetUserStaffRole(ctx, sqlc.SetUserStaffRoleParams{ID: cur.ID, StaffRoleID: rid})
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.role.changed", audit.OutcomeSuccess,
			usersAuditOpts(u, auditlog.Meta("role", role.Name),
				auditlog.Previous(map[string]any{"staff_role_id": ids.String(cur.StaffRoleID)}),
				auditlog.NewValue(map[string]any{"staff_role_id": ids.String(rid)}))...))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(row.ID))
	d, err := s.usersDetailByID(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return gen.SetUserStaffRole200JSONResponse(d), nil
}

// SetUserProtocols implements PUT /admin/users/{user_id}/protocols.
func (s *Server) SetUserProtocols(ctx context.Context, req gen.SetUserProtocolsRequestObject) (gen.SetUserProtocolsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapProtocolsManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, true)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	protocols, err := usersValidProtocols(&req.Body.AllowedProtocols)
	if err != nil {
		return nil, err
	}
	if err := s.protocolsGloballyEnabled(ctx, protocols, "allowed_protocols"); err != nil {
		return nil, err
	}
	explicit := len(protocols) > 0 && (row.Kind == "admin" || usersHasCap(row, authz.CapFilesAccessAll))
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.ClientID.Valid {
			cl, err := q.GetClient(ctx, cur.ClientID)
			if err != nil {
				return err
			}
			if !usersWithin(protocols, cl.AllowedProtocols) {
				return validation("allowed_protocols", "protocol_not_allowed", "The client is not allowed those protocols")
			}
		}
		u, err := q.SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: cur.ID, AllowedProtocols: protocols})
		if err != nil {
			return err
		}
		opts := []auditlog.Option{auditlog.Meta("protocols", protocols),
			auditlog.Previous(map[string]any{"allowed_protocols": cur.AllowedProtocols}),
			auditlog.NewValue(map[string]any{"allowed_protocols": protocols})}
		if explicit {
			opts = append(opts, auditlog.Meta("note", "protocols enabled for an account with access to all files"))
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.protocols.changed", audit.OutcomeSuccess, usersAuditOpts(u, opts...)...))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(row.ID))
	d, err := s.usersDetailByID(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return gen.SetUserProtocols200JSONResponse(d), nil
}

// ------------------------------------------------------------------ lifecycle

type usersLife int

const (
	usersSuspend usersLife = iota
	usersReactivate
	usersDeactivate
)

// usersTransition is shared by suspend, reactivate and deactivate.
func (s *Server) usersTransition(ctx context.Context, subj authz.Subject, id gen.Uuid, act usersLife, reason string) (gen.UserDetail, error) {
	row, err := s.usersTarget(ctx, subj, id, false)
	if err != nil {
		return gen.UserDetail{}, err
	}
	if act == usersDeactivate {
		if err := s.requireStepUp(ctx); err != nil {
			return gen.UserDetail{}, err
		}
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		next, event := "", ""
		switch act {
		case usersSuspend:
			if cur.Kind == "admin" {
				return usersConflict("admin_protected")
			}
			if cur.Status != "active" && cur.Status != "invited" {
				return usersConflict("invalid_state")
			}
			next, event = "suspended", "account.user.suspended"
		case usersReactivate:
			if cur.Status != "suspended" {
				return usersConflict("invalid_state")
			}
			next, event = "active", "account.user.reactivated"
			if !cur.PasswordHash.Valid {
				next = "invited"
			}
		case usersDeactivate:
			if cur.Kind == "admin" {
				return usersConflict("admin_protected")
			}
			if cur.ClientRole.String == "master" {
				return usersConflict("master_protected")
			}
			if cur.Status == "deactivated" {
				return usersConflict("invalid_state")
			}
			next, event = "deactivated", "account.user.deactivated"
		}
		u, err := q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: cur.ID, Status: next, SecurityStamp: newStamp()})
		if err != nil {
			return err
		}
		if act != usersReactivate {
			if _, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, ids.String(cur.ID), authn.RevokeSuspended, s.now(), ""); err != nil {
				return err
			}
		}
		if act != usersReactivate {
			if err := notify.AccountSuspended(ctx, tx, cur.ID); err != nil {
				return err
			}
		}
		if act == usersDeactivate {
			for _, p := range []string{authn.PurposeInvite, authn.PurposePasswordReset} {
				if _, err := q.InvalidateUserTokens(ctx, sqlc.InvalidateUserTokensParams{UserID: cur.ID, Purpose: p}); err != nil {
					return err
				}
			}
		}
		opts := []auditlog.Option{auditlog.Previous(map[string]any{"status": cur.Status}), auditlog.NewValue(map[string]any{"status": next})}
		if reason = strings.TrimSpace(reason); reason != "" && act == usersSuspend {
			if utf8.RuneCountInString(reason) > 500 {
				reason = string([]rune(reason)[:500])
			}
			opts = append(opts, auditlog.Meta("reason", reason))
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, event, audit.OutcomeSuccess, usersAuditOpts(u, opts...)...))
	})
	if err != nil {
		return gen.UserDetail{}, usersErr(err)
	}
	if act == usersReactivate {
		s.prop.UserChanged(ids.String(row.ID))
	} else {
		s.prop.UserSuspended(ids.String(row.ID))
	}
	return s.usersDetailByID(ctx, row.ID)
}

// SuspendUser implements POST /admin/users/{user_id}/suspend.
func (s *Server) SuspendUser(ctx context.Context, req gen.SuspendUserRequestObject) (gen.SuspendUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	reason := ""
	if req.Body != nil && req.Body.Reason != nil {
		reason = *req.Body.Reason
	}
	d, err := s.usersTransition(ctx, subj, req.UserId, usersSuspend, reason)
	if err != nil {
		return nil, err
	}
	return gen.SuspendUser200JSONResponse(d), nil
}

// ReactivateUser implements POST /admin/users/{user_id}/reactivate.
func (s *Server) ReactivateUser(ctx context.Context, req gen.ReactivateUserRequestObject) (gen.ReactivateUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	d, err := s.usersTransition(ctx, subj, req.UserId, usersReactivate, "")
	if err != nil {
		return nil, err
	}
	return gen.ReactivateUser200JSONResponse(d), nil
}

// DeactivateUser implements POST /admin/users/{user_id}/deactivate.
func (s *Server) DeactivateUser(ctx context.Context, req gen.DeactivateUserRequestObject) (gen.DeactivateUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	d, err := s.usersTransition(ctx, subj, req.UserId, usersDeactivate, "")
	if err != nil {
		return nil, err
	}
	return gen.DeactivateUser200JSONResponse(d), nil
}

// ------------------------------------------------------------------ credentials

// SendUserPasswordReset implements POST /admin/users/{user_id}/password-reset.
func (s *Server) SendUserPasswordReset(ctx context.Context, req gen.SendUserPasswordResetRequestObject) (gen.SendUserPasswordResetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	if row.Status != "active" || !row.Email.Valid {
		// Spec gap: sendUserPasswordReset lists no 409.
		return nil, usersConflict("password_reset_unavailable")
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.Status != "active" || !cur.Email.Valid {
			return usersConflict("password_reset_unavailable")
		}
		raw, exp, err := s.txTokens(tx).Issue(ctx, ids.String(cur.ID), authn.PurposePasswordReset)
		if err != nil {
			return err
		}
		if err := s.outbox(ctx, tx, cur.Email.String, "password_reset", map[string]any{
			"name": cur.DisplayName, "username": cur.Username, "token": raw,
			"expires": exp.UTC().Format("2 Jan 2006 15:04 MST"), "expires_at": exp.UTC().Format(time.RFC3339),
			"link": strings.TrimRight(s.d.PublicURL, "/") + "/reset/" + raw,
		}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.password.reset_by_admin", audit.OutcomeSuccess, usersAuditOpts(cur)...))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	return gen.SendUserPasswordReset202JSONResponse{Accepted: gen.True}, nil
}

// SetUserPassword implements PUT /admin/users/{user_id}/password.
func (s *Server) SetUserPassword(ctx context.Context, req gen.SetUserPasswordRequestObject) (gen.SetUserPasswordResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	if row.Kind == "admin" || ids.String(row.ID) == subj.User.ID {
		return nil, errNotFound()
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	pw, err := s.usersPrepPassword(ctx, "password", req.Body, row.Username, row.Email.String)
	if err != nil {
		return nil, err
	}
	var activated bool
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		activated = cur.Status == "invited"
		if _, err := usersActivateWithPassword(ctx, tx, cur.ID, pw); err != nil {
			return err
		}
		if _, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, ids.String(cur.ID), authn.RevokePassword, s.now(), ""); err != nil {
			return err
		}
		if _, err := q.InvalidateUserTokens(ctx, sqlc.InvalidateUserTokensParams{UserID: cur.ID, Purpose: authn.PurposeInvite}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.password.set_by_admin", audit.OutcomeSuccess,
			usersAuditOpts(cur, auditlog.Meta("must_change_password", pw.mustChange), auditlog.Meta("activated", activated))...))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	_ = s.auth.Throttle.Unlock(ctx, row.Username) // a new password clears the lockout
	s.prop.UserChanged(ids.String(row.ID))
	return gen.SetUserPassword204Response{}, nil
}

// ResendInvitation implements POST /admin/users/{user_id}/invitation.
func (s *Server) ResendInvitation(ctx context.Context, req gen.ResendInvitationRequestObject) (gen.ResendInvitationResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.GetUserForUpdate(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.Status != "invited" {
			return usersConflict("invitation_not_pending")
		}
		if !cur.Email.Valid {
			return validation("email", "required", "The user has no email address")
		}
		if err := s.usersInvite(ctx, tx, cur, subj.User.DisplayName, row.ClientName.String); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, usersInviteAudit(ctx, cur))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	return gen.ResendInvitation202JSONResponse{Accepted: gen.True}, nil
}

// UnlockUser implements POST /admin/users/{user_id}/unlock.
func (s *Server) UnlockUser(ctx context.Context, req gen.UnlockUserRequestObject) (gen.UnlockUserResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if err := q.UnlockUser(ctx, row.ID); err != nil {
			return err
		}
		// The shared throttle counters (web and protocol logins).
		if err := authn.NewThrottle(authnstore.NewThrottle(tx)).Unlock(ctx, row.Username); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.account.unlocked", audit.OutcomeSuccess,
			auditlog.Object("user", ids.String(row.ID), row.Username), auditlog.Meta("target_username", row.Username)))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	return gen.UnlockUser204Response{}, nil
}

// ------------------------------------------------------------------ sessions

func usersDescribeUA(ua string) string {
	if ua == "" {
		return ""
	}
	br := "Browser"
	switch {
	case strings.Contains(ua, "Edg/"):
		br = "Edge"
	case strings.Contains(ua, "OPR/"):
		br = "Opera"
	case strings.Contains(ua, "Firefox/"):
		br = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		br = "Chrome"
	case strings.Contains(ua, "Safari/"):
		br = "Safari"
	}
	osn := ""
	switch {
	case strings.Contains(ua, "Windows"):
		osn = "Windows"
	case strings.Contains(ua, "Android"):
		osn = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		osn = "iOS"
	case strings.Contains(ua, "Mac OS X"), strings.Contains(ua, "Macintosh"):
		osn = "macOS"
	case strings.Contains(ua, "Linux"):
		osn = "Linux"
	}
	if osn == "" {
		return br
	}
	return br + " on " + osn
}

// ListUserSessions implements GET /admin/users/{user_id}/sessions.
func (s *Server) ListUserSessions(ctx context.Context, req gen.ListUserSessionsRequestObject) (gen.ListUserSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	live, err := authnstore.NewSessions(s.d.DB).ListForUser(ctx, ids.String(row.ID))
	if err != nil {
		return nil, mapErr(err)
	}
	cur, _ := authn.SessionFromContext(ctx)
	items := make([]gen.AccountSession, 0, len(live))
	for _, l := range live {
		a := gen.AccountSession{Id: l.ID, Channel: gen.ChannelWeb, StartedAt: l.CreatedAt.UTC(), LastActiveAt: l.LastSeenAt.UTC(),
			Current: cur != nil && cur.ID == l.ID}
		if d := usersDescribeUA(l.UserAgent); d != "" {
			a.ClientDescription = &d
		}
		if l.IP != "" {
			ip := l.IP
			a.Ip = &ip
		}
		items = append(items, a)
	}
	if s.d.SFTPGo != nil {
		// Best effort: protocol sessions are shown when SFTPGo answers.
		if conns, err := s.d.SFTPGo.ListConnections(ctx); err != nil {
			s.logger().Warn("list protocol sessions failed", "err", err)
		} else {
			for _, c := range conns {
				if !strings.EqualFold(c.Username, row.Username) {
					continue
				}
				ch := gen.Channel(strings.ToLower(c.Protocol))
				switch ch {
				case gen.ChannelSftp, gen.ChannelFtp, gen.ChannelFtps, gen.ChannelWebdav:
				default:
					ch = gen.ChannelSftp
				}
				a := gen.AccountSession{Id: c.ConnectionID, Channel: ch, StartedAt: time.UnixMilli(c.ConnectionTime).UTC(),
					LastActiveAt: time.UnixMilli(c.LastActivity).UTC()}
				if c.ClientVersion != "" {
					v := c.ClientVersion
					a.ClientDescription = &v
				}
				if c.RemoteAddress != "" {
					ip := c.RemoteAddress
					if i := strings.LastIndexByte(ip, ':'); i > 0 {
						ip = strings.Trim(ip[:i], "[]")
					}
					a.Ip = &ip
				}
				items = append(items, a)
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].LastActiveAt.After(items[j].LastActiveAt) })
	return gen.ListUserSessions200JSONResponse{Items: items}, nil
}

// RevokeUserSessions implements DELETE /admin/users/{user_id}/sessions.
func (s *Server) RevokeUserSessions(ctx context.Context, req gen.RevokeUserSessionsRequestObject) (gen.RevokeUserSessionsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapStaffManage)
	if err != nil {
		return nil, err
	}
	row, err := s.usersTarget(ctx, subj, req.UserId, false)
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		n, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, ids.String(row.ID), authn.RevokeAdminKill, s.now(), "")
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.session.revoked", audit.OutcomeSuccess,
			auditlog.Object("user", ids.String(row.ID), row.Username), auditlog.Meta("session_count", n)))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	if s.d.SFTPGo != nil {
		if _, err := s.d.SFTPGo.CloseUserConnections(ctx, row.Username); err != nil {
			s.logger().Warn("close protocol connections failed", "err", err)
		}
	}
	return gen.RevokeUserSessions204Response{}, nil
}

// ------------------------------------------------------------------ project access

var usersSourceOrder = []struct {
	code authz.ReasonCode
	src  gen.UserProjectAccessProjectsSource
}{
	{authz.ReasonAccessAll, gen.UserProjectAccessProjectsSourceFilesAccessAll},
	{authz.ReasonMemberSelected, gen.UserProjectAccessProjectsSourceMemberAccess},
	{authz.ReasonMemberAllProjects, gen.UserProjectAccessProjectsSourceMemberAccess},
	{authz.ReasonDirectGrant, gen.UserProjectAccessProjectsSourceDirectGrant},
	{authz.ReasonClientGrant, gen.UserProjectAccessProjectsSourceClientGrant},
}

// GetUserProjectAccess implements GET /admin/users/{user_id}/project-access.
func (s *Server) GetUserProjectAccess(ctx context.Context, req gen.GetUserProjectAccessRequestObject) (gen.GetUserProjectAccessResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.usersRequireAny(ctx, authz.CapUsersManage, authz.CapProjectsGrantsManage)
	if err != nil {
		return nil, err
	}
	row, err := usersLoad(ctx, s.q, usersPG(req.UserId))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, s.authz.deny(ctx, "user_target")
		}
		return nil, mapErr(err)
	}
	// Client users need users.manage; staff need projects.grants.manage; only
	// the portal admin looks at the portal admin.
	if (row.Kind == "client" && !authz.Can(subj, authz.CapUsersManage)) ||
		(row.Kind != "client" && !authz.Can(subj, authz.CapProjectsGrantsManage)) ||
		(row.Kind == "admin" && subj.User.Kind != authz.KindAdmin) {
		return nil, s.authz.deny(ctx, "user_target")
	}
	all := row.Kind == "admin" || (row.Kind == "staff" && usersHasCap(row, authz.CapFilesAccessAll))
	cands, err := s.q.ListUserProjectCandidates(ctx, sqlc.ListUserProjectCandidatesParams{AllProjects: all, UserID: row.ID, ClientID: row.ClientID})
	if err != nil {
		return nil, mapErr(err)
	}
	out := gen.UserProjectAccess{UserId: gen.Uuid(row.ID.Bytes), Projects: []struct {
		ExpiresAt   *gen.DateTimeOrNull                 `json:"expires_at"`
		Permissions *[]gen.Permission                   `json:"permissions,omitempty"`
		Profile     gen.Profile                         `json:"profile"`
		Project     gen.ProjectRef                      `json:"project"`
		Source      gen.UserProjectAccessProjectsSource `json:"source"`
	}{}}
	if row.MemberAccessMode.Valid {
		m := gen.MemberAccessMode(row.MemberAccessMode.String)
		out.MemberAccessMode = &m
	}
	uid := ids.String(row.ID)
	for _, c := range cands {
		d, err := s.authz.a.Effective(ctx, uid, ids.String(c.ID), "/", s.now())
		if err != nil {
			return nil, mapErr(err)
		}
		if !d.Visible() {
			continue
		}
		src, prof := usersSourceOf(d)
		code := c.Code
		e := struct {
			ExpiresAt   *gen.DateTimeOrNull                 `json:"expires_at"`
			Permissions *[]gen.Permission                   `json:"permissions,omitempty"`
			Profile     gen.Profile                         `json:"profile"`
			Project     gen.ProjectRef                      `json:"project"`
			Source      gen.UserProjectAccessProjectsSource `json:"source"`
		}{Project: gen.ProjectRef{Id: gen.Uuid(c.ID.Bytes), Name: c.Name, Code: &code}, Source: src, Profile: gen.Profile(prof), ExpiresAt: d.ValidUntil}
		if e.ExpiresAt != nil {
			t := e.ExpiresAt.UTC()
			e.ExpiresAt = &t
		}
		// Anything that is not exactly a profile is shown as the effective set.
		eff := d.Permissions &^ authz.PermShare
		if prof == authz.ProfileCustom || authz.ProfilePerms(prof, nil) != eff {
			e.Profile = gen.Profile(authz.ProfileCustom)
			ps := []gen.Permission{}
			for _, n := range eff.Names() {
				ps = append(ps, gen.Permission(n))
			}
			e.Permissions = &ps
		}
		out.Projects = append(out.Projects, e)
	}
	return gen.GetUserProjectAccess200JSONResponse(out), nil
}

// usersSourceOf names the grant behind a decision: the first reason that
// provides access, in precedence order, and its profile.
func usersSourceOf(d authz.Decision) (gen.UserProjectAccessProjectsSource, authz.Profile) {
	for _, o := range usersSourceOrder {
		for _, r := range d.Reasons {
			if r.Code != o.code {
				continue
			}
			prof := r.Profile
			if o.code == authz.ReasonAccessAll {
				prof = authz.ProfileFull
			}
			if o.code == authz.ReasonMemberAllProjects {
				// The profile is the client grant's.
				for _, g := range d.Reasons {
					if g.Code == authz.ReasonClientGrant {
						prof = g.Profile
					}
				}
			}
			if prof == "" {
				prof = authz.ProfileCustom
			}
			return o.src, prof
		}
	}
	return gen.UserProjectAccessProjectsSourceDirectGrant, authz.ProfileCustom
}

// ------------------------------------------------------------------ ownership

// TransferOwnership implements POST /admin/ownership/transfer. The body
// password is the step-up for this single action.
func (s *Server) TransferOwnership(ctx context.Context, req gen.TransferOwnershipRequestObject) (gen.TransferOwnershipResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapOwnershipTransfer)
	if err != nil {
		return nil, err
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Password == "" {
		return nil, validation("password", "required", "Your current password is required")
	}
	targetID := usersPG(req.Body.TargetUserId)
	if ids.String(targetID) == subj.User.ID {
		return nil, validation("target_user_id", "self", "Choose another staff member")
	}
	target, err := s.q.GetUser(ctx, targetID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.verifyOwnPassword(ctx, p, "password", req.Body.Password); err != nil {
		return nil, err
	}
	actorID := usersMustPG(subj.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		old, err := q.GetUserForUpdate(ctx, actorID)
		if err != nil {
			return err
		}
		if old.Kind != "admin" || old.Status != "active" {
			return errNotFound()
		}
		tgt, err := q.GetUserForUpdate(ctx, target.ID)
		if err != nil {
			return err
		}
		if tgt.Kind != "staff" || tgt.Status != "active" || !tgt.StaffRoleID.Valid {
			return usersConflict("target_not_eligible")
		}
		// Demote first (the unique index allows one live admin), keeping the
		// target's role for the previous admin, then promote.
		if _, err := q.SetUserKindRole(ctx, sqlc.SetUserKindRoleParams{ID: old.ID, Kind: "staff", StaffRoleID: tgt.StaffRoleID, SecurityStamp: newStamp()}); err != nil {
			return err
		}
		if _, err := q.SetUserKindRole(ctx, sqlc.SetUserKindRoleParams{ID: tgt.ID, Kind: "admin", SecurityStamp: newStamp()}); err != nil {
			return err
		}
		sessions := authnstore.NewSessions(tx)
		for _, id := range []pgtype.UUID{old.ID, tgt.ID} {
			if _, err := sessions.RevokeAllForUser(ctx, ids.String(id), authn.RevokeAdminKill, s.now(), ""); err != nil {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.admin.master.transferred", audit.OutcomeSuccess,
			auditlog.Object("user", ids.String(tgt.ID), tgt.Username),
			auditlog.Previous(map[string]any{"admin_user_id": ids.String(old.ID)}),
			auditlog.NewValue(map[string]any{"admin_user_id": ids.String(tgt.ID)})))
	})
	if err != nil {
		return nil, usersErr(err)
	}
	s.prop.UserChanged(ids.String(actorID))
	s.prop.UserChanged(ids.String(targetID))
	return gen.TransferOwnership204Response{}, nil
}

func usersText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

func usersMustPG(s string) pgtype.UUID { return ids.MustParse(s) }
