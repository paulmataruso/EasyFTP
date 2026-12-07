// SPDX-License-Identifier: AGPL-3.0-only

package adminboot_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/service/adminboot"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

func deps(pool *pgxpool.Pool) adminboot.Deps {
	return adminboot.Deps{DB: pool, Audit: auditlog.NewPGWriter(),
		Hasher: authn.NewHasher(authn.Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 4), Policy: authn.DefaultPolicy()}
}

func events(t *testing.T, pool *pgxpool.Pool, typ, userID string) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit.events WHERE event_type=$1 AND object_id=$2 AND source='cli'`,
		typ, ids.MustParse(userID)).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWeakPasswordOnlyInInsecureHTTPMode(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, tls string
		insecure  bool
		weakOK    bool
	}{
		{"http+insecure", "http", true, true},
		{"http without opt-in", "http", false, false},
		{"https modes", "selfsigned", true, false},
		{"acme", "acme", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := storetest.Pool(t)
			res, err := adminboot.Bootstrap(ctx, deps(pool), adminboot.Options{
				Username: "admin", Password: "admin", TLSMode: tc.tls, AllowInsecureHTTP: tc.insecure})
			if !tc.weakOK {
				if err == nil || !strings.Contains(err.Error(), "policy") {
					t.Fatalf("weak password accepted: %v", err)
				}
				if has, _ := adminboot.HasAdmin(ctx, pool); has {
					t.Fatal("admin created anyway")
				}
				return
			}
			if err != nil || !res.Created || !res.WeakAccepted {
				t.Fatalf("%+v %v", res, err)
			}
			if events(t, pool, "account.user.created", res.UserID) != 1 {
				t.Fatal("creation not audited")
			}
			// the weak-password event (catalogued name, or its fallback form)
			n := events(t, pool, "security.weak_password_bootstrap", res.UserID) + events(t, pool, "security.suspicious_activity", res.UserID)
			if n != 1 {
				t.Fatalf("weak-password audit events: %d", n)
			}
		})
	}
}

func TestStrongPasswordAnywhereAndSecondAdminRefused(t *testing.T) {
	ctx := context.Background()
	pool := storetest.Pool(t)
	d := deps(pool)
	pw := "a very long and unusual passphrase"
	res, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "Owner", Password: pw, Email: "o@example.com", TLSMode: "acme"})
	if err != nil || !res.Created || res.WeakAccepted {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "second", Password: pw + "2", TLSMode: "acme"})
	if !errors.Is(err, adminboot.ErrAdminExists) {
		t.Fatalf("second admin: %v", err)
	}
	// reset-password changes the existing admin only; weak passwords stay refused there
	if _, err = adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "owner", Password: "admin", ResetPassword: true, TLSMode: "http", AllowInsecureHTTP: true}); err == nil {
		t.Fatal("weak reset accepted")
	}
	r2, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "owner", Password: pw + "-new", ResetPassword: true, TLSMode: "acme"})
	if err != nil || r2.Created || r2.UserID != res.UserID {
		t.Fatalf("%+v %v", r2, err)
	}
	if events(t, pool, "account.user.password.reset_by_admin", res.UserID) != 1 {
		t.Fatal("reset not audited")
	}
	// reset without an admin is refused
}

func TestResetWithoutAdminRefused(t *testing.T) {
	pool := storetest.Pool(t)
	if _, err := adminboot.Bootstrap(context.Background(), deps(pool), adminboot.Options{Username: "x-admin", Password: "a very long and unusual passphrase", ResetPassword: true}); err == nil {
		t.Fatal("reset with no admin accepted")
	}
}

func TestGenerateAndAuditFailClosed(t *testing.T) {
	ctx := context.Background()
	pool := storetest.Pool(t)
	d := deps(pool)
	d.Audit = failing{}
	if _, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "admin", Generate: true}); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Fatalf("audit failure: %v", err)
	}
	if has, _ := adminboot.HasAdmin(ctx, pool); has {
		t.Fatal("admin created without its audit row")
	}
	d.Audit = auditlog.NewPGWriter()
	res, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "admin", Generate: true, TLSMode: "acme"})
	if err != nil || len(res.Password) < 20 {
		t.Fatalf("%+v %v", res, err)
	}
	var must bool
	if err := pool.QueryRow(ctx, `SELECT must_change_password FROM app.users WHERE kind='admin'`).Scan(&must); err != nil || !must {
		t.Fatalf("generated password should force a change: %v %v", must, err)
	}
	if _, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: "BAD NAME", Password: "x"}); err == nil {
		t.Fatal("bad username accepted")
	}
}

type failing struct{}

func (failing) Write(context.Context, pgx.Tx, *audit.Event) error { return errors.New("down") }
