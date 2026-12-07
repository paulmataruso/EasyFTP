// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ------------------------------------------------------------------ helpers

// grantsRequireAny records the decision and allows the caller when it holds at
// least one of caps ("capability A or capability B" in x-authz).
func (c *core) grantsRequireAny(ctx context.Context, caps ...authz.Capability) (authz.Subject, error) {
	markDecided(ctx)
	if _, ok := authn.UserFromContext(ctx); !ok {
		return authz.Subject{}, errUnauthenticated()
	}
	subj, err := c.subject(ctx)
	if err != nil {
		return authz.Subject{}, err
	}
	for _, cp := range caps {
		if authz.Can(subj, cp) {
			return subj, nil
		}
	}
	return authz.Subject{}, c.authz.deny(ctx, "capability:"+string(caps[0]))
}

func grantsPG(u gen.Uuid) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }

func grantsTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func grantsTS(t pgtype.Timestamptz) time.Time { return t.Time.UTC() }

// grantsProject loads a visible project (deleted projects do not exist for the API).
func grantsProject(ctx context.Context, q *sqlc.Queries, id gen.Uuid) (sqlc.AppProject, error) {
	p, err := q.GetProject(ctx, grantsPG(id))
	if err != nil {
		return p, err
	}
	if p.Status == "deleted" {
		return p, errNotFound()
	}
	return p, nil
}

// grantsAuditClient finds the client an audit event about this project is
// scoped to: the project's client, else the given fallback client ids.
func grantsAuditClient(p sqlc.AppProject, fallback ...pgtype.UUID) string {
	if p.PrimaryClientID.Valid {
		return ids.String(p.PrimaryClientID)
	}
	for _, f := range fallback {
		if f.Valid {
			return ids.String(f)
		}
	}
	return ""
}

func grantsNoClient() *ProblemError {
	return validation("project", "no_client", "the project has no client to scope the audit record to")
}

func grantsPermsOf(profile string, custom []string) []gen.Permission {
	out := []gen.Permission{}
	for _, n := range authz.ProfilePerms(authz.Profile(profile), custom).Names() {
		out = append(out, gen.Permission(n))
	}
	return out
}

func grantsUserRef(id pgtype.UUID, name, username string) *gen.UserRef {
	if !id.Valid || name == "" {
		return nil
	}
	r := &gen.UserRef{Id: gen.Uuid(id.Bytes), DisplayName: name}
	if username != "" {
		r.Username = &username
	}
	return r
}

// validatePermissions parses a custom permission list; "share" is derived, so it is dropped.
func grantsParseCustom(field string, in []gen.Permission) ([]string, error) {
	if len(in) == 0 {
		return nil, validation(field, "required", "a custom profile needs at least one permission")
	}
	var set authz.PermSet
	for _, p := range in {
		b, ok := authz.ParsePerm(string(p))
		if !ok {
			return nil, validation(field, "invalid", "unknown permission "+string(p))
		}
		set |= b
	}
	set &^= authz.PermShare
	if set.Empty() {
		return nil, validation(field, "required", "a custom profile needs at least one file permission")
	}
	return set.Names(), nil
}

func grantsValue(profile string, perms []string, canShare bool, exp pgtype.Timestamptz, pt string, pid pgtype.UUID) map[string]any {
	m := map[string]any{"profile": profile, "can_share": canShare, "principal_type": pt, "principal_id": ids.String(pid)}
	if len(perms) > 0 {
		m["permissions"] = perms
	}
	if exp.Valid {
		m["expires_at"] = exp.Time.UTC().Format(time.RFC3339)
	}
	return m
}

// ------------------------------------------------------------ grant mapping

type grantsRow struct {
	g                                                       sqlc.AppProjectGrant
	holderName, holderClient, createdByName, createdByLogin string
}

func (c *core) grantsToAPI(ctx context.Context, q *sqlc.Queries, r grantsRow) (gen.ProjectGrant, error) {
	g := r.g
	out := gen.ProjectGrant{
		CanShare: g.CanShare, CreatedAt: grantsTS(g.CreatedAt), CreatedBy: grantsUserRef(g.CreatedBy, r.createdByName, r.createdByLogin),
		ExpiresAt: grantsTime(g.ExpiresAt), Id: gen.Uuid(g.ID.Bytes), Profile: gen.Profile(g.Profile),
		ProjectId: gen.Uuid(g.ProjectID.Bytes), RevokedAt: grantsTime(g.RevokedAt),
		Holder: gen.GrantHolder{Name: r.holderName, PrincipalId: gen.Uuid(g.PrincipalID.Bytes), PrincipalType: gen.GrantHolderPrincipalType(g.PrincipalType)},
	}
	if r.holderClient != "" {
		out.Holder.ClientName = &r.holderClient
	}
	perms := grantsPermsOf(g.Profile, g.Permissions)
	out.Permissions = &perms
	if g.PrincipalType == "client" && !g.RevokedAt.Valid {
		n, err := q.CountGrantAffectedUsers(ctx, g.ID)
		if err != nil {
			return out, err
		}
		v := int(n)
		out.AffectedUsers = &v
	}
	return out, nil
}

func grantsFromGet(r sqlc.GrantsAPIGetGrantRow) grantsRow {
	return grantsRow{g: sqlc.AppProjectGrant{ID: r.ID, ProjectID: r.ProjectID, PrincipalType: r.PrincipalType, PrincipalID: r.PrincipalID,
		Profile: r.Profile, Permissions: r.Permissions, CanShare: r.CanShare, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt,
		CreatedBy: r.CreatedBy, RevokedAt: r.RevokedAt, RevokedBy: r.RevokedBy},
		holderName: r.HolderName, holderClient: r.HolderClientName, createdByName: r.CreatedByName, createdByLogin: r.CreatedByUsername}
}

func grantsFromList(r sqlc.GrantsAPIListGrantsRow) grantsRow {
	return grantsFromGet(sqlc.GrantsAPIGetGrantRow(r))
}

// --------------------------------------------------------------- list grants

// ListProjectGrants implements GET /admin/projects/{project_id}/grants.
func (s *Server) ListProjectGrants(ctx context.Context, req gen.ListProjectGrantsRequestObject) (gen.ListProjectGrantsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.grantsRequireAny(ctx, authz.CapProjectsGrantsManage, authz.CapProjectsViewAll); err != nil {
		return nil, err
	}
	if _, err := grantsProject(ctx, s.q, req.ProjectId); err != nil {
		return nil, mapErr(err)
	}
	rows, err := s.q.GrantsAPIListGrants(ctx, grantsPG(req.ProjectId))
	if err != nil {
		return nil, mapErr(err)
	}
	items := make([]gen.ProjectGrant, 0, len(rows))
	for _, r := range rows {
		g, err := s.grantsToAPI(ctx, s.q, grantsFromList(r))
		if err != nil {
			return nil, mapErr(err)
		}
		items = append(items, g)
	}
	return gen.ListProjectGrants200JSONResponse{Items: items}, nil
}

// -------------------------------------------------------------- create grant

// CreateProjectGrant implements POST /admin/projects/{project_id}/grants.
func (s *Server) CreateProjectGrant(ctx context.Context, req gen.CreateProjectGrantRequestObject) (gen.CreateProjectGrantResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, validation("body", "required", "request body required")
	}
	profile := authz.Profile(b.Profile)
	if !authz.ValidProfile(profile) {
		return nil, validation("profile", "invalid", "unknown profile")
	}
	var custom []string
	switch {
	case profile == authz.ProfileCustom:
		var perr error
		if custom, perr = grantsParseCustom("permissions", grantsDeref(b.Permissions)); perr != nil {
			return nil, perr
		}
	case b.Permissions != nil && len(*b.Permissions) > 0:
		return nil, validation("permissions", "not_allowed", "permissions are only for the custom profile")
	}
	var exp pgtype.Timestamptz
	if b.ExpiresAt != nil {
		if !b.ExpiresAt.After(s.now()) {
			return nil, validation("expires_at", "in_past", "the expiry must be in the future")
		}
		exp = pgtype.Timestamptz{Time: b.ExpiresAt.UTC(), Valid: true}
	}
	canShare := b.CanShare == nil || *b.CanShare
	creator, err := ids.Parse(subj.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	pt, principal := string(b.PrincipalType), grantsPG(b.PrincipalId)
	if pt != "client" && pt != "user" {
		return nil, validation("principal_type", "invalid", "principal_type must be client or user")
	}

	var out gen.ProjectGrant
	var userID string
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		var holder string
		var fallback pgtype.UUID
		switch pt {
		case "client":
			cl, err := q.GetClient(ctx, principal)
			if errors.Is(err, store.ErrNotFound) {
				return validation("principal_id", "not_found", "no such client")
			} else if err != nil {
				return err
			}
			if cl.Status == "archived" {
				return validation("principal_id", "client_archived", "the client is archived")
			}
			holder, fallback = cl.Name, cl.ID
		case "user":
			u, err := q.GetUser(ctx, principal)
			if errors.Is(err, store.ErrNotFound) {
				return validation("principal_id", "not_found", "no such user")
			} else if err != nil {
				return err
			}
			switch {
			case u.Kind == "client":
				return validation("principal_id", "client_user", "client users get access through their client's grant and member access")
			case u.Kind == "admin":
				return validation("principal_id", "admin", "the portal admin already has access to every project")
			case u.Status == "deactivated":
				return validation("principal_id", "deactivated", "the user is deactivated")
			}
			holder, fallback, userID = u.DisplayName, u.ClientID, ids.String(u.ID)
		}
		clientID := grantsAuditClient(proj, fallback)
		if clientID == "" {
			return grantsNoClient()
		}
		g, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: proj.ID, PrincipalType: pt,
			PrincipalID: principal, Profile: string(profile), Permissions: custom, CanShare: canShare, ExpiresAt: exp, CreatedBy: creator})
		if err != nil {
			return err
		}
		row, err := q.GrantsAPIGetGrant(ctx, sqlc.GrantsAPIGetGrantParams{ID: g.ID, ProjectID: proj.ID})
		if err != nil {
			return err
		}
		if out, err = s.grantsToAPI(ctx, q, grantsFromGet(row)); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.grant.added", audit.OutcomeSuccess,
			auditlog.Project(ids.String(proj.ID)), auditlog.Client(clientID), auditlog.Object("grant", ids.String(g.ID), holder),
			auditlog.NewValue(grantsValue(g.Profile, g.Permissions, g.CanShare, g.ExpiresAt, pt, principal))))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	if userID != "" {
		s.prop.UserChanged(userID)
	}
	return gen.CreateProjectGrant201JSONResponse(out), nil
}

func grantsDeref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}

// -------------------------------------------------------------- update grant

// UpdateProjectGrant implements PATCH /admin/projects/{project_id}/grants/{grant_id}.
func (s *Server) UpdateProjectGrant(ctx context.Context, req gen.UpdateProjectGrantRequestObject) (gen.UpdateProjectGrantResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, validation("body", "required", "request body required")
	}
	if b.Profile != nil && !authz.ValidProfile(authz.Profile(*b.Profile)) {
		return nil, validation("profile", "invalid", "unknown profile")
	}
	var exp pgtype.Timestamptz
	if b.ExpiresAt.Value != nil {
		if !b.ExpiresAt.Value.After(s.now()) {
			return nil, validation("expires_at", "in_past", "the expiry must be in the future")
		}
		exp = pgtype.Timestamptz{Time: b.ExpiresAt.Value.UTC(), Valid: true}
	}

	var out gen.ProjectGrant
	var userID string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		cur, err := q.GrantsAPIGetGrant(ctx, sqlc.GrantsAPIGetGrantParams{ID: grantsPG(req.GrantId), ProjectID: proj.ID})
		if err != nil {
			return err
		}
		if cur.RevokedAt.Valid {
			return errNotFound()
		}
		profile := cur.Profile
		if b.Profile != nil {
			profile = string(*b.Profile)
		}
		var perms []string
		switch {
		case profile == string(authz.ProfileCustom):
			in := grantsDeref(b.Permissions)
			if b.Permissions == nil {
				for _, n := range cur.Permissions {
					in = append(in, gen.Permission(n))
				}
			}
			if perms, err = grantsParseCustom("permissions", in); err != nil {
				return err
			}
		case b.Permissions != nil && len(*b.Permissions) > 0:
			return validation("permissions", "not_allowed", "permissions are only for the custom profile")
		}
		var fallback pgtype.UUID
		if cur.PrincipalType == "client" {
			fallback = cur.PrincipalID
		} else if u, uerr := q.GetUser(ctx, cur.PrincipalID); uerr == nil {
			fallback = u.ClientID
			userID = ids.String(u.ID)
		}
		clientID := grantsAuditClient(proj, fallback)
		if clientID == "" {
			return grantsNoClient()
		}
		par := sqlc.UpdateProjectGrantParams{ID: cur.ID, ProjectID: proj.ID, Profile: pgtype.Text{String: profile, Valid: true},
			SetPermissions: true, Permissions: perms, SetExpiresAt: b.ExpiresAt.Set, ExpiresAt: exp}
		if b.CanShare != nil {
			par.CanShare = pgtype.Bool{Bool: *b.CanShare, Valid: true}
		}
		g, err := q.UpdateProjectGrant(ctx, par)
		if err != nil {
			return err
		}
		row, err := q.GrantsAPIGetGrant(ctx, sqlc.GrantsAPIGetGrantParams{ID: g.ID, ProjectID: proj.ID})
		if err != nil {
			return err
		}
		if out, err = s.grantsToAPI(ctx, q, grantsFromGet(row)); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.grant.changed", audit.OutcomeSuccess,
			auditlog.Project(ids.String(proj.ID)), auditlog.Client(clientID), auditlog.Object("grant", ids.String(g.ID), cur.HolderName),
			auditlog.Previous(grantsValue(cur.Profile, cur.Permissions, cur.CanShare, cur.ExpiresAt, cur.PrincipalType, cur.PrincipalID)),
			auditlog.NewValue(grantsValue(g.Profile, g.Permissions, g.CanShare, g.ExpiresAt, g.PrincipalType, g.PrincipalID))))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	if userID != "" {
		s.prop.UserChanged(userID)
	}
	return gen.UpdateProjectGrant200JSONResponse(out), nil
}

// -------------------------------------------------------------- revoke grant

// RevokeProjectGrant implements DELETE /admin/projects/{project_id}/grants/{grant_id}.
func (s *Server) RevokeProjectGrant(ctx context.Context, req gen.RevokeProjectGrantRequestObject) (gen.RevokeProjectGrantResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	actor, err := ids.Parse(subj.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	var userID string
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		cur, err := q.GrantsAPIGetGrant(ctx, sqlc.GrantsAPIGetGrantParams{ID: grantsPG(req.GrantId), ProjectID: proj.ID})
		if err != nil {
			return err
		}
		var fallback pgtype.UUID
		if cur.PrincipalType == "client" {
			fallback = cur.PrincipalID
		} else if u, uerr := q.GetUser(ctx, cur.PrincipalID); uerr == nil {
			fallback = u.ClientID
			userID = ids.String(u.ID)
		}
		clientID := grantsAuditClient(proj, fallback)
		if clientID == "" {
			return grantsNoClient()
		}
		if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: cur.ID, ProjectID: proj.ID, RevokedBy: actor}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.grant.revoked", audit.OutcomeSuccess,
			auditlog.Project(ids.String(proj.ID)), auditlog.Client(clientID), auditlog.Object("grant", ids.String(cur.ID), cur.HolderName),
			auditlog.Previous(grantsValue(cur.Profile, cur.Permissions, cur.CanShare, cur.ExpiresAt, cur.PrincipalType, cur.PrincipalID))))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	if userID != "" {
		s.prop.UserChanged(userID)
	}
	return gen.RevokeProjectGrant204Response{}, nil
}

// --------------------------------------------------------------- folder rules

func grantsRuleToAPI(r sqlc.GrantsAPIGetFolderRuleRow) gen.FolderRule {
	allowed := make([]gen.Permission, 0, len(r.Allowed))
	for _, a := range r.Allowed {
		allowed = append(allowed, gen.Permission(a))
	}
	out := gen.FolderRule{
		Allowed: allowed, Audience: gen.FolderRuleAudience(r.Audience), CreatedAt: grantsTS(r.CreatedAt),
		CreatedBy: grantsUserRef(r.CreatedBy, r.CreatedByName, r.CreatedByUsername), Effect: grantsEffect(r.Allowed),
		Id: gen.Uuid(r.ID.Bytes), Path: r.Path, ProjectId: gen.Uuid(r.ProjectID.Bytes),
	}
	if r.Audience == "principal" && r.PrincipalID.Valid {
		h := &gen.GrantHolder{Name: r.PrincipalName, PrincipalId: gen.Uuid(r.PrincipalID.Bytes), PrincipalType: gen.GrantHolderPrincipalType(r.PrincipalType.String)}
		if r.PrincipalClientName != "" {
			n := r.PrincipalClientName
			h.ClientName = &n
		}
		out.Principal = h
	}
	return out
}

func grantsEffect(allowed []string) gen.FolderRuleEffect {
	set, _ := authz.ParsePerms(allowed)
	switch {
	case set.Empty():
		return gen.FolderRuleEffectHidden
	case set == authz.PermList|authz.PermDownload:
		return gen.FolderRuleEffectReadOnly
	}
	return gen.FolderRuleEffectCustom
}

// ListFolderRules implements GET /admin/projects/{project_id}/folder-rules.
func (s *Server) ListFolderRules(ctx context.Context, req gen.ListFolderRulesRequestObject) (gen.ListFolderRulesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.grantsRequireAny(ctx, authz.CapProjectsGrantsManage, authz.CapProjectsViewAll); err != nil {
		return nil, err
	}
	if _, err := grantsProject(ctx, s.q, req.ProjectId); err != nil {
		return nil, mapErr(err)
	}
	rows, err := s.q.GrantsAPIListFolderRules(ctx, grantsPG(req.ProjectId))
	if err != nil {
		return nil, mapErr(err)
	}
	items := make([]gen.FolderRule, 0, len(rows))
	for _, r := range rows {
		items = append(items, grantsRuleToAPI(sqlc.GrantsAPIGetFolderRuleRow(r)))
	}
	return gen.ListFolderRules200JSONResponse{Items: items}, nil
}

// grantsRuleInput is a validated FolderRuleWrite.
type grantsRuleInput struct {
	path, audience string
	ptype          pgtype.Text
	pid            pgtype.UUID
	allowed        []string
}

func grantsValidateRule(w *gen.FolderRuleWrite) (grantsRuleInput, error) {
	var in grantsRuleInput
	if w == nil {
		return in, validation("body", "required", "request body required")
	}
	path, err := authz.NormalizePath(w.Path)
	if err != nil {
		return in, validation("path", "invalid", "the path is not valid")
	}
	in.path = path
	switch aud := authz.Audience(w.Audience); aud {
	case authz.AudienceClients, authz.AudienceNonAdmins, authz.AudienceClientMembers:
		if w.PrincipalId != nil || w.PrincipalType != nil {
			return in, validation("principal_id", "not_allowed", "principal fields are only for the principal audience")
		}
		in.audience = string(aud)
	case authz.AudiencePrincipal:
		if w.PrincipalId == nil || w.PrincipalType == nil {
			return in, validation("principal_id", "required", "the principal audience needs principal_type and principal_id")
		}
		if *w.PrincipalType != gen.FolderRuleWritePrincipalTypeClient && *w.PrincipalType != gen.FolderRuleWritePrincipalTypeUser {
			return in, validation("principal_type", "invalid", "principal_type must be client or user")
		}
		in.audience = string(aud)
		in.ptype = pgtype.Text{String: string(*w.PrincipalType), Valid: true}
		in.pid = grantsPG(*w.PrincipalId)
	default:
		return in, validation("audience", "invalid", "unknown audience")
	}
	var set authz.PermSet
	for _, p := range w.Allowed {
		b, ok := authz.ParsePerm(string(p))
		if !ok {
			return in, validation("allowed", "invalid", "unknown permission "+string(p))
		}
		set |= b
	}
	in.allowed = set.Names()
	if in.allowed == nil {
		in.allowed = []string{}
	}
	return in, nil
}

// grantsRulePrincipal checks that a principal audience points at a real principal and
// returns the fallback client for the audit scope.
func grantsRulePrincipal(ctx context.Context, q *sqlc.Queries, in grantsRuleInput) (pgtype.UUID, error) {
	if in.audience != "principal" {
		return pgtype.UUID{}, nil
	}
	if in.ptype.String == "client" {
		if _, err := q.GetClient(ctx, in.pid); errors.Is(err, store.ErrNotFound) {
			return pgtype.UUID{}, validation("principal_id", "not_found", "no such client")
		} else if err != nil {
			return pgtype.UUID{}, err
		}
		return in.pid, nil
	}
	u, err := q.GetUser(ctx, in.pid)
	if errors.Is(err, store.ErrNotFound) {
		return pgtype.UUID{}, validation("principal_id", "not_found", "no such user")
	} else if err != nil {
		return pgtype.UUID{}, err
	}
	return u.ClientID, nil
}

func grantsRuleValue(path, audience string, ptype pgtype.Text, pid pgtype.UUID, allowed []string) map[string]any {
	m := map[string]any{"path": path, "audience": audience, "allowed": allowed}
	if ptype.Valid {
		m["principal_type"] = ptype.String
		m["principal_id"] = ids.String(pid)
	}
	return m
}

// grantsRuleDuplicate reports an existing rule with the same path (case-insensitive),
// audience and principal, other than skip.
func grantsRuleDuplicate(ctx context.Context, q *sqlc.Queries, project pgtype.UUID, in grantsRuleInput, skip pgtype.UUID) (bool, error) {
	rules, err := q.ListFolderRules(ctx, project)
	if err != nil {
		return false, err
	}
	for _, r := range rules {
		if r.ID == skip {
			continue
		}
		if strings.EqualFold(r.Path, in.path) && r.Audience == in.audience && r.PrincipalType == in.ptype && r.PrincipalID == in.pid {
			return true, nil
		}
	}
	return false, nil
}

func grantsRuleConflict() *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: "rule_exists"}
}

func (s *Server) grantsRuleAudit(ctx context.Context, tx pgx.Tx, proj sqlc.AppProject, fallback pgtype.UUID, path, ruleID string, prev, next map[string]any) error {
	clientID := grantsAuditClient(proj, fallback)
	if clientID == "" {
		return grantsNoClient()
	}
	opts := []auditlog.Option{auditlog.Project(ids.String(proj.ID)), auditlog.Client(clientID), auditlog.Object("folder_rule", ruleID, path)}
	if prev != nil {
		opts = append(opts, auditlog.Previous(prev))
	}
	if next != nil {
		opts = append(opts, auditlog.NewValue(next))
	}
	ev := auditlog.New(ctx, "folder.permissions.changed", audit.OutcomeSuccess, opts...)
	ev.ObjectPath = path
	return s.writeAudit(ctx, tx, ev)
}

// CreateFolderRule implements POST /admin/projects/{project_id}/folder-rules.
func (s *Server) CreateFolderRule(ctx context.Context, req gen.CreateFolderRuleRequestObject) (gen.CreateFolderRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage)
	if err != nil {
		return nil, err
	}
	in, err := grantsValidateRule(req.Body)
	if err != nil {
		return nil, err
	}
	creator, err := ids.Parse(subj.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	var out gen.FolderRule
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		fb, err := grantsRulePrincipal(ctx, q, in)
		if err != nil {
			return err
		}
		if dup, err := grantsRuleDuplicate(ctx, q, proj.ID, in, pgtype.UUID{}); err != nil {
			return err
		} else if dup {
			return grantsRuleConflict()
		}
		r, err := q.CreateFolderRule(ctx, sqlc.CreateFolderRuleParams{ID: ids.NewUUID(), ProjectID: proj.ID, Path: in.path, Audience: in.audience,
			PrincipalType: in.ptype, PrincipalID: in.pid, Allowed: in.allowed, CreatedBy: creator})
		if err != nil {
			return err
		}
		row, err := q.GrantsAPIGetFolderRule(ctx, sqlc.GrantsAPIGetFolderRuleParams{ID: r.ID, ProjectID: proj.ID})
		if err != nil {
			return err
		}
		out = grantsRuleToAPI(row)
		return s.grantsRuleAudit(ctx, tx, proj, fb, r.Path, ids.String(r.ID), nil, grantsRuleValue(r.Path, r.Audience, r.PrincipalType, r.PrincipalID, r.Allowed))
	})
	if err != nil {
		return nil, s.grantsRuleErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	return gen.CreateFolderRule201JSONResponse(out), nil
}

func (s *Server) grantsRuleErr(err error) error {
	if errors.Is(err, store.ErrFolderRuleExists) {
		return grantsRuleConflict()
	}
	return mapErr(err)
}

// UpdateFolderRule implements PUT /admin/projects/{project_id}/folder-rules/{rule_id}.
func (s *Server) UpdateFolderRule(ctx context.Context, req gen.UpdateFolderRuleRequestObject) (gen.UpdateFolderRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage); err != nil {
		return nil, err
	}
	in, err := grantsValidateRule(req.Body)
	if err != nil {
		return nil, err
	}
	var out gen.FolderRule
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		cur, err := q.GetFolderRule(ctx, sqlc.GetFolderRuleParams{ID: grantsPG(req.RuleId), ProjectID: proj.ID})
		if err != nil {
			return err
		}
		fb, err := grantsRulePrincipal(ctx, q, in)
		if err != nil {
			return err
		}
		if dup, err := grantsRuleDuplicate(ctx, q, proj.ID, in, cur.ID); err != nil {
			return err
		} else if dup {
			return grantsRuleConflict()
		}
		r, err := q.UpdateFolderRule(ctx, sqlc.UpdateFolderRuleParams{ID: cur.ID, ProjectID: proj.ID, Path: in.path, Audience: in.audience,
			PrincipalType: in.ptype, PrincipalID: in.pid, Allowed: in.allowed})
		if err != nil {
			return err
		}
		row, err := q.GrantsAPIGetFolderRule(ctx, sqlc.GrantsAPIGetFolderRuleParams{ID: r.ID, ProjectID: proj.ID})
		if err != nil {
			return err
		}
		out = grantsRuleToAPI(row)
		return s.grantsRuleAudit(ctx, tx, proj, fb, r.Path, ids.String(r.ID),
			grantsRuleValue(cur.Path, cur.Audience, cur.PrincipalType, cur.PrincipalID, cur.Allowed),
			grantsRuleValue(r.Path, r.Audience, r.PrincipalType, r.PrincipalID, r.Allowed))
	})
	if err != nil {
		return nil, s.grantsRuleErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	return gen.UpdateFolderRule200JSONResponse(out), nil
}

// DeleteFolderRule implements DELETE /admin/projects/{project_id}/folder-rules/{rule_id}.
func (s *Server) DeleteFolderRule(ctx context.Context, req gen.DeleteFolderRuleRequestObject) (gen.DeleteFolderRuleResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsGrantsManage); err != nil {
		return nil, err
	}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		proj, err := grantsProject(ctx, q, req.ProjectId)
		if err != nil {
			return err
		}
		cur, err := q.GetFolderRule(ctx, sqlc.GetFolderRuleParams{ID: grantsPG(req.RuleId), ProjectID: proj.ID})
		if err != nil {
			return err
		}
		var fb pgtype.UUID
		if cur.PrincipalType.String == "client" {
			fb = cur.PrincipalID
		} else if cur.PrincipalType.String == "user" {
			if u, uerr := q.GetUser(ctx, cur.PrincipalID); uerr == nil {
				fb = u.ClientID
			}
		}
		if n, err := q.DeleteFolderRule(ctx, sqlc.DeleteFolderRuleParams{ID: cur.ID, ProjectID: proj.ID}); err != nil {
			return err
		} else if n == 0 {
			return errNotFound()
		}
		return s.grantsRuleAudit(ctx, tx, proj, fb, cur.Path, ids.String(cur.ID),
			grantsRuleValue(cur.Path, cur.Audience, cur.PrincipalType, cur.PrincipalID, cur.Allowed), nil)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(ids.String(grantsPG(req.ProjectId)))
	return gen.DeleteFolderRule204Response{}, nil
}

// ------------------------------------------------------------ effective access

var grantsAllPerms = []gen.Permission{gen.PermissionList, gen.PermissionDownload, gen.PermissionUpload, gen.PermissionOverwrite,
	gen.PermissionCreateDirs, gen.PermissionRename, gen.PermissionDelete, gen.PermissionCopy, gen.PermissionShare}

// GetEffectiveAccess implements GET /admin/projects/{project_id}/effective-access.
func (s *Server) GetEffectiveAccess(ctx context.Context, req gen.GetEffectiveAccessRequestObject) (gen.GetEffectiveAccessResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.grantsRequireAny(ctx, authz.CapProjectsGrantsManage, authz.CapProjectsViewAll); err != nil {
		return nil, err
	}
	if req.Params.UserId == nil {
		return nil, validation("user_id", "required", "user_id is required")
	}
	path := "/"
	if req.Params.Path != nil && *req.Params.Path != "" {
		path = *req.Params.Path
	}
	np, err := authz.NormalizePath(path)
	if err != nil {
		return nil, validation("path", "invalid", "the path is not valid")
	}
	proj, err := grantsProject(ctx, s.q, req.ProjectId)
	if err != nil {
		return nil, mapErr(err)
	}
	u, err := s.q.GetUser(ctx, grantsPG(*req.Params.UserId))
	if err != nil {
		return nil, mapErr(err)
	}
	pid := ids.String(proj.ID)
	d, err := s.authz.a.Effective(ctx, ids.String(u.ID), pid, np, s.now())
	if err != nil {
		return nil, mapErr(err)
	}
	rules, err := s.q.ListFolderRules(ctx, proj.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetEffectiveAccess200JSONResponse(grantsBuildEffective(proj, u, d, rules)), nil
}

type grantsResult = struct {
	Allowed    bool           `json:"allowed"`
	Permission gen.Permission `json:"permission"`
	Reason     string         `json:"reason"`
	ReasonCode *string        `json:"reason_code,omitempty"`
}

type grantsSource = struct {
	Description string                         `json:"description"`
	RefId       *openapi_types.UUID            `json:"ref_id"`
	Type        gen.EffectiveAccessSourcesType `json:"type"`
}

func grantsUUIDPtr(s string) *openapi_types.UUID {
	if s == "" {
		return nil
	}
	u := openapi_types.UUID(mustUUID(s))
	return &u
}

// grantsRuleMatchesUser mirrors authz's audience matching, for the hidden-path list.
func grantsRuleMatchesUser(r sqlc.AppFolderRule, u sqlc.AppUser) bool {
	switch authz.Audience(r.Audience) {
	case authz.AudienceClients:
		return u.Kind == "client"
	case authz.AudienceNonAdmins:
		return u.Kind != "admin"
	case authz.AudienceClientMembers:
		return u.Kind == "client" && u.ClientRole.String != "master"
	case authz.AudiencePrincipal:
		switch r.PrincipalType.String {
		case "user":
			return r.PrincipalID == u.ID
		case "client":
			return u.Kind == "client" && r.PrincipalID == u.ClientID
		}
	}
	return false
}

// grantsReasonText phrases a decision step for the "Check access" screen.
func grantsReasonText(r authz.Reason) string {
	switch r.Code {
	case authz.ReasonInvalidPath:
		return "The path is not valid."
	case authz.ReasonNoSuchProject, authz.ReasonProjectDeleted:
		return "The project does not exist."
	case authz.ReasonUserInactive:
		return "The account is not active."
	case authz.ReasonClientInactive:
		return "The client is suspended or archived."
	case authz.ReasonArchivedHidden:
		return "The project is archived and hidden."
	case authz.ReasonNoGrant:
		return "No active grant gives access to this project."
	case authz.ReasonRoleInvalid:
		return "The client role is invalid."
	case authz.ReasonAccessAll:
		return "Has access to every project (files.access_all)."
	case authz.ReasonClientGrant:
		return "The client's grant (" + string(r.Profile) + ") sets the ceiling."
	case authz.ReasonDirectGrant:
		return "A direct grant (" + string(r.Profile) + ") adds access."
	case authz.ReasonGrantExpired:
		return "A grant has expired."
	case authz.ReasonGrantRevoked:
		return "A grant was revoked."
	case authz.ReasonMemberAllProjects:
		return "The member has access to all of the client's projects."
	case authz.ReasonMemberSelected:
		return "The member's own access (" + string(r.Profile) + ") narrows the client's grant."
	case authz.ReasonMemberNotSelected:
		return "The member has not been given this project."
	case authz.ReasonFolderRule:
		return "A folder rule on " + r.RulePath + " removes permissions."
	case authz.ReasonArchivedReadOnly:
		return "The project is archived, so it is read-only."
	case authz.ReasonShareGlobalOff:
		return "Sharing is switched off for the whole system."
	case authz.ReasonShareProjectOff:
		return "Sharing is switched off for this project."
	case authz.ReasonShareWithheld:
		return "Sharing is withheld on the grant."
	case authz.ReasonShareNeedsDownload:
		return "Sharing needs the download permission."
	}
	return string(r.Code)
}

func grantsBuildEffective(proj sqlc.AppProject, u sqlc.AppUser, d authz.Decision, rules []sqlc.AppFolderRule) gen.EffectiveAccess {
	out := gen.EffectiveAccess{Path: d.Path, ProjectId: gen.Uuid(proj.ID.Bytes), Permissions: []gen.Permission{},
		Results: []grantsResult{}, Sources: []grantsSource{},
		User: gen.UserRef{Id: gen.Uuid(u.ID.Bytes), DisplayName: u.DisplayName, Username: &u.Username}}
	for _, n := range d.Permissions.Names() {
		out.Permissions = append(out.Permissions, gen.Permission(n))
	}
	// Sources and the profile.
	for _, r := range d.Reasons {
		var typ gen.EffectiveAccessSourcesType
		ref := r.GrantID
		switch r.Code {
		case authz.ReasonAccessAll:
			typ = gen.EffectiveAccessSourcesTypeFilesAccessAll
		case authz.ReasonClientGrant:
			typ = gen.EffectiveAccessSourcesTypeClientGrant
		case authz.ReasonDirectGrant:
			typ = gen.EffectiveAccessSourcesTypeDirectGrant
		case authz.ReasonMemberAllProjects, authz.ReasonMemberSelected, authz.ReasonMemberNotSelected:
			typ = gen.EffectiveAccessSourcesTypeMemberAccess
		case authz.ReasonFolderRule:
			typ, ref = gen.EffectiveAccessSourcesTypeFolderRule, r.RuleID
		case authz.ReasonUserInactive, authz.ReasonClientInactive:
			typ = gen.EffectiveAccessSourcesTypeUserStatus
		case authz.ReasonProjectDeleted, authz.ReasonArchivedHidden, authz.ReasonArchivedReadOnly, authz.ReasonNoSuchProject:
			typ = gen.EffectiveAccessSourcesTypeProjectStatus
		default:
			continue
		}
		out.Sources = append(out.Sources, grantsSource{Description: grantsReasonText(r), RefId: grantsUUIDPtr(ref), Type: typ})
		if out.Profile == nil && r.Profile != "" && (r.Code == authz.ReasonClientGrant || r.Code == authz.ReasonDirectGrant) {
			out.Profile = ptr(gen.Profile(r.Profile))
		}
	}
	// One row per permission with the reason it is, or is not, allowed.
	for _, p := range grantsAllPerms {
		bit, _ := authz.ParsePerm(string(p))
		res := grantsResult{Permission: p, Allowed: d.Permissions.Has(bit)}
		if res.Allowed {
			res.Reason = "Allowed."
			for _, r := range d.Reasons {
				if r.Code == authz.ReasonAccessAll || ((r.Code == authz.ReasonClientGrant || r.Code == authz.ReasonDirectGrant) && r.Permissions.Has(bit)) {
					res.Reason, res.ReasonCode = grantsReasonText(r), ptr(string(r.Code))
					break
				}
			}
		} else {
			res.Reason = "No active grant gives this permission."
			res.ReasonCode = ptr(string(authz.ReasonNoGrant))
			// The last step that removed it wins; otherwise the first denial.
			found := false
			for _, r := range d.Reasons {
				if r.Removed.Has(bit) {
					res.Reason, res.ReasonCode, found = grantsReasonText(r), ptr(string(r.Code)), true
				}
			}
			if !found && bit == authz.PermShare {
				for _, c := range []authz.ReasonCode{authz.ReasonShareGlobalOff, authz.ReasonShareProjectOff, authz.ReasonShareWithheld, authz.ReasonShareNeedsDownload} {
					for _, r := range d.Reasons {
						if r.Code == c {
							res.Reason, res.ReasonCode, found = grantsReasonText(r), ptr(string(c)), true
						}
					}
					if found {
						break
					}
				}
			}
			if !found && d.Permissions.Empty() {
				for _, r := range d.Reasons {
					if r.Permissions.Empty() && r.Code != authz.ReasonClientGrant && r.Code != authz.ReasonDirectGrant {
						res.Reason, res.ReasonCode = grantsReasonText(r), ptr(string(r.Code))
						break
					}
				}
			}
		}
		out.Results = append(out.Results, res)
	}
	// Folder rules that hide something from this person.
	hidden := []string{}
	for _, r := range rules {
		if len(r.Allowed) == 0 && grantsRuleMatchesUser(r, u) && !slices.Contains(hidden, r.Path) {
			hidden = append(hidden, r.Path)
		}
	}
	out.HiddenPaths = &hidden
	return out
}
