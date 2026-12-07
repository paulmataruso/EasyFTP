// SPDX-License-Identifier: AGPL-3.0-only

// Package integration runs EasyFTP's SFTPGo integration against a real SFTPGo
// container and PostgreSQL. It is skipped unless EASYFTP_TEST_SFTPGO=1 and
// EASYFTP_TEST_DATABASE_URL are set (see storetest). It needs docker, the
// image ghcr.io/drakkan/sftpgo:v2.7.6-alpine, and the sftp and curl binaries.
//
// SFTPGo runs with --network host and every port bound to 127.0.0.1 (55442-55450);
// the hook listener runs in the test process on 127.0.0.1:55445. All
// containers are removed on cleanup.
package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

const (
	image      = "ghcr.io/drakkan/sftpgo:v2.7.6-alpine"
	portSFTP   = 55442
	portREST   = 55443
	portDAV    = 55444
	portHook   = 55445
	portFTP    = 55446
	passiveLo  = 55447
	passiveHi  = 55450
	hookSecret = "it-hook-secret"
	pw         = "Tr0ub4dor&3-correct-horse"
	suspendBnd = 6 * time.Second // bound asserted for closing live sessions
)

type memThrottle struct {
	mu   sync.Mutex
	rows map[string]map[time.Time]int
}

func (m *memThrottle) AddFailure(_ context.Context, scope, key string, w time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := scope + "|" + key
	if m.rows[k] == nil {
		m.rows[k] = map[time.Time]int{}
	}
	m.rows[k][w]++
	return nil
}
func (m *memThrottle) Failures(_ context.Context, scope, key string, since time.Time) (int, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, last := 0, time.Time{}
	for w, c := range m.rows[scope+"|"+key] {
		if !w.Before(since) {
			n += c
			if w.After(last) {
				last = w
			}
		}
	}
	return n, last, nil
}
func (m *memThrottle) Reset(_ context.Context, scope, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, scope+"|"+key)
	return nil
}
func (m *memThrottle) ResetUser(context.Context, string) error { return nil }
func (m *memThrottle) Prune(context.Context, time.Time) error  { return nil }

// pgUsers is the authn.UserStore over the sqlc queries.
type pgUsers struct{ q *sqlc.Queries }

func (p pgUsers) toUser(u sqlc.AppUser) *authn.User {
	au := &authn.User{ID: ids.String(u.ID), Kind: u.Kind, Username: u.Username, Status: u.Status,
		PasswordHash: u.PasswordHash.String, MustChangePassword: u.MustChangePassword,
		AllowedProtocols: u.AllowedProtocols, SecurityStamp: ids.String(u.SecurityStamp)}
	if u.LockedUntil.Valid {
		t := u.LockedUntil.Time
		au.LockedUntil = &t
	}
	return au
}
func (p pgUsers) GetByUsername(ctx context.Context, n string) (*authn.User, error) {
	u, err := p.q.GetUserByUsername(ctx, n)
	if err != nil {
		if err == store.ErrNotFound || strings.Contains(err.Error(), "not found") {
			return nil, authn.ErrNotFound
		}
		return nil, err
	}
	return p.toUser(u), nil
}
func (p pgUsers) GetByID(ctx context.Context, id string) (*authn.User, error) {
	pid, err := ids.Parse(id)
	if err != nil {
		return nil, authn.ErrNotFound
	}
	u, err := p.q.GetUser(ctx, pid)
	if err != nil {
		return nil, authn.ErrNotFound
	}
	return p.toUser(u), nil
}
func (p pgUsers) UpdatePasswordHash(context.Context, string, string) error { return nil }
func (p pgUsers) RecordLogin(context.Context, string, time.Time) error     { return nil }

type auditWriter struct{}

func (auditWriter) Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	return writer.Write(ctx, tx, ev)
}

type world struct {
	t           *testing.T
	pool        *pgxpool.Pool
	dataDir     string
	sg          *client.Client
	prop        *provision.Propagator
	aliceID     string
	clientID    string
	proj        map[string]string // name -> project id
	keys        map[string]string // name -> storage key
	askpass     string
	lastHoldOut func() string
	throttle    *memThrottle
}

func TestSFTPGoIntegration(t *testing.T) {
	if os.Getenv("EASYFTP_TEST_SFTPGO") != "1" {
		t.Skip("EASYFTP_TEST_SFTPGO=1 not set")
	}
	for _, bin := range []string{"docker", "sftp", "curl"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not found", bin)
		}
	}
	ensureSchema(t)
	pool := storetest.Pool(t)
	ctx := context.Background()
	w := &world{t: t, pool: pool, proj: map[string]string{}, keys: map[string]string{}}
	w.seed(ctx)
	w.startSFTPGo(ctx)

	b := provision.NewBuilder(pool)
	cache := hooks.NewCredCache(0)
	w.prop = provision.New(w.sg, b, cache, provision.Config{ReconcileEvery: -1, RetryBase: 100 * time.Millisecond})
	pctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	go w.prop.Start(pctx)
	for name, id := range w.proj {
		if err := w.prop.EnsureProjectFolder(ctx, id); err != nil {
			t.Fatalf("ensure folder %s: %v", name, err)
		}
	}

	w.throttle = &memThrottle{rows: map[string]map[time.Time]int{}}
	auth := &authn.Authenticator{
		Users:    pgUsers{store.Queries(pool)},
		Hasher:   authn.NewHasher(authn.Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 4),
		Throttle: authn.NewThrottle(w.throttle),
	}

	srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", portHook), ReadHeaderTimeout: 5 * time.Second,
		Handler: hooks.New(hooks.Deps{Secret: hookSecret, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Verifier: auth, Accounts: b, Audit: auditWriter{}, DB: pool, Cache: cache})}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	w.waitSFTPGoAuth()

	t.Run("sftp view and permissions", w.testSFTP)
	t.Run("webdav", w.testWebDAV)
	t.Run("ftps", w.testFTPS)
	t.Run("denials", w.testDenials)
	t.Run("audit", w.testAudit)
	t.Run("permission change", w.testPermissionChange)
	t.Run("protocol policy change", w.testProtocolChange)
	t.Run("suspension closes live sessions", w.testSuspension)
	t.Run("reconcile closes unannounced revocation", w.testReconcile)
}
