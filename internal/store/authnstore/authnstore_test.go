// SPDX-License-Identifier: AGPL-3.0-only

package authnstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authnstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

func TestStoresWithAuthnCore(t *testing.T) {
	ctx := context.Background()
	pool := storetest.Pool(t)
	hasher := authn.NewHasher(authn.Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 4)
	hash, _ := hasher.Hash(ctx, "a long enough passphrase")
	uid := ids.NewUUID()
	if _, err := store.Queries(pool).CreateUser(ctx, sqlc.CreateUserParams{
		ID: uid, Kind: "admin", Username: "root", Email: pgtype.Text{String: "root@example.com", Valid: true}, DisplayName: "Root",
		Status: "active", PasswordHash: pgtype.Text{String: hash, Valid: true}, AllowedProtocols: []string{"sftp"}, SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}

	users := authnstore.NewUsers(pool)
	sessions := authnstore.NewSessions(pool)
	th := authn.NewThrottle(authnstore.NewThrottle(pool))
	sm := authn.NewSessionManager(sessions, users)
	a := &authn.Authenticator{Users: users, Hasher: hasher, Throttle: th, Sessions: sm}
	meta := authn.Meta{IP: "198.51.100.4", UserAgent: "test", Channel: authn.ChannelWeb}

	// user lookups: username and email, miss is authn.ErrNotFound
	u, err := users.GetByUsername(ctx, "root")
	if err != nil || u.Email != "root@example.com" || u.PasswordHash == "" || len(u.AllowedProtocols) != 1 {
		t.Fatalf("%+v %v", u, err)
	}
	if byMail, err := users.GetByUsername(ctx, "root@example.com"); err != nil || byMail.ID != u.ID {
		t.Fatalf("email lookup: %v", err)
	}
	if _, err := users.GetByUsername(ctx, "nobody"); !errors.Is(err, authn.ErrNotFound) {
		t.Fatalf("miss: %v", err)
	}
	if _, err := users.GetByID(ctx, "not-a-uuid"); !errors.Is(err, authn.ErrNotFound) {
		t.Fatalf("bad id: %v", err)
	}

	// login -> session round trip
	res, err := a.Login(ctx, "ROOT", "a long enough passphrase", meta)
	if err != nil {
		t.Fatal(err)
	}
	s, vu, err := sm.Validate(ctx, res.Token)
	if err != nil || s.ID != res.Session.ID || vu.ID != u.ID || s.IP != meta.IP {
		t.Fatalf("validate: %v %+v", err, s)
	}
	if list, _ := sessions.ListForUser(ctx, u.ID); len(list) != 1 {
		t.Fatalf("list: %d", len(list))
	}
	if _, _, err := sm.Validate(ctx, "garbage"); !errors.Is(err, authn.ErrNoSession) {
		t.Fatalf("garbage: %v", err)
	}
	// rotation, other-session revocation, logout
	tok2, s2, err := sm.Rotate(ctx, s, vu, meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sm.Validate(ctx, res.Token); !errors.Is(err, authn.ErrNoSession) {
		t.Fatalf("old token after rotate: %v", err)
	}
	if n, err := sm.RevokeAllExcept(ctx, u.ID, authn.RevokePassword, s2.ID); err != nil || n != 0 {
		t.Fatalf("revoke except: %d %v", n, err)
	}
	if err := sm.Logout(ctx, s2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sm.Validate(ctx, tok2); !errors.Is(err, authn.ErrNoSession) {
		t.Fatalf("after logout: %v", err)
	}
	// a stamp change kills sessions
	tok3, s3, _ := sm.Create(ctx, vu, meta)
	if _, err := store.Queries(pool).SetUserPassword(ctx, sqlc.SetUserPasswordParams{
		ID: ids.MustParse(u.ID), PasswordHash: pgtype.Text{String: hash, Valid: true}, SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sm.Validate(ctx, tok3); err == nil {
		t.Fatal("session survived a stamp change")
	}
	_ = s3

	// throttle: failures counted, locked, reset by Unlock
	for i := 0; i < 20; i++ {
		_, _ = a.Verify(ctx, "root", "wrong", meta)
	}
	if _, err := a.Verify(ctx, "root", "a long enough passphrase", meta); !errors.Is(err, authn.ErrLockedOut) {
		t.Fatalf("expected lockout, got %v", err)
	}
	var le *authn.LockedError
	if err := errAs(a.Verify(ctx, "root", "x", meta)); !errors.As(err, &le) || le.RetryAfter <= 0 {
		t.Fatalf("retry-after: %v", err)
	}
	if err := th.Unlock(ctx, "root"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Verify(ctx, "root", "a long enough passphrase", authn.Meta{IP: "198.51.100.5", Channel: authn.ChannelWeb}); err != nil {
		t.Fatalf("after unlock (other ip): %v", err)
	}
	if err := authnstore.NewThrottle(pool).Prune(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func errAs(_ *authn.User, err error) error { return err }

func TestTokenStoreSingleUse(t *testing.T) {
	ctx := context.Background()
	pool := storetest.Pool(t)
	uid := ids.NewUUID()
	if _, err := store.Queries(pool).CreateUser(ctx, sqlc.CreateUserParams{
		ID: uid, Kind: "admin", Username: "root", DisplayName: "Root", Status: "invited", AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	ts := authn.NewTokenService(authnstore.NewTokens(pool))
	raw, _, err := ts.Issue(ctx, ids.String(uid), authn.PurposeInvite)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ts.Peek(ctx, authn.PurposeInvite, raw); err != nil || got != ids.String(uid) {
		t.Fatalf("peek: %v", err)
	}
	if _, err := ts.Peek(ctx, authn.PurposePasswordReset, raw); !errors.Is(err, authn.ErrInvalidToken) {
		t.Fatalf("wrong purpose: %v", err)
	}
	if _, err := ts.Consume(ctx, authn.PurposeInvite, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Consume(ctx, authn.PurposeInvite, raw); !errors.Is(err, authn.ErrInvalidToken) {
		t.Fatalf("second consume: %v", err)
	}
	// reissue invalidates the previous token
	r1, _, _ := ts.Issue(ctx, ids.String(uid), authn.PurposePasswordReset)
	r2, _, _ := ts.Issue(ctx, ids.String(uid), authn.PurposePasswordReset)
	if _, err := ts.Peek(ctx, authn.PurposePasswordReset, r1); !errors.Is(err, authn.ErrInvalidToken) {
		t.Fatalf("old token still valid: %v", err)
	}
	if _, err := ts.Peek(ctx, authn.PurposePasswordReset, r2); err != nil {
		t.Fatal(err)
	}
}
