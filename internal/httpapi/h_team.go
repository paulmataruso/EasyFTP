// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/mail"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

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

// teamActor authorizes a client-master call: the caller must be an active
// client user, and hold at least one of caps (the client comes from the
// session, never the request: I8). Every path records a decision.
func (s *Server) teamActor(ctx context.Context, caps ...authz.Capability) (authz.Subject, Principal, error) {
	p, err := s.requireSession(ctx)
	if err != nil {
		return authz.Subject{}, Principal{}, err
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return authz.Subject{}, Principal{}, mapErr(err)
	}
	if _, err := s.requireClientScope(ctx, subj.User.ClientID, ""); err != nil {
		return authz.Subject{}, Principal{}, err
	}
	for _, c := range caps {
		if authz.Can(subj, c) {
			return subj, p, nil
		}
	}
	return authz.Subject{}, Principal{}, s.authz.deny(ctx, "capability:team")
}

func teamClientPG(subj authz.Subject) (pgtype.UUID, error) {
	id, err := ids.Parse(subj.User.ClientID)
	if err != nil {
		return pgtype.UUID{}, errNotFound()
	}
	return id, nil
}

func teamAuthzUser(u sqlc.AppUser) authz.User {
	return authz.User{
		ID: ids.String(u.ID), DisplayName: u.DisplayName, Kind: authz.UserKind(u.Kind), Status: authz.UserStatus(u.Status),
		ClientID: ids.String(u.ClientID), ClientRole: authz.ClientRole(u.ClientRole.String),
		MemberAccessMode: authz.MemberAccessMode(u.MemberAccessMode.String),
	}
}

// teamLoad loads the target user. Anything that is not a live user is a
// denial (404): the caller learns nothing about other clients' users.
func (s *Server) teamLoad(ctx context.Context, q *sqlc.Queries, id gen.Uuid) (sqlc.AppUser, authz.User, error) {
	u, err := q.GetUser(ctx, acctPG(id))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return sqlc.AppUser{}, authz.User{}, s.authz.deny(ctx, "team_target")
		}
		return sqlc.AppUser{}, authz.User{}, mapErr(err)
	}
	if u.Status == "deactivated" {
		return sqlc.AppUser{}, authz.User{}, s.authz.deny(ctx, "team_target")
	}
	return u, teamAuthzUser(u), nil
}

// teamDenied maps an authz team error to its HTTP problem. Acting on yourself
// (the master) is 409 master_protected; everything else not permitted is 404.
func (s *Server) teamDenied(ctx context.Context, subj authz.Subject, target authz.User, err error) error {
	switch {
	case errors.Is(err, authz.ErrExceedsCeiling):
		return &ProblemError{Status: http.StatusBadRequest, Code: "exceeds_ceiling"}
	case errors.Is(err, authz.ErrInvalid):
		return validation("projects", "invalid", "The requested access is not valid")
	case errors.Is(err, authz.ErrForbidden) && target.ID != "" && target.ID == subj.User.ID:
		return &ProblemError{Status: http.StatusConflict, Code: "master_protected"}
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, authz.ErrNotFound):
		return s.authz.deny(ctx, "team_target")
	}
	return mapErr(err)
}

// teamCeiling is one project the client holds, with the union of the client's
// active grant permissions on it.
type teamCeiling struct {
	ID    pgtype.UUID
	Code  string
	Name  string
	Perms authz.PermSet
}

// teamCeilings lists the client's projects with the ceiling, plus the grants
// in the shape authz.CanSetMemberAccess expects.
func (s *Server) teamCeilings(ctx context.Context, q *sqlc.Queries, clientID pgtype.UUID) ([]teamCeiling, []authz.Grant, error) {
	rows, err := q.ListClientProjectGrants(ctx, sqlc.ListClientProjectGrantsParams{ClientID: clientID})
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	var out []teamCeiling
	var grants []authz.Grant
	idx := map[[16]byte]int{}
	for _, r := range rows {
		if r.ProjectStatus == "deleted" || (r.ExpiresAt.Valid && !r.ExpiresAt.Time.After(now)) {
			continue
		}
		g := authz.Grant{ID: ids.String(r.ID), ProjectID: ids.String(r.ProjectID), PrincipalType: authz.PrincipalClient,
			PrincipalID: ids.String(clientID), Profile: authz.Profile(r.Profile), Permissions: r.Permissions, CanShare: r.CanShare}
		if r.ExpiresAt.Valid {
			t := r.ExpiresAt.Time
			g.ExpiresAt = &t
		}
		grants = append(grants, g)
		perms := authz.ProfilePerms(g.Profile, g.Permissions)
		if i, ok := idx[r.ProjectID.Bytes]; ok {
			out[i].Perms |= perms
			continue
		}
		idx[r.ProjectID.Bytes] = len(out)
		out = append(out, teamCeiling{ID: r.ProjectID, Code: r.ProjectCode, Name: r.ProjectName, Perms: perms})
	}
	return out, grants, nil
}

// teamProfileOf names a permission set: a built-in profile when it matches
// one exactly, else custom.
func teamProfileOf(p authz.PermSet) authz.Profile {
	for _, pr := range []authz.Profile{authz.ProfileFull, authz.ProfileContributor, authz.ProfileReadOnly, authz.ProfileUploadOnly} {
		if authz.ProfilePerms(pr, nil) == p {
			return pr
		}
	}
	return authz.ProfileCustom
}

func teamPermNames(p authz.PermSet) []gen.Permission {
	out := []gen.Permission{}
	for _, n := range p.Names() {
		out = append(out, gen.Permission(n))
	}
	return out
}

func teamProjectRef(id pgtype.UUID, code, name string) gen.ProjectRef {
	r := gen.ProjectRef{Id: gen.Uuid(id.Bytes), Name: name}
	if code != "" {
		r.Code = ptr(code)
	}
	return r
}

// teamViews renders team members with their access and invitation state.
func (s *Server) teamViews(ctx context.Context, q *sqlc.Queries, client sqlc.AppClient, users []sqlc.AppUser) ([]gen.TeamMember, error) {
	ceil, _, err := s.teamCeilings(ctx, q, client.ID)
	if err != nil {
		return nil, err
	}
	ceilByID := map[[16]byte]teamCeiling{}
	for _, c := range ceil {
		ceilByID[c.ID.Bytes] = c
	}
	var selected, invited []pgtype.UUID
	for _, u := range users {
		if u.ClientRole.String == "member" && u.MemberAccessMode.String == "selected" {
			selected = append(selected, u.ID)
		}
		if u.Status == "invited" {
			invited = append(invited, u.ID)
		}
	}
	access := map[[16]byte][]sqlc.ListMemberAccessForUsersRow{}
	if len(selected) > 0 {
		rows, err := q.ListMemberAccessForUsers(ctx, selected)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if _, ok := ceilByID[r.ProjectID.Bytes]; ok { // a revoked client grant removes the access too
				access[r.UserID.Bytes] = append(access[r.UserID.Bytes], r)
			}
		}
	}
	tokens := map[[16]byte]sqlc.ListInviteTokensForUsersRow{}
	if len(invited) > 0 {
		rows, err := q.ListInviteTokensForUsers(ctx, invited)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			tokens[r.UserID.Bytes] = r
		}
	}
	out := make([]gen.TeamMember, 0, len(users))
	for _, u := range users {
		m := gen.TeamMember{
			Id: gen.Uuid(u.ID.Bytes), Kind: gen.UserKind(u.Kind), Username: u.Username, DisplayName: u.DisplayName,
			Status: gen.UserStatus(u.Status), CreatedAt: u.CreatedAt.Time.UTC(), AllowedProtocols: []gen.Protocol{},
			Client: &gen.ClientRef{Id: gen.Uuid(client.ID.Bytes), Name: client.Name},
		}
		if u.Email.Valid {
			m.Email = ptr(u.Email.String)
		}
		if u.ClientRole.Valid {
			m.ClientRole = ptr(gen.ClientRole(u.ClientRole.String))
		}
		if u.LastLoginAt.Valid {
			t := u.LastLoginAt.Time.UTC()
			m.LastLoginAt = &t
		}
		for _, p := range u.AllowedProtocols {
			m.AllowedProtocols = append(m.AllowedProtocols, gen.Protocol(p))
		}
		fa := gen.FileAccessScopeGrantedProjects
		summary := "All projects"
		if u.ClientRole.String == "member" {
			mode := gen.MemberAccessMode(u.MemberAccessMode.String)
			if mode != gen.Selected {
				mode = gen.AllClientProjects
			}
			acc := gen.MemberAccess{Mode: mode, Projects: []gen.MemberProjectAccess{}}
			if mode == gen.AllClientProjects {
				for _, c := range ceil {
					acc.Projects = append(acc.Projects, gen.MemberProjectAccess{
						Project: teamProjectRef(c.ID, c.Code, c.Name), Profile: gen.Profile(teamProfileOf(c.Perms)), Permissions: ptr(teamPermNames(c.Perms))})
				}
			} else {
				var names []string
				for _, r := range access[u.ID.Bytes] {
					prof := authz.Profile(r.Profile)
					acc.Projects = append(acc.Projects, gen.MemberProjectAccess{
						Project: teamProjectRef(r.ProjectID, r.ProjectCode, r.ProjectName), Profile: gen.Profile(prof),
						Permissions: ptr(teamPermNames(authz.ProfilePerms(prof, r.Permissions)))})
					names = append(names, r.ProjectName)
				}
				switch {
				case len(names) == 0:
					fa, summary = gen.FileAccessScopeNone, "No projects"
				case len(names) == 1:
					summary = names[0]
				case len(names) == 2:
					summary = "Both projects"
				default:
					summary = fmt.Sprintf("%d projects", len(names))
				}
			}
			m.Access = &acc
		}
		m.FileAccess, m.ProjectAccessSummary = &fa, &summary
		if t, ok := tokens[u.ID.Bytes]; ok && u.Status == "invited" {
			m.Invitation = &gen.InvitationState{SentAt: t.CreatedAt.Time.UTC(), ExpiresAt: t.ExpiresAt.Time.UTC(),
				Expired: t.UsedAt.Valid || !t.ExpiresAt.Time.After(s.now())}
		}
		out = append(out, m)
	}
	return out, nil
}

// teamViewOne renders one member from a fresh read.
func (s *Server) teamViewOne(ctx context.Context, clientID, userID pgtype.UUID) (gen.TeamMember, error) {
	client, err := s.q.GetClient(ctx, clientID)
	if err != nil {
		return gen.TeamMember{}, err
	}
	u, err := s.q.GetUser(ctx, userID)
	if err != nil {
		return gen.TeamMember{}, err
	}
	v, err := s.teamViews(ctx, s.q, client, []sqlc.AppUser{u})
	if err != nil {
		return gen.TeamMember{}, err
	}
	return v[0], nil
}

func teamEmailOK(e string) bool {
	a, err := mail.ParseAddress(e)
	return err == nil && a.Address == e && len(e) <= 254 && !strings.ContainsAny(e, "\r\n")
}

func teamName(n string) (string, bool) {
	n = strings.TrimSpace(n)
	return n, n != "" && len([]rune(n)) <= 200
}

// teamProtocolsWithin validates a protocol list against the client's set.
func teamProtocolsWithin(in []gen.Protocol, client sqlc.AppClient, field string) ([]string, error) {
	have := map[string]bool{}
	for _, p := range client.AllowedProtocols {
		have[p] = true
	}
	seen := map[string]bool{}
	out := []string{}
	for _, p := range in {
		n := string(p)
		if !acctValidProtocol(n) {
			return nil, validation(field, "invalid", "Unknown protocol "+n)
		}
		if !have[n] {
			return nil, &ProblemError{Status: http.StatusBadRequest, Code: "exceeds_ceiling",
				Errors: []gen.FieldError{{Field: field, Code: "exceeds_ceiling", Message: ptr("The client does not have this protocol")}}}
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

var teamUsernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

// teamDeriveUsername builds a username from the local part of an email.
func teamDeriveUsername(email string) string {
	local := strings.ToLower(email[:strings.LastIndex(email, "@")])
	var b strings.Builder
	for _, r := range local {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	n := strings.TrimLeft(b.String(), "._-")
	if len(n) > 56 {
		n = n[:56]
	}
	for len(n) < 3 {
		n += "x"
	}
	return n
}

func (s *Server) teamFreeUsername(ctx context.Context, base string) (string, error) {
	cand := base
	for i := 0; i < 8; i++ {
		if _, err := s.q.GetUserByUsername(ctx, cand); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return cand, nil
			}
			return "", err
		}
		cand = fmt.Sprintf("%s%d", base, 100+rand.IntN(900))
	}
	return "", store.ErrUsernameTaken
}

// teamMailData is the outbox payload of invitation and reset emails. It
// carries the keys internal/mail templates read (name, token, expires, ...)
// and the pre-built link.
func (s *Server) teamMailData(name, token, path string, exp time.Time, extra map[string]any) map[string]any {
	d := map[string]any{
		"name": name, "token": token, "expires": "on " + exp.UTC().Format("2006-01-02 15:04 UTC"),
		"link": strings.TrimRight(s.d.PublicURL, "/") + path + token, "expires_at": exp.UTC().Format(time.RFC3339),
	}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

// -------------------------------------------------------------- team members

// ListTeamMembers implements GET /team/members.
func (s *Server) ListTeamMembers(ctx context.Context, req gen.ListTeamMembersRequestObject) (gen.ListTeamMembersResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, err := s.teamActor(ctx, authz.CapTeamManage, authz.CapTeamAccess)
	if err != nil {
		return nil, err
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	pp := store.PageParams{}
	if req.Params.Cursor != nil {
		pp.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		pp.Limit = *req.Params.Limit
	}
	after, err := pp.After()
	if err != nil {
		return nil, validation("cursor", "invalid", "The cursor is not valid")
	}
	var qs pgtype.Text
	if req.Params.Q != nil && strings.TrimSpace(*req.Params.Q) != "" {
		qs = pgtype.Text{String: strings.TrimSpace(*req.Params.Q), Valid: true}
	}
	rows, err := s.q.ListClientTeamMembers(ctx, sqlc.ListClientTeamMembersParams{ClientID: cid, After: after, Q: qs, Lim: pp.Lim()})
	if err != nil {
		return nil, mapErr(err)
	}
	size := int(pp.Lim()) - 1
	var next *string
	if len(rows) > size {
		rows = rows[:size]
		next = ptr(store.EncodeCursor(rows[size-1].ID))
	}
	users := make([]sqlc.AppUser, 0, len(rows))
	for _, r := range rows {
		users = append(users, sqlc.AppUser{ID: r.ID, Kind: r.Kind, Username: r.Username, Email: r.Email, DisplayName: r.DisplayName,
			Status: r.Status, ClientID: r.ClientID, StaffRoleID: r.StaffRoleID, PasswordHash: r.PasswordHash,
			PasswordChangedAt: r.PasswordChangedAt, MustChangePassword: r.MustChangePassword, AllowedProtocols: r.AllowedProtocols,
			ClientRole: r.ClientRole, MemberAccessMode: r.MemberAccessMode, LastLoginAt: r.LastLoginAt, CreatedAt: r.CreatedAt,
			CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt})
	}
	client, err := s.q.GetClient(ctx, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	items, err := s.teamViews(ctx, s.q, client, users)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ListTeamMembers200JSONResponse(gen.TeamMemberPage{Items: items, NextCursor: next}), nil
}

// InviteTeamMember implements POST /team/members.
func (s *Server) InviteTeamMember(ctx context.Context, req gen.InviteTeamMemberRequestObject) (gen.InviteTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, p, err := s.teamActor(ctx, authz.CapTeamInvite)
	if err != nil {
		return nil, err
	}
	if err := authz.CanInviteMember(subj, ""); err != nil {
		return nil, s.teamDenied(ctx, subj, authz.User{}, err)
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	email := strings.TrimSpace(b.Email)
	if !teamEmailOK(email) {
		return nil, validation("email", "invalid", "Enter a valid email address")
	}
	name, ok := teamName(b.DisplayName)
	if !ok {
		return nil, validation("display_name", "invalid", "Enter a name up to 200 characters")
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	client, err := s.q.GetClient(ctx, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	protocols := append([]string{}, client.AllowedProtocols...)
	if b.AllowedProtocols != nil {
		if protocols, err = teamProtocolsWithin(*b.AllowedProtocols, client, "allowed_protocols"); err != nil {
			return nil, err
		}
	}
	var username string
	if b.Username != nil {
		username = strings.ToLower(strings.TrimSpace(*b.Username))
		if !teamUsernameRe.MatchString(username) {
			return nil, validation("username", "invalid", "Use 3 to 64 letters, digits, dots, dashes or underscores")
		}
	} else if username, err = s.teamFreeUsername(ctx, teamDeriveUsername(email)); err != nil {
		return nil, mapErr(err)
	}
	mode, wants, err := s.teamParseAccess(ctx, subj, authz.User{ClientID: subj.User.ClientID, Kind: authz.KindClient, ClientRole: authz.RoleMember}, b.Access, s.q)
	if err != nil {
		return nil, err
	}
	actorID, _ := ids.Parse(p.User.ID)
	newID := ids.NewUUID()
	var raw string
	var exp time.Time
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: newID, Kind: "client", Username: username, Email: pgtype.Text{String: email, Valid: true}, DisplayName: name,
			Status: "invited", ClientID: cid, AllowedProtocols: protocols, ClientRole: pgtype.Text{String: "member", Valid: true},
			MemberAccessMode: pgtype.Text{String: mode, Valid: true}, SecurityStamp: newStamp(), CreatedBy: actorID,
		}); err != nil {
			return err
		}
		for _, w := range wants {
			if _, err := q.UpsertMemberAccess(ctx, sqlc.UpsertMemberAccessParams{UserID: newID, ProjectID: w.project, Profile: w.profile,
				Permissions: w.perms, CreatedBy: actorID}); err != nil {
				return err
			}
		}
		var err error
		if raw, exp, err = s.txTokens(tx).Issue(ctx, ids.String(newID), authn.PurposeInvite); err != nil {
			return err
		}
		if err := s.outbox(ctx, tx, email, "invitation_client", s.teamMailData(name, raw, "/invite/", exp,
			map[string]any{"inviter": subj.User.DisplayName, "client": client.Name, "username": username})); err != nil {
			return err
		}
		dom := email[strings.LastIndex(email, "@")+1:]
		return s.writeAudit(ctx, tx,
			auditlog.New(ctx, "account.team.member.invited", audit.OutcomeSuccess, auditlog.Client(subj.User.ClientID),
				auditlog.Object("user", ids.String(newID), username), auditlog.Meta("role", "member"), auditlog.Meta("protocols", protocols)),
			auditlog.New(ctx, "account.invitation.sent", audit.OutcomeSuccess, auditlog.Client(subj.User.ClientID),
				auditlog.Object("user", ids.String(newID), username), auditlog.Meta("email_domain", dom)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	v, err := s.teamViewOne(ctx, cid, newID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.InviteTeamMember201JSONResponse(v), nil
}

// GetTeamMember implements GET /team/members/{user_id}.
func (s *Server) GetTeamMember(ctx context.Context, req gen.GetTeamMemberRequestObject) (gen.GetTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, err := s.teamActor(ctx, authz.CapTeamManage)
	if err != nil {
		return nil, err
	}
	_, au, err := s.teamLoad(ctx, s.q, req.UserId)
	if err != nil {
		return nil, err
	}
	if err := authz.CanManageMember(subj, au); err != nil {
		return nil, s.teamDenied(ctx, subj, au, err)
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	v, err := s.teamViewOne(ctx, cid, acctPG(req.UserId))
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetTeamMember200JSONResponse(v), nil
}

// teamManage is the common prologue of the team.manage mutations: authorize,
// load the target, check it is a member of the caller's client.
func (s *Server) teamManage(ctx context.Context, id gen.Uuid) (authz.Subject, Principal, sqlc.AppUser, pgtype.UUID, error) {
	subj, p, err := s.teamActor(ctx, authz.CapTeamManage)
	if err != nil {
		return subj, p, sqlc.AppUser{}, pgtype.UUID{}, err
	}
	u, au, err := s.teamLoad(ctx, s.q, id)
	if err != nil {
		return subj, p, u, pgtype.UUID{}, err
	}
	if err := authz.CanManageMember(subj, au); err != nil {
		return subj, p, u, pgtype.UUID{}, s.teamDenied(ctx, subj, au, err)
	}
	cid, err := teamClientPG(subj)
	return subj, p, u, cid, err
}

// UpdateTeamMember implements PATCH /team/members/{user_id}.
func (s *Server) UpdateTeamMember(ctx context.Context, req gen.UpdateTeamMemberRequestObject) (gen.UpdateTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, cid, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	arg := sqlc.UpdateUserParams{ID: u.ID}
	var fields []string
	if req.Body.DisplayName != nil {
		n, ok := teamName(*req.Body.DisplayName)
		if !ok {
			return nil, validation("display_name", "invalid", "Enter a name up to 200 characters")
		}
		arg.DisplayName = pgtype.Text{String: n, Valid: true}
		fields = append(fields, "display_name")
	}
	if req.Body.Email != nil {
		e := strings.TrimSpace(*req.Body.Email)
		if !teamEmailOK(e) {
			return nil, validation("email", "invalid", "Enter a valid email address")
		}
		arg.SetEmail, arg.Email = true, pgtype.Text{String: e, Valid: true}
		fields = append(fields, "email")
	}
	if len(fields) == 0 {
		return nil, validation("body", "empty", "Provide display_name or email")
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := store.Queries(tx).UpdateUser(ctx, arg); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.team.member.updated", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username), auditlog.Meta("fields", fields)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.UserChanged(ids.String(u.ID))
	v, err := s.teamViewOne(ctx, cid, u.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateTeamMember200JSONResponse(v), nil
}

// teamDeactivate suspends or removes a member: status change, every web
// session revoked, audit; the caller propagates after commit (I7).
func (s *Server) teamStatusChange(ctx context.Context, u sqlc.AppUser, status, evType string, subj authz.Subject, opts ...auditlog.Option) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := store.Queries(tx).SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: u.ID, Status: status, SecurityStamp: newStamp()}); err != nil {
			return err
		}
		if status == "suspended" || status == "deactivated" {
			reason := authn.RevokeSuspended
			if _, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, ids.String(u.ID), reason, s.now(), ""); err != nil {
				return err
			}
		}
		if status == "suspended" {
			if err := notify.AccountSuspended(ctx, tx, u.ID); err != nil {
				return err
			}
		}
		opts = append([]auditlog.Option{auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username)}, opts...)
		return s.writeAudit(ctx, tx, auditlog.New(ctx, evType, audit.OutcomeSuccess, opts...))
	})
}

// RemoveTeamMember implements DELETE /team/members/{user_id}.
func (s *Server) RemoveTeamMember(ctx context.Context, req gen.RemoveTeamMemberRequestObject) (gen.RemoveTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, _, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if err := s.teamStatusChange(ctx, u, "deactivated", "account.team.member.removed", subj); err != nil {
		return nil, mapErr(err)
	}
	s.prop.UserSuspended(ids.String(u.ID))
	return gen.RemoveTeamMember204Response{}, nil
}

// SuspendTeamMember implements POST /team/members/{user_id}/suspend.
func (s *Server) SuspendTeamMember(ctx context.Context, req gen.SuspendTeamMemberRequestObject) (gen.SuspendTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, cid, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	var opts []auditlog.Option
	if req.Body != nil && req.Body.Reason != nil {
		r := strings.TrimSpace(*req.Body.Reason)
		if len([]rune(r)) > 500 {
			return nil, validation("reason", "too_long", "Use at most 500 characters")
		}
		if r != "" {
			opts = append(opts, auditlog.Meta("reason", r))
		}
	}
	if u.Status != "suspended" { // already suspended: idempotent
		if err := s.teamStatusChange(ctx, u, "suspended", "account.team.member.suspended", subj, opts...); err != nil {
			return nil, mapErr(err)
		}
		s.prop.UserSuspended(ids.String(u.ID))
	}
	v, err := s.teamViewOne(ctx, cid, u.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SuspendTeamMember200JSONResponse(v), nil
}

// ReactivateTeamMember implements POST /team/members/{user_id}/reactivate.
func (s *Server) ReactivateTeamMember(ctx context.Context, req gen.ReactivateTeamMemberRequestObject) (gen.ReactivateTeamMemberResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, cid, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if u.Status == "suspended" {
		status := "active"
		if !u.PasswordHash.Valid { // never accepted the invitation: back to invited
			status = "invited"
		}
		if err := s.teamStatusChange(ctx, u, status, "account.team.member.reactivated", subj); err != nil {
			return nil, mapErr(err)
		}
		s.prop.UserChanged(ids.String(u.ID))
	}
	v, err := s.teamViewOne(ctx, cid, u.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ReactivateTeamMember200JSONResponse(v), nil
}

// SetTeamMemberProtocols implements PUT /team/members/{user_id}/protocols.
func (s *Server) SetTeamMemberProtocols(ctx context.Context, req gen.SetTeamMemberProtocolsRequestObject) (gen.SetTeamMemberProtocolsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, cid, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	client, err := s.q.GetClient(ctx, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	protos, err := teamProtocolsWithin(req.Body.AllowedProtocols, client, "allowed_protocols")
	if err != nil {
		return nil, err
	}
	if err := s.protocolsGloballyEnabled(ctx, protos, "allowed_protocols"); err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := store.Queries(tx).SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: u.ID, AllowedProtocols: protos}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.protocols.changed", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username),
			auditlog.Previous(map[string]any{"protocols": u.AllowedProtocols}), auditlog.NewValue(map[string]any{"protocols": protos}),
			auditlog.Meta("protocols", protos)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.UserChanged(ids.String(u.ID))
	v, err := s.teamViewOne(ctx, cid, u.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SetTeamMemberProtocols200JSONResponse(v), nil
}

// teamWant is one validated per-project access row.
type teamWant struct {
	project pgtype.UUID
	profile string
	perms   []string
}

// teamParseAccess validates an access request (nil: all client projects)
// against the client ceiling with authz.CanSetMemberAccess. target is the
// member the access is for (a synthetic member on invite).
func (s *Server) teamParseAccess(ctx context.Context, subj authz.Subject, target authz.User, in *gen.MemberAccessWrite, q *sqlc.Queries) (string, []teamWant, error) {
	if in == nil || in.Mode == gen.AllClientProjects {
		return "all_client_projects", nil, nil
	}
	if in.Mode != gen.Selected {
		return "", nil, validation("access.mode", "invalid", "Choose all_client_projects or selected")
	}
	if in.Projects == nil {
		return "", nil, validation("access.projects", "required", "List the projects for selected access")
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return "", nil, err
	}
	_, grants, err := s.teamCeilings(ctx, q, cid)
	if err != nil {
		return "", nil, mapErr(err)
	}
	seen := map[[16]byte]bool{}
	var out []teamWant
	for i, pr := range *in.Projects {
		field := fmt.Sprintf("access.projects[%d]", i)
		if seen[pr.ProjectId] {
			return "", nil, validation(field+".project_id", "duplicate", "Each project may appear once")
		}
		seen[pr.ProjectId] = true
		if !authz.ValidProfile(authz.Profile(pr.Profile)) {
			return "", nil, validation(field+".profile", "invalid", "Unknown profile")
		}
		var perms []string
		if pr.Permissions != nil {
			for _, x := range *pr.Permissions {
				perms = append(perms, string(x))
			}
		}
		proj, err := q.GetProject(ctx, pgtype.UUID{Bytes: pr.ProjectId, Valid: true})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", nil, s.authz.deny(ctx, "team_project")
			}
			return "", nil, mapErr(err)
		}
		req := authz.AccessRequest{Profile: authz.Profile(pr.Profile), Permissions: perms}
		if err := authz.CanSetMemberAccess(s.now(), subj, target, authz.Project{ID: ids.String(proj.ID), Status: authz.ProjectStatus(proj.Status)}, grants, req); err != nil {
			if errors.Is(err, authz.ErrInvalid) {
				return "", nil, validation(field, "invalid", "The profile or permissions are not valid")
			}
			if errors.Is(err, authz.ErrExceedsCeiling) {
				return "", nil, &ProblemError{Status: http.StatusBadRequest, Code: "exceeds_ceiling",
					Errors: []gen.FieldError{{Field: field, Code: "exceeds_ceiling", Message: ptr("The client does not hold this level of access")}}}
			}
			return "", nil, s.teamDenied(ctx, subj, target, err)
		}
		w := teamWant{project: proj.ID, profile: string(pr.Profile)}
		if authz.Profile(pr.Profile) == authz.ProfileCustom {
			for _, x := range perms {
				if x != "share" { // share is derived, never stored
					w.perms = append(w.perms, x)
				}
			}
		}
		out = append(out, w)
	}
	return "selected", out, nil
}

// SetTeamMemberAccess implements PUT /team/members/{user_id}/access.
func (s *Server) SetTeamMemberAccess(ctx context.Context, req gen.SetTeamMemberAccessRequestObject) (gen.SetTeamMemberAccessResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, p, err := s.teamActor(ctx, authz.CapTeamAccess)
	if err != nil {
		return nil, err
	}
	u, au, err := s.teamLoad(ctx, s.q, req.UserId)
	if err != nil {
		return nil, err
	}
	if err := authz.CanSetMemberAccessMode(subj, au); err != nil {
		return nil, s.teamDenied(ctx, subj, au, err)
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if !req.Body.Mode.Valid() {
		return nil, validation("mode", "invalid", "Choose all_client_projects or selected")
	}
	mode, wants, err := s.teamParseAccess(ctx, subj, au, req.Body, s.q)
	if err != nil {
		return nil, err
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	actorID, _ := ids.Parse(p.User.ID)
	newProjects := make([]map[string]any, 0, len(wants))
	for _, w := range wants {
		newProjects = append(newProjects, map[string]any{"project_id": ids.String(w.project), "profile": w.profile})
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.SetUserMemberAccessMode(ctx, sqlc.SetUserMemberAccessModeParams{ID: u.ID, MemberAccessMode: pgtype.Text{String: mode, Valid: true}}); err != nil {
			return err
		}
		if _, err := q.RevokeAllMemberAccess(ctx, u.ID); err != nil {
			return err
		}
		for _, w := range wants {
			if _, err := q.UpsertMemberAccess(ctx, sqlc.UpsertMemberAccessParams{UserID: u.ID, ProjectID: w.project, Profile: w.profile,
				Permissions: w.perms, CreatedBy: actorID}); err != nil {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.team.access.changed", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username),
			auditlog.Previous(map[string]any{"mode": u.MemberAccessMode.String}),
			auditlog.NewValue(map[string]any{"mode": mode, "projects": newProjects})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.UserChanged(ids.String(u.ID))
	v, err := s.teamViewOne(ctx, cid, u.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SetTeamMemberAccess200JSONResponse(v), nil
}

// SendTeamMemberPasswordReset implements POST /team/members/{user_id}/password-reset.
// The master never sees or sets the password: the member gets the usual link.
func (s *Server) SendTeamMemberPasswordReset(ctx context.Context, req gen.SendTeamMemberPasswordResetRequestObject) (gen.SendTeamMemberPasswordResetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, u, _, err := s.teamManage(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if u.Status != "active" || !u.Email.Valid {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "invalid_state", Detail: "Only active members with an email address can be sent a reset link"}
	}
	if ok, retry := s.limits.allow("team-reset|"+ids.String(u.ID), 3, time.Hour); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		raw, exp, err := s.txTokens(tx).Issue(ctx, ids.String(u.ID), authn.PurposePasswordReset)
		if err != nil {
			return err
		}
		if err := s.outbox(ctx, tx, u.Email.String, "password_reset", s.teamMailData(u.DisplayName, raw, "/reset/", exp,
			map[string]any{"username": u.Username})); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.password.reset.requested", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SendTeamMemberPasswordReset202JSONResponse{Accepted: gen.True, Message: ptr("A password-reset link is on its way to the member.")}, nil
}

// ResendTeamInvitation implements POST /team/members/{user_id}/invitation.
func (s *Server) ResendTeamInvitation(ctx context.Context, req gen.ResendTeamInvitationRequestObject) (gen.ResendTeamInvitationResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, err := s.teamActor(ctx, authz.CapTeamInvite)
	if err != nil {
		return nil, err
	}
	u, au, err := s.teamLoad(ctx, s.q, req.UserId)
	if err != nil {
		return nil, err
	}
	switch {
	case au.Kind != authz.KindClient || au.ClientID != subj.User.ClientID:
		return nil, s.teamDenied(ctx, subj, au, authz.ErrNotFound)
	case au.ID == subj.User.ID || au.ClientRole != authz.RoleMember:
		return nil, s.teamDenied(ctx, subj, au, authz.ErrForbidden)
	}
	if u.Status != "invited" || !u.Email.Valid {
		return nil, &ProblemError{Status: http.StatusConflict, Code: "invalid_state", Detail: "The member has no pending invitation"}
	}
	if ok, retry := s.limits.allow("team-invite|"+ids.String(u.ID), 5, time.Hour); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	client, err := s.q.GetClient(ctx, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		raw, exp, err := s.txTokens(tx).Issue(ctx, ids.String(u.ID), authn.PurposeInvite)
		if err != nil {
			return err
		}
		if err := s.outbox(ctx, tx, u.Email.String, "invitation_client", s.teamMailData(u.DisplayName, raw, "/invite/", exp,
			map[string]any{"inviter": subj.User.DisplayName, "client": client.Name, "username": u.Username})); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.invitation.sent", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(u.ID), u.Username)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ResendTeamInvitation202JSONResponse{Accepted: gen.True, Message: ptr("The invitation was sent again.")}, nil
}

// ListTeamProjects implements GET /team/projects.
func (s *Server) ListTeamProjects(ctx context.Context, _ gen.ListTeamProjectsRequestObject) (gen.ListTeamProjectsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, _, err := s.teamActor(ctx, authz.CapTeamInvite, authz.CapTeamAccess)
	if err != nil {
		return nil, err
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	ceil, _, err := s.teamCeilings(ctx, s.q, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	items := []gen.TeamProject{}
	for _, c := range ceil {
		items = append(items, gen.TeamProject{Project: teamProjectRef(c.ID, c.Code, c.Name),
			CeilingProfile: gen.Profile(teamProfileOf(c.Perms)), CeilingPermissions: teamPermNames(c.Perms)})
	}
	return gen.ListTeamProjects200JSONResponse(gen.TeamProjectList{Items: items}), nil
}

// TransferClientMaster implements POST /team/transfer-master. One transaction
// swaps the roles under a row lock on the client, so the one-master invariant
// (partial unique index) holds at every commit.
func (s *Server) TransferClientMaster(ctx context.Context, req gen.TransferClientMasterRequestObject) (gen.TransferClientMasterResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, p, err := s.teamActor(ctx, authz.CapTeamTransferMaster)
	if err != nil {
		return nil, err
	}
	// No requireStepUp: the body password, verified below, is the step-up
	// (the same as ReplaceClientMaster).
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if ids.String(acctPG(req.Body.TargetUserId)) == subj.User.ID {
		return nil, validation("target_user_id", "self", "Choose another member")
	}
	target, au, err := s.teamLoad(ctx, s.q, req.Body.TargetUserId)
	if err != nil {
		return nil, err
	}
	if err := authz.CanTransferMaster(subj, au); err != nil {
		return nil, s.teamDenied(ctx, subj, au, err)
	}
	if err := s.verifyOwnPassword(ctx, p, "password", req.Body.Password); err != nil {
		return nil, err
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	actorID, _ := ids.Parse(p.User.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.LockClientForTeam(ctx, cid); err != nil {
			return err
		}
		// Re-read both under the lock: roles may have changed since the check.
		cur, err := q.GetUser(ctx, actorID)
		if err != nil {
			return err
		}
		tgt, err := q.GetUser(ctx, target.ID)
		if err != nil {
			return err
		}
		if cur.ClientRole.String != "master" || cur.Status != "active" || tgt.ClientID != cid || tgt.ClientRole.String != "member" || tgt.Status != "active" {
			return authz.ErrNotFound
		}
		if _, err := q.SetUserClientRole(ctx, sqlc.SetUserClientRoleParams{ID: cur.ID,
			ClientRole: pgtype.Text{String: "member", Valid: true}, MemberAccessMode: pgtype.Text{String: "all_client_projects", Valid: true}}); err != nil {
			return err
		}
		if _, err := q.SetUserClientRole(ctx, sqlc.SetUserClientRoleParams{ID: tgt.ID, ClientRole: pgtype.Text{String: "master", Valid: true}}); err != nil {
			return err
		}
		if _, err := q.RevokeAllMemberAccess(ctx, tgt.ID); err != nil {
			return err
		}
		// A master holds the client's full protocol set.
		cl, err := q.GetClient(ctx, cid)
		if err != nil {
			return err
		}
		if _, err := q.SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: tgt.ID, AllowedProtocols: append([]string{}, cl.AllowedProtocols...)}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.master.transferred", audit.OutcomeSuccess,
			auditlog.Client(subj.User.ClientID), auditlog.Object("user", ids.String(tgt.ID), tgt.Username),
			auditlog.Previous(map[string]any{"master_user_id": ids.String(cur.ID)}),
			auditlog.NewValue(map[string]any{"master_user_id": ids.String(tgt.ID)})))
	})
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) {
			return nil, s.authz.deny(ctx, "team_target")
		}
		return nil, mapErr(err)
	}
	s.prop.UserChanged(subj.User.ID)
	s.prop.UserChanged(ids.String(target.ID))
	return gen.TransferClientMaster204Response{}, nil
}

// ----------------------------------------------------------------- activity

var (
	teamVisibleOnce  sync.Once
	teamVisibleTypes []string
)

// teamClientVisibleTypes is the I5 event-type allowlist: catalogue events
// flagged ClientVisible.
func teamClientVisibleTypes() []string {
	teamVisibleOnce.Do(func() {
		for _, d := range audit.Defs() {
			if d.ClientVisible {
				teamVisibleTypes = append(teamVisibleTypes, d.Type)
			}
		}
	})
	return teamVisibleTypes
}

// teamActivitySQL is the fixed client-activity predicate (I5). It selects no IP
// address, user agent or metadata column, and is scoped by client_id.
const teamActivitySQL = `
SELECT e.id, e.recorded_at, e.event_type, e.outcome, e.actor_user_id, e.actor_username, e.actor_role,
  e.project_id, e.object_type, e.object_id, e.object_name, e.object_path, e.target_path, e.source,
  u.display_name, p.code, p.name
FROM audit.events e
LEFT JOIN app.users u ON u.id = e.actor_user_id
LEFT JOIN app.projects p ON p.id = e.project_id
WHERE e.client_id = $1::uuid AND e.event_type = ANY($2::text[])
  AND (e.project_id IS NULL OR e.project_id = ANY($3::uuid[]))
  AND (CASE WHEN $4::boolean THEN e.actor_user_id IN (SELECT id FROM app.users WHERE client_id = $1::uuid)
            ELSE e.actor_user_id = $5::uuid END)
  AND ($6::uuid IS NULL OR e.actor_user_id = $6::uuid)
  AND ($7::uuid IS NULL OR e.project_id = $7::uuid)
  AND ($8::text IS NULL OR e.category = $8::text)
  AND ($9::timestamptz IS NULL OR e.occurred_at >= $9::timestamptz)
  AND ($10::timestamptz IS NULL OR e.occurred_at < $10::timestamptz)
  AND ($11::timestamptz IS NULL OR (e.recorded_at, e.id) < ($11::timestamptz, $12::uuid))
ORDER BY e.recorded_at DESC, e.id DESC
LIMIT $13`

func teamEncodeActivityCursor(t time.Time, id pgtype.UUID) string {
	var b [24]byte
	binary.BigEndian.PutUint64(b[:8], uint64(t.UnixMicro()))
	copy(b[8:], id.Bytes[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func teamDecodeActivityCursor(c string) (pgtype.Timestamptz, pgtype.UUID, error) {
	if c == "" {
		return pgtype.Timestamptz{}, pgtype.UUID{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(b) != 24 {
		return pgtype.Timestamptz{}, pgtype.UUID{}, store.ErrBadCursor
	}
	var id pgtype.UUID
	copy(id.Bytes[:], b[8:])
	id.Valid = true
	return pgtype.Timestamptz{Time: time.UnixMicro(int64(binary.BigEndian.Uint64(b[:8]))).UTC(), Valid: true}, id, nil
}

func teamActivityAction(typ string) string {
	switch typ {
	case "file.upload.completed":
		return "uploaded"
	case "file.upload.started":
		return "started an upload"
	case "file.upload.failed":
		return "upload failed"
	case "file.upload.cancelled":
		return "cancelled an upload"
	case "file.upload.abandoned":
		return "abandoned an upload"
	case "file.download.completed":
		return "downloaded"
	case "file.download.started":
		return "started a download"
	case "file.download.failed", "file.download.interrupted":
		return "download did not finish"
	case "file.download.bulk.started", "file.download.bulk.completed", "file.download.bulk.failed":
		return "downloaded several files"
	case "file.previewed":
		return "previewed"
	case "file.deleted", "folder.deleted":
		return "deleted"
	case "file.restored", "folder.restored":
		return "restored"
	case "file.office.opened":
		return "opened in the editor"
	case "file.office.saved":
		return "saved changes to"
	case "file.office.save_failed":
		return "could not save changes to"
	case "file.conversion.requested":
		return "asked to convert"
	case "file.conversion.completed":
		return "converted"
	case "file.conversion.failed":
		return "could not convert"
	case "file.encrypted_share.requested":
		return "emailed an encrypted copy of"
	case "file.encrypted_share.opened":
		return "opened the encrypted copy of"
	case "file.encrypted_share.revoked":
		return "revoked the encrypted copy of"
	case "file.encrypted_share.failed":
		return "entered a wrong code for"
	case "file.signature.requested":
		return "asked for a signature on"
	case "file.signature.viewed":
		return "opened the signing page for"
	case "file.signature.signed":
		return "signed"
	case "file.signature.declined":
		return "declined to sign"
	case "file.signature.canceled":
		return "canceled the signature request for"
	case "file.purged":
		return "permanently deleted"
	case "file.renamed", "folder.renamed":
		return "renamed"
	case "file.moved", "folder.moved":
		return "moved"
	case "file.copied", "folder.copied":
		return "copied"
	case "file.version.created":
		return "saved a new version of"
	case "file.version.restored":
		return "restored a version of"
	case "file.version.purged":
		return "removed a version of"
	case "folder.created":
		return "created a folder"
	case "folder.permissions.changed":
		return "changed folder permissions"
	case "account.team.member.invited":
		return "invited"
	case "account.team.member.updated":
		return "updated"
	case "account.team.member.suspended":
		return "suspended"
	case "account.team.member.reactivated":
		return "reactivated"
	case "account.team.member.removed":
		return "removed"
	case "account.team.access.changed":
		return "changed project access for"
	case "auth.login.succeeded":
		return "signed in"
	case "auth.login.failed":
		return "sign-in failed"
	}
	return strings.ReplaceAll(typ, ".", " ")
}

func teamChannel(source string) gen.Channel {
	switch source {
	case "web", "api":
		return gen.ChannelWeb
	case "share":
		return gen.ChannelShare
	case "sftp", "scp":
		return gen.ChannelSftp
	case "ftp":
		return gen.ChannelFtp
	case "ftps":
		return gen.ChannelFtps
	case "webdav":
		return gen.ChannelWebdav
	}
	return gen.ChannelSystem
}

// ListActivity implements GET /activity: a member sees their own events, the
// master (team.activity) the team's, always within the client's granted
// projects and the client-visible event types, with no IP or user agent.
func (s *Server) ListActivity(ctx context.Context, req gen.ListActivityRequestObject) (gen.ListActivityResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	scope := authz.TeamActivityScope(subj)
	if scope == authz.ActivityNone || (scope == authz.ActivityClient && !authz.Can(subj, authz.CapTeamActivity)) {
		return nil, s.authz.deny(ctx, "activity_scope")
	}
	cid, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	pr := req.Params
	pp := store.PageParams{}
	if pr.Cursor != nil {
		pp.Cursor = *pr.Cursor
	}
	if pr.Limit != nil {
		pp.Limit = *pr.Limit
	}
	afterTS, afterID, err := teamDecodeActivityCursor(pp.Cursor)
	if err != nil {
		return nil, validation("cursor", "invalid", "The cursor is not valid")
	}
	category := pgtype.Text{}
	if pr.Category != nil {
		if !pr.Category.Valid() {
			return nil, validation("category", "invalid", "Unknown category")
		}
		category = pgtype.Text{String: string(*pr.Category), Valid: true}
	}
	var from, to pgtype.Timestamptz
	if pr.From != nil {
		from = pgtype.Timestamptz{Time: *pr.From, Valid: true}
	}
	if pr.To != nil {
		to = pgtype.Timestamptz{Time: *pr.To, Valid: true}
	}
	// Projects the caller may see: the client's, narrowed to the member's own.
	ceil, _, err := s.teamCeilings(ctx, s.q, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	allowed := map[[16]byte]bool{}
	for _, c := range ceil {
		allowed[c.ID.Bytes] = true
	}
	if scope == authz.ActivitySelf && subj.User.MemberAccessMode == authz.AccessSelected {
		own := map[[16]byte]bool{}
		rows, err := s.q.ListMemberAccessForUsers(ctx, []pgtype.UUID{uid})
		if err != nil {
			return nil, mapErr(err)
		}
		for _, r := range rows {
			own[r.ProjectID.Bytes] = true
		}
		for k := range allowed {
			if !own[k] {
				delete(allowed, k)
			}
		}
	}
	projectIDs := []pgtype.UUID{}
	for k := range allowed {
		projectIDs = append(projectIDs, pgtype.UUID{Bytes: k, Valid: true})
	}
	var actorFilter, projectFilter pgtype.UUID
	if scope == authz.ActivityClient && pr.UserId != nil {
		actorFilter = acctPG(*pr.UserId)
	}
	if pr.ProjectId != nil {
		projectFilter = acctPG(*pr.ProjectId)
	}
	selfID := pgtype.UUID{}
	if scope == authz.ActivitySelf {
		selfID = uid
	}
	rows, err := s.d.DB.Query(ctx, teamActivitySQL, cid, teamClientVisibleTypes(), projectIDs, scope == authz.ActivityClient, selfID,
		actorFilter, projectFilter, category, from, to, afterTS, afterID, pp.Lim())
	if err != nil {
		return nil, mapErr(store.MapError(err))
	}
	defer rows.Close()
	size := int(pp.Lim()) - 1
	page := gen.ActivityPage{Items: []gen.ActivityItem{}}
	var lastTS time.Time
	var lastID pgtype.UUID
	for rows.Next() {
		var (
			id, actorID, projID, objID                              pgtype.UUID
			recorded                                                time.Time
			evType, outcome, source                                 string
			actorName, actorRole, objType, objName, objPath, target pgtype.Text
			display, pcode, pname                                   pgtype.Text
		)
		if err := rows.Scan(&id, &recorded, &evType, &outcome, &actorID, &actorName, &actorRole, &projID, &objType, &objID,
			&objName, &objPath, &target, &source, &display, &pcode, &pname); err != nil {
			return nil, mapErr(store.MapError(err))
		}
		if len(page.Items) == size { // the probe row: there is a next page
			page.NextCursor = ptr(teamEncodeActivityCursor(lastTS, lastID))
			break
		}
		it := gen.ActivityItem{Id: gen.Uuid(id.Bytes), OccurredAt: recorded.UTC(), EventType: evType,
			Action: teamActivityAction(evType), Outcome: gen.Outcome(outcome), Channel: teamChannel(source)}
		switch {
		case display.Valid && display.String != "":
			it.Actor.DisplayName = display.String
		case actorName.Valid && actorName.String != "":
			it.Actor.DisplayName = actorName.String
		default:
			it.Actor.DisplayName = "Unknown"
		}
		if actorID.Valid {
			u := gen.Uuid(actorID.Bytes)
			it.Actor.UserId = &u
		}
		if actorRole.Valid && actorRole.String != "" {
			it.Actor.Role = ptr(actorRole.String)
		}
		if objType.Valid || objName.Valid || objID.Valid {
			o := struct {
				Id   *gen.Uuid `json:"id"`
				Name *string   `json:"name"`
				Type *string   `json:"type"`
			}{}
			if objID.Valid {
				u := gen.Uuid(objID.Bytes)
				o.Id = &u
			}
			if objName.Valid {
				o.Name = ptr(objName.String)
			}
			if objType.Valid {
				o.Type = ptr(objType.String)
			}
			it.Object = &o
		}
		if projID.Valid {
			ref := teamProjectRef(projID, pcode.String, pname.String)
			it.Project = &ref
		}
		if objPath.Valid && objPath.String != "" {
			loc := objPath.String
			if objType.String == "file" {
				loc = path.Dir(loc)
			}
			it.Location = &loc
		}
		if target.Valid && target.String != "" {
			it.Summary = ptr("to " + target.String)
		}
		page.Items = append(page.Items, it)
		lastTS, lastID = recorded, id
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(store.MapError(err))
	}
	return gen.ListActivity200JSONResponse(page), nil
}
