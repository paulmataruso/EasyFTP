// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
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
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ------------------------------------------------------------------ helpers
// (prefixed cp: shared by h_clients.go and h_projects.go)

var (
	cpCodeRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	cpUsernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)
	cpSlugRe     = regexp.MustCompile(`[^a-z0-9]+`)
)

func cpTS(t pgtype.Timestamptz) time.Time { return t.Time.UTC() }

func cpTSPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func cpText(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func cpProtocols(in []string) []gen.Protocol {
	out := make([]gen.Protocol, 0, len(in))
	for _, p := range in {
		out = append(out, gen.Protocol(p))
	}
	return out
}

// cpProtocolStrings validates and de-duplicates a protocol list.
func cpProtocolStrings(field string, in []gen.Protocol) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, p := range in {
		if !p.Valid() {
			return nil, validation(field, "invalid", "Unknown protocol")
		}
		if !seen[string(p)] {
			seen[string(p)] = true
			out = append(out, string(p))
		}
	}
	return out, nil
}

// cpOptText turns an optional string into a nullable text: nil leaves the value
// alone (set=false); a blank string clears it.
func cpOptText(v *string, max int, field string) (pgtype.Text, bool, error) {
	if v == nil {
		return pgtype.Text{}, false, nil
	}
	t := strings.TrimSpace(*v)
	if len(t) > max {
		return pgtype.Text{}, false, validation(field, "too_long", "Too long")
	}
	return pgtype.Text{String: t, Valid: t != ""}, true, nil
}

func cpSlug(name string) string {
	s := strings.Trim(cpSlugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		s = "client"
	}
	return s
}

func cpPageParams(cursor *string, limit *int) store.PageParams {
	pp := store.PageParams{}
	if cursor != nil {
		pp.Cursor = *cursor
	}
	if limit != nil {
		pp.Limit = *limit
	}
	return pp
}

func cpSearch(q *string) pgtype.Text {
	if q == nil {
		return pgtype.Text{}
	}
	return store.Like(strings.TrimSpace(*q))
}

func cpBadCursor() error { return validation("cursor", "invalid", "The cursor is not valid") }

// cpActorUUID is the acting user's id for created_by columns.
func cpActorUUID(p Principal) pgtype.UUID {
	u, err := ids.Parse(p.User.ID)
	if err != nil {
		return pgtype.UUID{}
	}
	return u
}

func cpConflict(code string) *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: code}
}

func cpEmailDomain(email string) string {
	if i := strings.LastIndexByte(email, '@'); i >= 0 {
		return email[i+1:]
	}
	return ""
}

// cpMasterInvite validates a MasterInvite and normalises email and username
// (username "" means: generate one). Without initial_password the email is
// required; with it, an email-less master needs an explicit username. A given
// initial_password is policy-checked and hashed (reported on
// field+".initial_password.password"); pw is nil on the invitation path.
func (s *Server) cpMasterInvite(ctx context.Context, field string, m gen.MasterInvite) (email, display, username string, pw *usersPassword, err error) {
	if m.Email != nil && strings.TrimSpace(*m.Email) != "" {
		raw := strings.TrimSpace(*m.Email)
		addr, perr := mail.ParseAddress(raw)
		if perr != nil || addr.Address != raw || len(addr.Address) > 254 {
			return "", "", "", nil, validation(field+".email", "invalid", "Enter a valid email address")
		}
		email = strings.ToLower(addr.Address)
	} else if m.InitialPassword == nil {
		return "", "", "", nil, validation(field+".email", "required", "Enter an email address")
	}
	display = strings.TrimSpace(m.DisplayName)
	if display == "" || len(display) > 200 {
		return "", "", "", nil, validation(field+".display_name", "invalid", "Enter a name up to 200 characters")
	}
	if m.Username != nil && strings.TrimSpace(*m.Username) != "" {
		username = authn.NormalizeUsername(*m.Username)
		if !cpUsernameRe.MatchString(username) {
			return "", "", "", nil, validation(field+".username", "invalid", "Use 3 to 64 letters, digits, dots, dashes or underscores")
		}
	} else if email == "" {
		return "", "", "", nil, validation(field+".username", "required", "Enter a username")
	}
	if m.InitialPassword != nil {
		pwUser := username
		if pwUser == "" {
			pwUser = cpEmailLocal(email)
		}
		if pw, err = s.usersPrepPassword(ctx, field+".initial_password.password", m.InitialPassword, pwUser, email); err != nil {
			return "", "", "", nil, err
		}
	}
	return email, display, username, pw, nil
}

func cpEmailLocal(email string) string {
	if i := strings.IndexByte(email, '@'); i >= 0 {
		return email[:i]
	}
	return email
}

// cpFreeUsername returns username, or a free name derived from the email.
func cpFreeUsername(ctx context.Context, q *sqlc.Queries, username, email string) (string, error) {
	if username != "" {
		return username, nil // a taken explicit name is a 409 from the unique index
	}
	local := email
	if i := strings.IndexByte(local, '@'); i >= 0 {
		local = local[:i]
	}
	base := strings.Trim(cpSlugRe.ReplaceAllString(strings.ToLower(local), "."), ".-_")
	if len(base) < 3 {
		base += "user"
	}
	if len(base) > 56 {
		base = base[:56]
	}
	cand := base
	for i := 2; i < 100; i++ {
		_, err := q.GetUserByUsername(ctx, cand)
		if errors.Is(err, store.ErrNotFound) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
		cand = base + "." + cpItoa(i)
	}
	return "", cpConflict("username_taken")
}

func cpItoa(i int) string { return strconv.Itoa(i) }

// cpInvitedMaster creates the master user for the client, all in tx. Without pw
// it is invited: the invitation token is issued and the email queued. With pw
// the master is active with that password and nothing is sent. It returns the
// new user id.
func (s *Server) cpInvitedMaster(ctx context.Context, tx pgx.Tx, p Principal, cid pgtype.UUID, clientName, email, display, username string, pw *usersPassword, protocols []string) (pgtype.UUID, string, error) {
	q := store.Queries(tx)
	uname, err := cpFreeUsername(ctx, q, username, email)
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	uid := ids.NewUUID()
	if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		ID: uid, Kind: "client", Username: uname, Email: usersOptText(email), DisplayName: display, Status: "invited",
		ClientID: cid, ClientRole: cpPGText("master"), AllowedProtocols: append([]string{}, protocols...), SecurityStamp: newStamp(),
		CreatedBy: cpActorUUID(p),
	}); err != nil {
		return pgtype.UUID{}, "", err
	}
	cids := ids.String(cid)
	uids := ids.String(uid)
	created := auditlog.New(ctx, "account.user.created", audit.OutcomeSuccess,
		append([]auditlog.Option{auditlog.Object("user", uids, uname), auditlog.Client(cids), auditlog.Meta("role", "master")}, usersOnboardingMeta(pw)...)...)
	if pw != nil {
		if _, err := usersActivateWithPassword(ctx, tx, uid, pw); err != nil {
			return pgtype.UUID{}, "", err
		}
		return uid, uname, s.writeAudit(ctx, tx, created)
	}
	raw, exp, err := s.txTokens(tx).Issue(ctx, uids, authn.PurposeInvite)
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	if err := s.outbox(ctx, tx, email, "invitation_client", s.teamMailData(display, raw, "/invite/", exp,
		map[string]any{"inviter": p.User.Username, "client": clientName, "username": uname})); err != nil {
		return pgtype.UUID{}, "", err
	}
	return uid, uname, s.writeAudit(ctx, tx, created,
		auditlog.New(ctx, "account.invitation.sent", audit.OutcomeSuccess,
			auditlog.Object("user", uids, uname), auditlog.Client(cids), auditlog.Meta("email_domain", cpEmailDomain(email))))
}

func cpPGText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

// ------------------------------------------------------------------ builders

func cpMaster(r sqlc.ListClientsAPIRow) *gen.UserSummary {
	if !r.MasterID.Valid {
		return nil
	}
	role := gen.ClientRole("master")
	u := &gen.UserSummary{
		Id: gen.Uuid(r.MasterID.Bytes), Kind: gen.UserKind("client"), Username: r.MasterUsername.String,
		Email: cpText(r.MasterEmail), DisplayName: r.MasterDisplayName.String, Status: gen.UserStatus(r.MasterStatus.String),
		Client: &gen.ClientRef{Id: gen.Uuid(r.ID.Bytes), Name: r.Name}, ClientRole: &role,
		AllowedProtocols: cpProtocols(r.MasterProtocols), CreatedAt: cpTS(r.MasterCreatedAt),
		LastLoginAt: cpTSPtr(r.MasterLastLoginAt),
	}
	return u
}

func cpClientSummary(r sqlc.ListClientsAPIRow) gen.ClientSummary {
	pending := r.MasterStatus.Valid && r.MasterStatus.String == "invited"
	return gen.ClientSummary{
		Id: gen.Uuid(r.ID.Bytes), Name: r.Name, Code: r.Code, Status: gen.ClientStatus(r.Status),
		Master: cpMaster(r), InvitationPending: &pending, PeopleCount: int(r.PeopleCount),
		ProjectCount: int(r.ProjectCount), StorageBytes: r.StorageBytes, CreatedAt: cpTS(r.CreatedAt),
	}
}

func cpClientDetail(r sqlc.ListClientsAPIRow) gen.ClientDetail {
	links, upl := r.SharingEnabled, r.UploadRequestsEnabled
	protos := cpProtocols(r.AllowedProtocols)
	upd := cpTS(r.UpdatedAt)
	pending := r.MasterStatus.Valid && r.MasterStatus.String == "invited"
	d := gen.ClientDetail{
		Id: gen.Uuid(r.ID.Bytes), Name: r.Name, Code: r.Code, Status: gen.ClientStatus(r.Status),
		Master: cpMaster(r), InvitationPending: &pending, PeopleCount: int(r.PeopleCount),
		ProjectCount: int(r.ProjectCount), StorageBytes: r.StorageBytes, CreatedAt: cpTS(r.CreatedAt),
		ContactName: cpText(r.ContactName), ContactEmail: cpText(r.ContactEmail), ContactPhone: cpText(r.ContactPhone),
		Address: cpText(r.Address), Notes: cpText(r.Notes), UpdatedAt: &upd, AllowedProtocols: &protos,
	}
	d.Sharing = &struct {
		LinksEnabled          *bool `json:"links_enabled,omitempty"`
		UploadRequestsEnabled *bool `json:"upload_requests_enabled,omitempty"`
	}{LinksEnabled: &links, UploadRequestsEnabled: &upl}
	return d
}

// cpLoadClient reads one client row (404 when missing).
func cpLoadClient(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (sqlc.ListClientsAPIRow, error) {
	rows, err := q.ListClientsAPI(ctx, sqlc.ListClientsAPIParams{OnlyID: id, Lim: 1})
	if err != nil {
		return sqlc.ListClientsAPIRow{}, err
	}
	if len(rows) == 0 {
		return sqlc.ListClientsAPIRow{}, errNotFound()
	}
	return rows[0], nil
}

func cpClientID(id gen.Uuid) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

// ------------------------------------------------------------------ list / get

// ListClients implements GET /admin/clients.
func (s *Server) ListClients(ctx context.Context, req gen.ListClientsRequestObject) (gen.ListClientsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsView); err != nil {
		return nil, err
	}
	pp := cpPageParams(req.Params.Cursor, req.Params.Limit)
	after, err := pp.After()
	if err != nil {
		return nil, cpBadCursor()
	}
	status := pgtype.Text{}
	if req.Params.Status != nil {
		switch st := string(*req.Params.Status); st {
		case "active", "invited", "suspended", "archived":
			status = cpPGText(st)
		default:
			return nil, validation("status", "invalid", "Unknown status")
		}
	}
	rows, err := s.q.ListClientsAPI(ctx, sqlc.ListClientsAPIParams{After: after, Status: status, Q: cpSearch(req.Params.Q), Lim: pp.Lim()})
	if err != nil {
		return nil, mapErr(err)
	}
	page := store.NewPage(rows, pp, func(r sqlc.ListClientsAPIRow) pgtype.UUID { return r.ID })
	cids := make([]pgtype.UUID, 0, len(page.Items))
	for _, r := range page.Items {
		cids = append(cids, r.ID)
	}
	seen, err := s.lastActivity(ctx, lastActivityByClientSQL, cids)
	if err != nil {
		return nil, mapErr(err)
	}
	out := gen.ClientSummaryPage{Items: make([]gen.ClientSummary, 0, len(page.Items))}
	for _, r := range page.Items {
		cs := cpClientSummary(r)
		cs.LastActivityAt = lastActivityPtr(seen, r.ID)
		out.Items = append(out.Items, cs)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return gen.ListClients200JSONResponse(out), nil
}

// GetClient implements GET /admin/clients/{client_id}.
func (s *Server) GetClient(ctx context.Context, req gen.GetClientRequestObject) (gen.GetClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsView); err != nil {
		return nil, err
	}
	row, err := cpLoadClient(ctx, s.q, cpClientID(req.ClientId))
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetClient200JSONResponse(cpClientDetail(row)), nil
}

// ------------------------------------------------------------------ create

// CreateClient implements POST /admin/clients.
func (s *Server) CreateClient(ctx context.Context, req gen.CreateClientRequestObject) (gen.CreateClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapClientsManage)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	if b.InitialGrants != nil && len(*b.InitialGrants) > 0 && !authz.Can(subj, authz.CapProjectsGrantsManage) {
		return nil, s.authz.deny(ctx, "capability:projects.grants.manage")
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(b.Name)
	if name == "" || len(name) > 200 {
		return nil, validation("name", "invalid", "Enter a name up to 200 characters")
	}
	explicitCode := ""
	if b.Code != nil && strings.TrimSpace(*b.Code) != "" {
		explicitCode = strings.TrimSpace(*b.Code)
		if !cpCodeRe.MatchString(explicitCode) {
			return nil, validation("code", "invalid", "Use letters, digits, dots, dashes or underscores")
		}
	}
	email, display, username, masterPW, err := s.cpMasterInvite(ctx, "master", b.Master)
	if err != nil {
		return nil, err
	}
	protos := []string{}
	if b.AllowedProtocols != nil {
		if protos, err = cpProtocolStrings("allowed_protocols", *b.AllowedProtocols); err != nil {
			return nil, err
		}
	}
	links, upl := true, true
	if b.Sharing != nil {
		if b.Sharing.LinksEnabled != nil {
			links = *b.Sharing.LinksEnabled
		}
		if b.Sharing.UploadRequestsEnabled != nil {
			upl = *b.Sharing.UploadRequestsEnabled
		}
	}
	contactName, _, err := cpOptText(b.ContactName, 200, "contact_name")
	if err != nil {
		return nil, err
	}
	contactEmail, _, err := cpOptText(b.ContactEmail, 254, "contact_email")
	if err != nil {
		return nil, err
	}
	contactPhone, _, err := cpOptText(b.ContactPhone, 60, "contact_phone")
	if err != nil {
		return nil, err
	}
	address, _, err := cpOptText(b.Address, 500, "address")
	if err != nil {
		return nil, err
	}
	notes, _, err := cpOptText(b.Notes, 4000, "notes")
	if err != nil {
		return nil, err
	}
	grants, err := cpParseInitialGrants(b.InitialGrants)
	if err != nil {
		return nil, err
	}

	cid := ids.NewUUID()
	cids := ids.String(cid)
	var projectIDs []string
	var masterID string
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		projectIDs = projectIDs[:0]
		code := explicitCode
		if code == "" {
			base := cpSlug(name)
			code = base
			for i := 2; ; i++ {
				_, gerr := q.GetClientByCode(ctx, code)
				if errors.Is(gerr, store.ErrNotFound) {
					break
				}
				if gerr != nil {
					return gerr
				}
				if i > 50 {
					return cpConflict("code_taken")
				}
				code = base + "-" + cpItoa(i)
			}
		}
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{
			ID: cid, Name: name, Code: code, ContactName: contactName, ContactEmail: contactEmail, ContactPhone: contactPhone,
			Address: address, Notes: notes, AllowedProtocols: protos, SharingEnabled: links, UploadRequestsEnabled: upl,
			CreatedBy: cpActorUUID(p),
		}); err != nil {
			return err
		}
		if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.created", audit.OutcomeSuccess,
			auditlog.Object("client", cids, name), auditlog.Client(cids),
			auditlog.NewValue(map[string]any{"name": name, "code": code}))); err != nil {
			return err
		}
		muid, _, err := s.cpInvitedMaster(ctx, tx, p, cid, name, email, display, username, masterPW, protos)
		if err != nil {
			return err
		}
		masterID = ids.String(muid)
		for _, g := range grants {
			gid, err := s.cpCreateGrant(ctx, tx, p, cid, g)
			if err != nil {
				return err
			}
			_ = gid
			projectIDs = append(projectIDs, ids.String(g.project))
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ClientChanged(cids)
	if masterPW != nil && masterID != "" {
		s.prop.UserChanged(masterID) // the master is active at once, unlike an invited one
	}
	for _, pid := range projectIDs {
		s.prop.ProjectChanged(pid)
	}
	row, err := cpLoadClient(ctx, s.q, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CreateClient201JSONResponse(cpClientDetail(row)), nil
}

type cpGrantIn struct {
	project     pgtype.UUID
	profile     authz.Profile
	permissions []string
	canShare    bool
	expires     pgtype.Timestamptz
}

// cpParseInitialGrants validates GrantCreate entries. SPEC GAP (createClient):
// GrantCreate has no project id and the new client has no id yet, so for
// initial grants `principal_type` must be "client" (the new client) and
// `principal_id` carries the PROJECT id.
func cpParseInitialGrants(in *[]gen.GrantCreate) ([]cpGrantIn, error) {
	if in == nil {
		return nil, nil
	}
	if len(*in) > 100 {
		return nil, validation("initial_grants", "too_many", "At most 100 initial grants")
	}
	out := make([]cpGrantIn, 0, len(*in))
	for i, g := range *in {
		field := "initial_grants[" + cpItoa(i) + "]"
		if g.PrincipalType != "client" {
			return nil, validation(field+".principal_type", "invalid", "Initial grants go to the new client")
		}
		prof := authz.Profile(g.Profile)
		if !authz.ValidProfile(prof) {
			return nil, validation(field+".profile", "invalid", "Unknown profile")
		}
		var perms []string
		if prof == authz.ProfileCustom {
			if g.Permissions == nil || len(*g.Permissions) == 0 {
				return nil, validation(field+".permissions", "required", "A custom profile needs permissions")
			}
			for _, pm := range *g.Permissions {
				perms = append(perms, string(pm))
			}
			if _, err := authz.ParsePerms(perms); err != nil {
				return nil, validation(field+".permissions", "invalid", "Unknown permission")
			}
		}
		gi := cpGrantIn{project: cpClientID(g.PrincipalId), profile: prof, permissions: perms, canShare: true}
		if g.CanShare != nil {
			gi.canShare = *g.CanShare
		}
		if g.ExpiresAt != nil {
			if !g.ExpiresAt.After(time.Now()) {
				return nil, validation(field+".expires_at", "invalid", "Expiry must be in the future")
			}
			gi.expires = pgtype.Timestamptz{Time: g.ExpiresAt.UTC(), Valid: true}
		}
		out = append(out, gi)
	}
	return out, nil
}

// cpCreateGrant inserts one client grant and its project.grant.added event.
func (s *Server) cpCreateGrant(ctx context.Context, tx pgx.Tx, p Principal, cid pgtype.UUID, g cpGrantIn) (pgtype.UUID, error) {
	q := store.Queries(tx)
	proj, err := q.GetProject(ctx, g.project)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if proj.Status == "deleted" {
		return pgtype.UUID{}, errNotFound()
	}
	gid := ids.NewUUID()
	if _, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{
		ID: gid, ProjectID: g.project, PrincipalType: "client", PrincipalID: cid, Profile: string(g.profile),
		Permissions: g.permissions, CanShare: g.canShare, ExpiresAt: g.expires, CreatedBy: cpActorUUID(p),
	}); err != nil {
		return pgtype.UUID{}, err
	}
	return gid, s.writeAudit(ctx, tx, auditlog.New(ctx, "project.grant.added", audit.OutcomeSuccess,
		auditlog.Project(ids.String(g.project)), auditlog.Client(ids.String(cid)),
		auditlog.Object("grant", ids.String(gid), proj.Name),
		auditlog.Meta("role", string(g.profile)),
		auditlog.Meta("permissions", authz.ProfilePerms(g.profile, g.permissions).Names())))
}

// ------------------------------------------------------------------ update

// UpdateClient implements PATCH /admin/clients/{client_id}. A null or absent
// field is left alone (the generated body cannot tell them apart); a blank
// string clears a nullable text field.
func (s *Server) UpdateClient(ctx context.Context, req gen.UpdateClientRequestObject) (gen.UpdateClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	prm := sqlc.UpdateClientParams{ID: cpClientID(req.ClientId)}
	var fields []string
	if b.Name != nil {
		n := strings.TrimSpace(*b.Name)
		if n == "" || len(n) > 200 {
			return nil, validation("name", "invalid", "Enter a name up to 200 characters")
		}
		prm.Name = cpPGText(n)
		fields = append(fields, "name")
	}
	if b.Code != nil {
		c := strings.TrimSpace(*b.Code)
		if !cpCodeRe.MatchString(c) {
			return nil, validation("code", "invalid", "Use letters, digits, dots, dashes or underscores")
		}
		prm.Code = cpPGText(c)
		fields = append(fields, "code")
	}
	var err error
	if prm.ContactName, prm.SetContactName, err = cpOptText(b.ContactName, 200, "contact_name"); err != nil {
		return nil, err
	}
	if prm.ContactEmail, prm.SetContactEmail, err = cpOptText(b.ContactEmail, 254, "contact_email"); err != nil {
		return nil, err
	}
	if prm.ContactPhone, prm.SetContactPhone, err = cpOptText(b.ContactPhone, 60, "contact_phone"); err != nil {
		return nil, err
	}
	if prm.Address, prm.SetAddress, err = cpOptText(b.Address, 500, "address"); err != nil {
		return nil, err
	}
	if prm.Notes, prm.SetNotes, err = cpOptText(b.Notes, 4000, "notes"); err != nil {
		return nil, err
	}
	for f, set := range map[string]bool{"contact_name": prm.SetContactName, "contact_email": prm.SetContactEmail,
		"contact_phone": prm.SetContactPhone, "address": prm.SetAddress, "notes": prm.SetNotes} {
		if set {
			fields = append(fields, f)
		}
	}
	if b.AllowedProtocols != nil {
		if prm.AllowedProtocols, err = cpProtocolStrings("allowed_protocols", *b.AllowedProtocols); err != nil {
			return nil, err
		}
		fields = append(fields, "allowed_protocols")
	}
	if b.Sharing != nil {
		if b.Sharing.LinksEnabled != nil {
			prm.SharingEnabled = pgtype.Bool{Bool: *b.Sharing.LinksEnabled, Valid: true}
			fields = append(fields, "sharing_enabled")
		}
		if b.Sharing.UploadRequestsEnabled != nil {
			prm.UploadRequestsEnabled = pgtype.Bool{Bool: *b.Sharing.UploadRequestsEnabled, Valid: true}
			fields = append(fields, "upload_requests_enabled")
		}
	}
	cids := ids.String(prm.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		prev, err := q.LockClientForUpdateAPI(ctx, prm.ID)
		if err != nil {
			return err
		}
		cur, err := q.UpdateClient(ctx, prm)
		if err != nil {
			return err
		}
		if b.AllowedProtocols != nil {
			if err := q.SetClientUsersProtocols(ctx, sqlc.SetClientUsersProtocolsParams{Allowed: prm.AllowedProtocols, ClientID: prm.ID}); err != nil {
				return err
			}
			// The master always holds the client's full set, so a widened set
			// reaches the master (members keep theirs: they may be restricted).
			if m, err := q.GetClientMaster(ctx, prm.ID); err == nil {
				if _, err := q.SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: m.ID, AllowedProtocols: append([]string{}, cur.AllowedProtocols...)}); err != nil {
					return err
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.updated", audit.OutcomeSuccess,
			auditlog.Object("client", cids, cur.Name), auditlog.Client(cids), auditlog.Meta("fields", fields),
			auditlog.Previous(map[string]any{"name": prev.Name, "code": prev.Code, "allowed_protocols": prev.AllowedProtocols,
				"sharing_enabled": prev.SharingEnabled, "upload_requests_enabled": prev.UploadRequestsEnabled}),
			auditlog.NewValue(map[string]any{"name": cur.Name, "code": cur.Code, "allowed_protocols": cur.AllowedProtocols,
				"sharing_enabled": cur.SharingEnabled, "upload_requests_enabled": cur.UploadRequestsEnabled})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ClientChanged(cids)
	row, err := cpLoadClient(ctx, s.q, prm.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateClient200JSONResponse(cpClientDetail(row)), nil
}

// ------------------------------------------------------------------ status

// cpSetClientStatus moves a client to status in one transaction. suspending
// statuses (suspended, archived) suspend every active user and revoke every
// session; reactivation restores suspended users. allowed lists the statuses
// the client may come from. It returns the affected user ids.
func (s *Server) cpSetClientStatus(ctx context.Context, cid pgtype.UUID, to string, allowed []string, event, reason string) (users []string, changed bool, err error) {
	cids := ids.String(cid)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		users, changed = nil, false
		q := store.Queries(tx)
		cur, err := q.LockClientForUpdateAPI(ctx, cid)
		if err != nil {
			return err
		}
		if cur.Status == to {
			return nil // idempotent: nothing to change, nothing to audit
		}
		ok := false
		for _, a := range allowed {
			ok = ok || a == cur.Status
		}
		if !ok {
			return cpConflict("invalid_state")
		}
		if _, err := q.SetClientStatus(ctx, sqlc.SetClientStatusParams{ID: cid, Status: to}); err != nil {
			return err
		}
		var affected []pgtype.UUID
		if to == "active" {
			affected, err = q.ReactivateClientUsersAPI(ctx, cid)
		} else {
			affected, err = q.SuspendClientUsersAPI(ctx, cid)
		}
		if err != nil {
			return err
		}
		for _, u := range affected {
			users = append(users, ids.String(u))
			if to == "suspended" {
				if err := notify.AccountSuspended(ctx, tx, u); err != nil {
					return err
				}
			}
		}
		if to != "active" {
			all, err := q.ListClientUserIDsAPI(ctx, cid)
			if err != nil {
				return err
			}
			sm := s.txSessions(tx)
			for _, u := range all {
				if _, err := sm.RevokeAll(ctx, ids.String(u), authn.RevokeSuspended); err != nil {
					return err
				}
			}
		}
		opts := []auditlog.Option{auditlog.Object("client", cids, cur.Name), auditlog.Client(cids),
			auditlog.Previous(map[string]any{"status": cur.Status}), auditlog.NewValue(map[string]any{"status": to})}
		if reason != "" {
			opts = append(opts, auditlog.Meta("reason", reason))
		}
		changed = true
		return s.writeAudit(ctx, tx, auditlog.New(ctx, event, audit.OutcomeSuccess, opts...))
	})
	return users, changed, err
}

func (s *Server) cpAfterClientStatus(ctx context.Context, cid pgtype.UUID, users []string, changed, suspended bool) (gen.ClientDetail, error) {
	if changed {
		s.prop.ClientChanged(ids.String(cid))
		for _, u := range users {
			if suspended {
				s.prop.UserSuspended(u)
			} else {
				s.prop.UserChanged(u)
			}
		}
	}
	row, err := cpLoadClient(ctx, s.q, cid)
	if err != nil {
		return gen.ClientDetail{}, err
	}
	return cpClientDetail(row), nil
}

// SuspendClient implements POST /admin/clients/{client_id}/suspend.
func (s *Server) SuspendClient(ctx context.Context, req gen.SuspendClientRequestObject) (gen.SuspendClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	reason := ""
	if req.Body != nil && req.Body.Reason != nil {
		if reason = strings.TrimSpace(*req.Body.Reason); len(reason) > 500 {
			return nil, validation("reason", "too_long", "Up to 500 characters")
		}
	}
	cid := cpClientID(req.ClientId)
	users, changed, err := s.cpSetClientStatus(ctx, cid, "suspended", []string{"active"}, "account.client.suspended", reason)
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpAfterClientStatus(ctx, cid, users, changed, true)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SuspendClient200JSONResponse(d), nil
}

// ReactivateClient implements POST /admin/clients/{client_id}/reactivate.
func (s *Server) ReactivateClient(ctx context.Context, req gen.ReactivateClientRequestObject) (gen.ReactivateClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	cid := cpClientID(req.ClientId)
	users, changed, err := s.cpSetClientStatus(ctx, cid, "active", []string{"suspended"}, "account.client.reactivated", "")
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpAfterClientStatus(ctx, cid, users, changed, false)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ReactivateClient200JSONResponse(d), nil
}

// ArchiveClient implements POST /admin/clients/{client_id}/archive.
func (s *Server) ArchiveClient(ctx context.Context, req gen.ArchiveClientRequestObject) (gen.ArchiveClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	cid := cpClientID(req.ClientId)
	users, changed, err := s.cpSetClientStatus(ctx, cid, "archived", []string{"active", "suspended"}, "account.client.archived", "")
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpAfterClientStatus(ctx, cid, users, changed, true)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ArchiveClient200JSONResponse(d), nil
}

// DeleteClient implements DELETE /admin/clients/{client_id}: only an archived
// client without live users or projects (the database also refuses a client
// that still has any user row, deactivated or not).
func (s *Server) DeleteClient(ctx context.Context, req gen.DeleteClientRequestObject) (gen.DeleteClientResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	cid := cpClientID(req.ClientId)
	cids := ids.String(cid)
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.LockClientForUpdateAPI(ctx, cid)
		if err != nil {
			return err
		}
		if cur.Status != "archived" {
			return cpConflict("client_not_deletable")
		}
		users, err := q.CountLiveClientUsersAPI(ctx, cid)
		if err != nil {
			return err
		}
		projects, err := q.CountLiveClientProjectsAPI(ctx, cid)
		if err != nil {
			return err
		}
		if users > 0 || projects > 0 {
			return cpConflict("client_not_deletable")
		}
		n, err := q.DeleteClient(ctx, cid)
		if err != nil {
			if errors.Is(err, store.ErrReferenced) {
				return cpConflict("client_not_deletable")
			}
			return err
		}
		if n == 0 {
			return cpConflict("client_not_deletable")
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.deleted", audit.OutcomeSuccess,
			auditlog.Object("client", cids, cur.Name), auditlog.Client(cids)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.DeleteClient204Response{}, nil
}

// ------------------------------------------------------------------ master

// ReplaceClientMaster implements PUT /admin/clients/{client_id}/master. The
// body password is the step-up proof.
func (s *Server) ReplaceClientMaster(ctx context.Context, req gen.ReplaceClientMasterRequestObject) (gen.ReplaceClientMasterResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	if (b.ExistingUserId == nil) == (b.NewMaster == nil) {
		return nil, validation("existing_user_id", "invalid", "Give either existing_user_id or new_master")
	}
	var email, display, username string
	var masterPW *usersPassword
	if b.NewMaster != nil {
		if email, display, username, masterPW, err = s.cpMasterInvite(ctx, "new_master", *b.NewMaster); err != nil {
			return nil, err
		}
	}
	if err := s.verifyOwnPassword(ctx, p, "password", b.Password); err != nil {
		return nil, err
	}
	cid := cpClientID(req.ClientId)
	cids := ids.String(cid)
	var oldID, newID string
	err = s.tx(ctx, func(tx pgx.Tx) error {
		oldID, newID = "", ""
		q := store.Queries(tx)
		cl, err := q.LockClientForUpdateAPI(ctx, cid)
		if err != nil {
			return err
		}
		if cl.Status == "archived" {
			return cpConflict("invalid_state")
		}
		var target sqlc.AppUser
		if b.ExistingUserId != nil {
			if target, err = q.GetUser(ctx, cpClientID(*b.ExistingUserId)); err != nil {
				return err
			}
			if !target.ClientID.Valid || target.ClientID != cid || target.Status != "active" {
				return errNotFound()
			}
			if target.ClientRole.String == "master" {
				return cpConflict("already_master")
			}
		}
		old, err := q.GetClientMaster(ctx, cid)
		switch {
		case err == nil:
			oldID = ids.String(old.ID)
			if _, err := q.SetUserClientRole(ctx, sqlc.SetUserClientRoleParams{
				ID: old.ID, ClientRole: cpPGText("member"), MemberAccessMode: cpPGText("selected")}); err != nil {
				return err
			}
		case errors.Is(err, store.ErrNotFound):
		default:
			return err
		}
		var newName string
		if b.ExistingUserId != nil {
			if _, err := q.SetUserClientRole(ctx, sqlc.SetUserClientRoleParams{ID: target.ID, ClientRole: cpPGText("master")}); err != nil {
				return err
			}
			// A master holds the client's full protocol set (permissions.md section 6).
			if _, err := q.SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: target.ID, AllowedProtocols: append([]string{}, cl.AllowedProtocols...)}); err != nil {
				return err
			}
			newID, newName = ids.String(target.ID), target.Username
		} else {
			uid, uname, err := s.cpInvitedMaster(ctx, tx, p, cid, cl.Name, email, display, username, masterPW, cl.AllowedProtocols)
			if err != nil {
				return err
			}
			newID, newName = ids.String(uid), uname
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.master.transferred", audit.OutcomeSuccess,
			auditlog.Client(cids), auditlog.Object("user", newID, newName), auditlog.Meta("reason_code", "by_company"),
			auditlog.Previous(map[string]any{"master_id": oldID}), auditlog.NewValue(map[string]any{"master_id": newID})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	for _, u := range []string{oldID, newID} {
		if u != "" {
			s.prop.UserChanged(u)
		}
	}
	row, err := cpLoadClient(ctx, s.q, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.ReplaceClientMaster200JSONResponse(cpClientDetail(row)), nil
}

// ------------------------------------------------------------------ grants

// cpClientGrant is a ProjectGrant plus the project's name, code and status.
// SPEC GAP (listClientGrants): ProjectGrant has no project name, which screen
// A3 needs; the extra fields are additive.
type cpClientGrant struct {
	gen.ProjectGrant
	ProjectName   string `json:"project_name"`
	ProjectCode   string `json:"project_code"`
	ProjectStatus string `json:"project_status"`
}

type cpClientGrantsResp struct {
	Items []cpClientGrant `json:"items"`
}

func (r cpClientGrantsResp) VisitListClientGrantsResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	return json.NewEncoder(w).Encode(r)
}

// ListClientGrants implements GET /admin/clients/{client_id}/grants.
func (s *Server) ListClientGrants(ctx context.Context, req gen.ListClientGrantsRequestObject) (gen.ListClientGrantsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, err := s.requireCapability(ctx, authz.CapClientsView)
	if err != nil {
		return nil, err
	}
	if !authz.Can(subj, authz.CapProjectsViewAll) {
		return nil, s.authz.deny(ctx, "capability:projects.view_all")
	}
	cid := cpClientID(req.ClientId)
	if _, err := s.q.GetClient(ctx, cid); err != nil {
		return nil, mapErr(err)
	}
	rows, err := s.q.ListClientGrantsAPI(ctx, cid)
	if err != nil {
		return nil, mapErr(err)
	}
	out := cpClientGrantsResp{Items: make([]cpClientGrant, 0, len(rows))}
	for _, r := range rows {
		affected := int(r.AffectedUsers)
		perms := []gen.Permission{}
		for _, n := range authz.ProfilePerms(authz.Profile(r.Profile), r.Permissions).Names() {
			perms = append(perms, gen.Permission(n))
		}
		g := gen.ProjectGrant{
			Id: gen.Uuid(r.ID.Bytes), ProjectId: gen.Uuid(r.ProjectID.Bytes), Profile: gen.Profile(r.Profile),
			Permissions: &perms, CanShare: r.CanShare, ExpiresAt: cpTSPtr(r.ExpiresAt), AffectedUsers: &affected,
			CreatedAt: cpTS(r.CreatedAt), RevokedAt: cpTSPtr(r.RevokedAt),
			Holder: gen.GrantHolder{PrincipalType: gen.GrantHolderPrincipalTypeClient, PrincipalId: gen.Uuid(cid.Bytes), Name: r.ClientName},
		}
		if r.CreatedBy.Valid {
			g.CreatedBy = &gen.UserRef{Id: gen.Uuid(r.CreatedBy.Bytes), DisplayName: r.CreatedByName.String, Username: cpText(r.CreatedByUsername)}
		}
		out.Items = append(out.Items, cpClientGrant{ProjectGrant: g, ProjectName: r.ProjectName, ProjectCode: r.ProjectCode, ProjectStatus: r.ProjectStatus})
	}
	return out, nil
}
