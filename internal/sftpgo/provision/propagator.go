// SPDX-License-Identifier: AGPL-3.0-only

package provision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
	"github.com/paulmataruso/easyftp/internal/store"
)

// API is the part of the SFTPGo REST client the propagator uses
// (*client.Client implements it).
type API interface {
	CloseUserConnections(ctx context.Context, username string) (int, error)
	DeleteUser(ctx context.Context, username string) error
	GetUser(ctx context.Context, username string) (*userdef.User, error)
	ListUsers(ctx context.Context) ([]userdef.User, error)
	ListConnections(ctx context.Context) ([]client.Connection, error)
	EnsureFolder(ctx context.Context, name, mappedPath string) (created bool, stored *client.Folder, err error)
}

var _ API = (*client.Client)(nil)

// CacheInvalidator drops verified-credential cache entries of a user
// (hooks.CredCache implements it).
type CacheInvalidator interface{ InvalidateUser(userID string) }

// Config tunes the propagator. Zero values take the defaults.
type Config struct {
	Workers        int           // concurrent REST jobs; default 4
	RetryBase      time.Duration // first retry delay; default 250ms
	RetryMax       time.Duration // backoff cap; default 5s
	CallTimeout    time.Duration // per job attempt; default 15s
	ReconcileEvery time.Duration // default 2m; negative disables
	Logger         *slog.Logger
}

func (c *Config) defaults() {
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.RetryBase <= 0 {
		c.RetryBase = 250 * time.Millisecond
	}
	if c.RetryMax <= 0 {
		c.RetryMax = 5 * time.Second
	}
	if c.CallTimeout <= 0 {
		c.CallTimeout = 15 * time.Second
	}
	if c.ReconcileEvery == 0 {
		c.ReconcileEvery = 2 * time.Minute
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Propagator pushes access changes into SFTPGo.
//
// Design (permissions.md section 5, security.md T11): SFTPGo holds a derived,
// disposable copy of each user (compiled at login, cached for
// external_auth_cache_time). On any change that can narrow or alter access the
// affected user is closed (every live connection) and DELETED from SFTPGo,
// which also wipes the stored password hash and local auth caches; the next
// login re-runs external auth and gets a freshly compiled definition (or is
// denied). Work is queued in-process and retried until it succeeds; a periodic
// reconcile closes sessions of users who should no longer have them even if a
// notification was lost (for example across a restart).
//
// Bound for "suspension closes live sessions": the job starts immediately and
// consists of two REST calls, so normally well under a second. If SFTPGo is
// unreachable it is retried with backoff capped at RetryMax (default 5 s)
// until it succeeds. Across an EasyFTP restart the queue is lost and the
// bound is ReconcileEvery (default 2 min), which is still below SFTPGo's
// external_auth_cache_time (300 s).
type Propagator struct {
	api   API
	b     *Builder
	cache CacheInvalidator
	cfg   Config
	log   *slog.Logger
	q     *queue

	startOnce sync.Once
}

// New builds a Propagator. cache may be nil.
func New(api API, b *Builder, cache CacheInvalidator, cfg Config) *Propagator {
	cfg.defaults()
	return &Propagator{api: api, b: b, cache: cache, cfg: cfg, log: cfg.Logger,
		q: newQueue(cfg.Logger, cfg.Workers, cfg.RetryBase, cfg.RetryMax)}
}

// Start runs the worker loop and the reconcile loop until ctx is cancelled.
// It blocks; run it in a goroutine. Calling it twice is a no-op.
func (p *Propagator) Start(ctx context.Context) {
	p.startOnce.Do(func() {
		go func() {
			if p.cfg.ReconcileEvery <= 0 {
				return
			}
			p.enqueueReconcile()
			t := time.NewTicker(p.cfg.ReconcileEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					p.enqueueReconcile()
				}
			}
		}()
		p.q.run(ctx, p.cfg.CallTimeout)
	})
}

func (p *Propagator) enqueueReconcile() {
	p.q.add("reconcile", func(ctx context.Context) error {
		_, err := p.Reconcile(ctx)
		return err
	})
}

func (p *Propagator) invalidate(userID string) {
	if p.cache != nil {
		p.cache.InvalidateUser(userID)
	}
}

// UserChanged: the user's grants, member access, protocols, password, name or
// any other input of their protocol view changed. Closes live sessions and
// drops SFTPGo's copy so the next login is recompiled.
func (p *Propagator) UserChanged(userID string) {
	p.invalidate(userID)
	p.q.add("u:"+userID, func(ctx context.Context) error { return p.pushUser(ctx, userID) })
}

// UserSuspended: the user was suspended, deactivated, deleted or lost access.
// Same effect as UserChanged; the separate name documents intent and keeps the
// audit trail of callers readable.
func (p *Propagator) UserSuspended(userID string) { p.UserChanged(userID) }

// ClientChanged: the client's status, protocols or grants changed; every user
// of the client is pushed.
func (p *Propagator) ClientChanged(clientID string) {
	cid, err := ids.Parse(clientID)
	if err != nil {
		p.log.Warn("ClientChanged: bad client id", "client_id", clientID)
		return
	}
	p.q.add("c:"+clientID, func(ctx context.Context) error {
		list, err := p.b.q.ListAllUserIDsOfClient(ctx, cid)
		if err != nil {
			return err
		}
		for _, u := range list {
			p.UserChanged(ids.String(u))
		}
		return nil
	})
}

// ProjectChanged: the project's status, name, rules, quota or grants changed.
// Every user that holds it (according to the store or to SFTPGo's current
// definitions) is pushed.
func (p *Propagator) ProjectChanged(projectID string) {
	pid, err := ids.Parse(projectID)
	if err != nil {
		p.log.Warn("ProjectChanged: bad project id", "project_id", projectID)
		return
	}
	p.q.add("p:"+projectID, func(ctx context.Context) error {
		list, err := p.b.q.ListUserIDsForProjectAccess(ctx, pid)
		if err != nil {
			return err
		}
		for _, u := range list {
			p.UserChanged(ids.String(u))
		}
		proj, err := p.b.q.GetProject(ctx, pid)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			return err
		}
		folder := userdef.FolderName(ids.String(proj.StorageKey))
		users, err := p.api.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			for _, f := range u.VirtualFolders {
				if f.Name == folder {
					p.pushUsername(u.Username)
					break
				}
			}
		}
		return nil
	})
}

// pushUsername schedules a push for a username without a known user id
// (SFTPGo-side users discovered by folder).
func (p *Propagator) pushUsername(username string) {
	p.q.add("n:"+username, func(ctx context.Context) error { return p.closeAndDelete(ctx, username) })
}

// pushUser resolves the username and closes and deletes the user in SFTPGo.
func (p *Propagator) pushUser(ctx context.Context, userID string) error {
	username, err := p.usernameFor(ctx, userID)
	if err != nil {
		return err
	}
	if username == "" {
		return nil // never provisioned in SFTPGo, nothing to do
	}
	return p.closeAndDelete(ctx, username)
}

func (p *Propagator) usernameFor(ctx context.Context, userID string) (string, error) {
	id, err := ids.Parse(userID)
	if err != nil {
		return "", nil
	}
	u, err := p.b.q.GetUser(ctx, id)
	if err == nil {
		return u.Username, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	// Hard-deleted user: find the SFTPGo copy by its description marker.
	users, err := p.api.ListUsers(ctx)
	if err != nil {
		return "", err
	}
	for _, su := range users {
		if su.Description == "easyftp:user:"+userID {
			return su.Username, nil
		}
	}
	return "", nil
}

// closeAndDelete kills live sessions first (immediate), then deletes the
// SFTPGo user (wipes the cached password hash, drops auth caches, and closes
// anything that connected in between). Both calls are idempotent.
func (p *Propagator) closeAndDelete(ctx context.Context, username string) error {
	_, cerr := p.api.CloseUserConnections(ctx, username)
	derr := p.api.DeleteUser(ctx, username)
	if derr != nil && client.IsNotFound(derr) {
		derr = nil
	}
	return errors.Join(cerr, derr)
}

// EnsureProjectFolder creates the SFTPGo virtual folder object of a project
// (idempotent). Call it synchronously when a project is created: a missing
// object makes every login that includes the project fail.
func (p *Propagator) EnsureProjectFolder(ctx context.Context, projectID string) error {
	id, err := ids.Parse(projectID)
	if err != nil {
		return fmt.Errorf("provision: bad project id: %w", err)
	}
	proj, err := p.b.q.GetProject(ctx, id)
	if err != nil {
		return err
	}
	key := ids.String(proj.StorageKey)
	_, _, err = p.api.EnsureFolder(ctx, userdef.FolderName(key), userdef.MappedPath(key))
	return err
}

// ProjectCreated ensures the folder in the background with retry, for callers
// that cannot wait (EnsureProjectFolder is the synchronous form; the
// reconcile also ensures every live project).
func (p *Propagator) ProjectCreated(projectID string) {
	p.q.add("f:"+projectID, func(ctx context.Context) error { return p.EnsureProjectFolder(ctx, projectID) })
}

// EnsureAllFolders is the resync: ensure-exists for every live project.
func (p *Propagator) EnsureAllFolders(ctx context.Context) error {
	keys, err := p.b.q.ListLiveProjectStorageKeys(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range keys {
		key := ids.String(k)
		if _, _, err := p.api.EnsureFolder(ctx, userdef.FolderName(key), userdef.MappedPath(key)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Report is the outcome of one reconcile pass.
type Report struct {
	ClosedUsers  []string // usernames whose connections were closed
	DeletedUsers []string // SFTPGo users removed because the account no longer qualifies
}

// Reconcile compares SFTPGo with the store: connections of users who should no
// longer have access (missing, suspended, deactivated, client suspended,
// protocol no longer allowed, or a changed permission view) are closed and the
// SFTPGo copy deleted; SFTPGo users whose account is gone or inactive are
// deleted (this also wipes their cached password hash); every live project
// gets its folder object ensured.
func (p *Propagator) Reconcile(ctx context.Context) (Report, error) {
	var rep Report
	var errs []error

	if err := p.EnsureAllFolders(ctx); err != nil {
		errs = append(errs, err)
	}
	conns, err := p.api.ListConnections(ctx)
	if err != nil {
		return rep, errors.Join(append(errs, err)...)
	}
	byUser := map[string][]client.Connection{}
	for _, c := range conns {
		byUser[c.Username] = append(byUser[c.Username], c)
	}

	// 1. users with live sessions
	for username, cs := range byUser {
		acct, err := p.b.ByUsername(ctx, username)
		revoke := false
		switch {
		case errors.Is(err, ErrNoUser):
			revoke = true
		case err != nil:
			errs = append(errs, err)
			continue
		case !acct.Active():
			revoke = true
		default:
			for _, c := range cs {
				if !protocolStillAllowed(acct, c.Protocol) {
					revoke = true
				}
			}
			if !revoke {
				cur, gerr := p.api.GetUser(ctx, username)
				switch {
				case gerr == nil:
					want, cerr := userdef.Compile(acct.Input)
					if cerr != nil || !sameAccess(cur, want) {
						revoke = true
					}
				case client.IsNotFound(gerr):
				default:
					errs = append(errs, gerr)
				}
			}
		}
		if revoke {
			p.invalidateUsername(acct, err)
			if err := p.closeAndDelete(ctx, username); err != nil {
				errs = append(errs, err)
				continue
			}
			rep.ClosedUsers = append(rep.ClosedUsers, username)
		}
	}

	// 2. SFTPGo users that must not exist (wipes stored password hashes)
	users, err := p.api.ListUsers(ctx)
	if err != nil {
		return rep, errors.Join(append(errs, err)...)
	}
	for _, su := range users {
		acct, err := p.b.ByUsername(ctx, su.Username)
		switch {
		case errors.Is(err, ErrNoUser), err == nil && !acct.Active():
		case err != nil:
			errs = append(errs, err)
			continue
		default:
			continue
		}
		if err := p.closeAndDelete(ctx, su.Username); err != nil {
			errs = append(errs, err)
			continue
		}
		rep.DeletedUsers = append(rep.DeletedUsers, su.Username)
	}
	sort.Strings(rep.ClosedUsers)
	sort.Strings(rep.DeletedUsers)
	if len(rep.ClosedUsers)+len(rep.DeletedUsers) > 0 {
		p.log.Warn("sftpgo reconcile revoked access", "closed", rep.ClosedUsers, "deleted", rep.DeletedUsers)
	}
	return rep, errors.Join(errs...)
}

func (p *Propagator) invalidateUsername(a *Account, err error) {
	if err == nil && a != nil {
		p.invalidate(a.UserID)
	}
}

// protocolStillAllowed maps an SFTPGo connection protocol to the EasyFTP
// protocol policy. Unknown protocols are not allowed.
func protocolStillAllowed(a *Account, proto string) bool {
	has := func(want ...userdef.Protocol) bool {
		for _, p := range a.Input.Protocols {
			for _, w := range want {
				if p == w {
					return true
				}
			}
		}
		return false
	}
	switch strings.ToUpper(proto) {
	case "SFTP", "SSH", "SCP":
		return has(userdef.ProtoSFTP)
	case "FTP":
		return has(userdef.ProtoFTP, userdef.ProtoFTPS)
	case "DAV":
		return has(userdef.ProtoWebDAV)
	}
	return false
}

// sameAccess compares only the parts of a definition that decide what a
// session may do: per-directory permissions, mounted folders and denied
// protocols. Other fields SFTPGo normalises or defaults are ignored so the
// reconcile never disconnects users over cosmetic differences.
func sameAccess(a, b *userdef.User) bool {
	norm := func(u *userdef.User) map[string][]string {
		m := map[string][]string{}
		for k, v := range u.Permissions {
			vv := append([]string{}, v...)
			sort.Strings(vv)
			m[k] = vv
		}
		return m
	}
	folders := func(u *userdef.User) []string {
		var out []string
		for _, f := range u.VirtualFolders {
			out = append(out, f.Name+"\x00"+f.VirtualPath)
		}
		sort.Strings(out)
		return out
	}
	denied := func(u *userdef.User) []string {
		d := append([]string{}, u.Filters.DeniedProtocols...)
		sort.Strings(d)
		return d
	}
	return reflect.DeepEqual(norm(a), norm(b)) &&
		reflect.DeepEqual(folders(a), folders(b)) &&
		reflect.DeepEqual(denied(a), denied(b))
}
