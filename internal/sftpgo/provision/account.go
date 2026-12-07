// SPDX-License-Identifier: AGPL-3.0-only

// Package provision keeps SFTPGo consistent with EasyFTP: it builds the
// protocol view of an account from the store and authz (Builder), creates the
// per-project virtual folder objects (EnsureProjectFolder) and pushes access
// changes to live protocol sessions (Propagator). docs/architecture
// permissions.md section 5 and security.md T11 are the design.
package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ErrNoUser means the account does not exist.
var ErrNoUser = errors.New("provision: no such user")

// Account is the protocol view of one user: identity facts for the hook plus
// the compiler input. Input.Status is StatusActive only when the user, and for
// client users the client, is active.
type Account struct {
	UserID        string
	Username      string
	Kind          string
	RawStatus     string // invited | active | suspended | deactivated
	SecurityStamp string
	LockedUntil   *time.Time
	ClientID      string
	Input         userdef.Input
	// IPAllow and IPDeny are the protocol-scope ip_rules. A non-empty
	// IPAllow means only those networks may log in; IPDeny always wins.
	IPAllow, IPDeny []netip.Prefix
}

// Active reports whether the account may have a protocol session at all.
func (a *Account) Active() bool { return a.Input.Status == userdef.StatusActive }

// IPAllowed applies the protocol-scope IP rules to a client address. An
// unparsable address is refused when any rule exists (fail closed).
func (a *Account) IPAllowed(ip string) bool {
	if len(a.IPAllow) == 0 && len(a.IPDeny) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range a.IPDeny {
		if p.Contains(addr) {
			return false
		}
	}
	if len(a.IPAllow) == 0 {
		return true
	}
	for _, p := range a.IPAllow {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Builder turns store rows plus authz decisions into Accounts. Safe for
// concurrent use.
type Builder struct {
	q   *sqlc.Queries
	az  *authzstore.Store
	Now func() time.Time

	mu     sync.Mutex
	views  map[string]*view // per user id, see view
	protos protoEntry
}

// NewBuilder builds a Builder on a pool.
func NewBuilder(db sqlc.DBTX) *Builder {
	return &Builder{q: store.Queries(db), az: authzstore.New(db), Now: time.Now, views: map[string]*view{}}
}

const viewsMax = 4096

// view is the loaded, clock-free input of one user's protocol view: the
// client row, global protocol settings, protocol ip rules, the candidate
// projects and one authz snapshot per candidate. It is valid for one access
// revision (migration 00025, moved atomically with every write to a user,
// client, role, project, grant, member access, folder rule, ip rule or
// setting) and one security stamp; both are checked on every use, so a revoked
// grant, a changed user or a changed project is never served from it. The
// user row itself and everything that depends on the clock (lock expiry, grant
// expiry) are evaluated per call, outside the view.
type view struct {
	rev      int64
	stamp    string
	clientID pgtype.UUID
	client   *sqlc.AppClient
	gs       ProtocolSettings
	ipAllow  []netip.Prefix
	ipDeny   []netip.Prefix
	cands    []sqlc.ListSFTPGoCandidateProjectsRow
	snaps    map[string]authz.Snapshot // by project id
}

type protoEntry struct {
	rev int64
	ok  bool
	val ProtocolSettings
}

// ProtocolSettings is the global protocol enablement (app.settings 'protocols').
type ProtocolSettings struct {
	SFTP, FTPS, FTP, WebDAV bool
	Version                 int64
}

// Enabled reports whether p is globally enabled.
func (s ProtocolSettings) Enabled(p userdef.Protocol) bool {
	switch p {
	case userdef.ProtoSFTP:
		return s.SFTP
	case userdef.ProtoFTPS:
		return s.FTPS
	case userdef.ProtoFTP:
		return s.FTP
	case userdef.ProtoWebDAV:
		return s.WebDAV
	}
	return false
}

// Protocols loads the global protocol settings. Defaults when the section or a
// key is missing: SFTP, FTPS and WebDAV on, plain FTP off (owner decision D4).
// The answer is cached per access revision (one cheap revision read per call).
func (b *Builder) Protocols(ctx context.Context) (ProtocolSettings, error) {
	rev, err := b.az.Revision(ctx)
	if err != nil {
		return ProtocolSettings{}, err
	}
	b.mu.Lock()
	pe := b.protos
	b.mu.Unlock()
	if pe.ok && pe.rev == rev {
		return pe.val, nil
	}
	s, err := b.loadProtocols(ctx)
	if err != nil {
		return ProtocolSettings{}, err
	}
	b.mu.Lock()
	b.protos = protoEntry{rev: rev, ok: true, val: s}
	b.mu.Unlock()
	return s, nil
}

func (b *Builder) loadProtocols(ctx context.Context) (ProtocolSettings, error) {
	s := ProtocolSettings{SFTP: true, FTPS: true, WebDAV: true}
	row, err := b.q.GetSettingsSection(ctx, "protocols")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return s, nil
		}
		return ProtocolSettings{}, err
	}
	var doc map[string]struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(row.Value, &doc); err != nil {
		return ProtocolSettings{}, fmt.Errorf("provision: protocols settings: %w", err)
	}
	set := func(dst *bool, k string) {
		if v, ok := doc[k]; ok && v.Enabled != nil {
			*dst = *v.Enabled
		}
	}
	set(&s.SFTP, "sftp")
	set(&s.FTPS, "ftps")
	set(&s.FTP, "ftp")
	set(&s.WebDAV, "webdav")
	s.Version = int64(row.Version)
	return s, nil
}

// ByUsername builds the account for an EasyFTP/SFTPGo username.
func (b *Builder) ByUsername(ctx context.Context, username string) (*Account, error) {
	u, err := b.q.GetUserByUsername(ctx, strings.ToLower(username))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNoUser
		}
		return nil, err
	}
	return b.build(ctx, u)
}

// ByUserID builds the account for a user id.
func (b *Builder) ByUserID(ctx context.Context, userID string) (*Account, error) {
	id, err := ids.Parse(userID)
	if err != nil {
		return nil, ErrNoUser
	}
	u, err := b.q.GetUser(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNoUser
		}
		return nil, err
	}
	return b.build(ctx, u)
}

func (b *Builder) build(ctx context.Context, u sqlc.AppUser) (*Account, error) {
	now := b.Now()
	a := &Account{
		UserID: ids.String(u.ID), Username: u.Username, Kind: u.Kind, RawStatus: u.Status,
		SecurityStamp: ids.String(u.SecurityStamp), ClientID: ids.String(u.ClientID),
	}
	if u.LockedUntil.Valid {
		t := u.LockedUntil.Time
		a.LockedUntil = &t
	}
	v, err := b.viewOf(ctx, u)
	if err != nil {
		return nil, err
	}
	in := userdef.Input{UserID: a.UserID, Username: u.Username, ClientID: a.ClientID, Status: userdef.StatusSuspended}

	active := u.Status == "active" && (a.LockedUntil == nil || !now.Before(*a.LockedUntil))
	userProtos := u.AllowedProtocols
	if v.client != nil {
		if v.client.Status != "active" {
			active = false
		}
		userProtos = intersect(userProtos, v.client.AllowedProtocols)
	}
	in.PolicyRev = v.gs.Version
	for _, p := range userProtos {
		if pr := userdef.Protocol(p); v.gs.Enabled(pr) {
			in.Protocols = append(in.Protocols, pr)
		}
	}
	a.IPAllow, a.IPDeny = v.ipAllow, v.ipDeny
	for _, p := range a.IPAllow {
		in.AllowedIPs = append(in.AllowedIPs, p.String())
	}
	if !active {
		a.Input = in
		return a, nil
	}
	in.Status = userdef.StatusActive
	in.Projects = projectsFor(v, a.UserID, now)
	a.Input = in
	return a, nil
}

// viewOf returns the user's loaded view: from memory while the access
// revision and security stamp still match, else freshly loaded. The revision
// is read BEFORE the data, so a cached entry can only be older than what it
// holds, never newer.
func (b *Builder) viewOf(ctx context.Context, u sqlc.AppUser) (*view, error) {
	rev, err := b.az.Revision(ctx)
	if err != nil {
		return nil, err
	}
	uid, stamp := ids.String(u.ID), ids.String(u.SecurityStamp)
	b.mu.Lock()
	v := b.views[uid]
	b.mu.Unlock()
	if v != nil && v.rev == rev && v.stamp == stamp && v.clientID == u.ClientID {
		return v, nil
	}
	v, err = b.loadView(ctx, u, rev)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if len(b.views) >= viewsMax {
		b.views = map[string]*view{}
	}
	b.views[uid] = v
	b.mu.Unlock()
	return v, nil
}

func (b *Builder) loadView(ctx context.Context, u sqlc.AppUser, rev int64) (*view, error) {
	v := &view{rev: rev, stamp: ids.String(u.SecurityStamp), clientID: u.ClientID}
	if u.ClientID.Valid {
		c, err := b.q.GetClient(ctx, u.ClientID)
		if err != nil {
			return nil, err // includes not-found: a client user without a client is inconsistent, deny
		}
		v.client = &c
	}
	var err error
	if v.gs, err = b.loadProtocols(ctx); err != nil {
		return nil, err
	}
	if err := b.loadIPRules(ctx, v); err != nil {
		return nil, err
	}
	// Candidates are loaded for every user (not only active ones): the view is
	// shared by calls that see the user as active or locked, and status changes move
	// the revision.
	if v.cands, err = b.q.ListSFTPGoCandidateProjects(ctx, u.ID); err != nil {
		return nil, err
	}
	pids := make([]string, len(v.cands))
	for i, r := range v.cands {
		pids[i] = ids.String(r.ID)
	}
	if v.snaps, err = b.az.LoadSnapshots(ctx, ids.String(u.ID), pids); err != nil {
		return nil, err
	}
	return v, nil
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		for _, y := range b {
			if x == y {
				out = append(out, x)
				break
			}
		}
	}
	return out
}

// loadIPRules loads the protocol-scope ip rules, but only while the security
// setting protocol_ip_allowlist_enabled is on; with it off the rules are
// stored and ignored. Both the setting and the rules move the access revision
// that keys the cached view, so a change is picked up on the next call.
func (b *Builder) loadIPRules(ctx context.Context, v *view) error {
	on, err := b.protocolAllowlistOn(ctx)
	if err != nil || !on {
		return err
	}
	rows, err := b.q.ListProtocolIPRules(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		p, err := netip.ParsePrefix(r.Cidr)
		if err != nil {
			return fmt.Errorf("provision: bad ip rule %q: %w", r.Cidr, err)
		}
		if r.Action == "deny" {
			v.ipDeny = append(v.ipDeny, p)
		} else {
			v.ipAllow = append(v.ipAllow, p)
		}
	}
	return nil
}

func (b *Builder) protocolAllowlistOn(ctx context.Context) (bool, error) {
	row, err := b.q.GetSettingsSection(ctx, "security")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	var doc struct {
		On bool `json:"protocol_ip_allowlist_enabled"`
	}
	if err := json.Unmarshal(row.Value, &doc); err != nil {
		return false, fmt.Errorf("provision: security settings: %w", err)
	}
	return doc.On, nil
}

// projectsFor computes the user's protocol view with authz from the loaded
// snapshots (one per candidate project, loaded in one statement). Folder rules
// become FolderRules carrying the effective permission set at the rule's path
// (authz already applied audience, grants, ceilings and archive narrowing), so
// the compiler's intersection is exact. Evaluation runs per call with the
// caller's clock, so grant expiry is exact even for a cached view.
func projectsFor(v *view, userID string, now time.Time) []userdef.Project {
	var out []userdef.Project
	for _, r := range v.cands {
		pid := ids.String(r.ID)
		snap, ok := v.snaps[pid]
		if !ok {
			continue
		}
		root := authz.Evaluate(snap, "/", now)
		if !root.Visible() {
			continue
		}
		p := userdef.Project{
			ID: pid, Name: r.Name, Code: r.Code, StorageKey: ids.String(r.StorageKey),
			Permissions: toPerms(root.Permissions),
		}
		if r.QuotaBytes.Valid {
			p.QuotaBytes = r.QuotaBytes.Int64
		}
		if authz.Can(snap.Subject, authz.CapFilesAccessAll) {
			p.Group = "_Internal"
			if r.ClientName.Valid && r.ClientName.String != "" {
				p.Group = r.ClientName.String
			}
		}
		seen := map[string]bool{}
		for _, fr := range snap.Rules {
			np, err := authz.NormalizePath(fr.Path)
			if err != nil || np == "/" || seen[np] {
				continue
			}
			seen[np] = true
			d := authz.Evaluate(snap, np, now)
			if d.Permissions == root.Permissions {
				continue
			}
			p.Rules = append(p.Rules, userdef.FolderRule{Path: np, Allowed: toPerms(d.Permissions)})
		}
		out = append(out, p)
	}
	return out
}

func toPerms(s authz.PermSet) []userdef.Permission {
	out := []userdef.Permission{}
	for _, n := range s.Names() {
		if n == "share" {
			continue
		}
		out = append(out, userdef.Permission(n))
	}
	return out
}
