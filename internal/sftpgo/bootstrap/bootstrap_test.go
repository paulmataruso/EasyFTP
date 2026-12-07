// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestKeyFormatAndDump(t *testing.T) {
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	id, secret, err := ParseKey(k)
	if err != nil || len(id) != 22 || len(secret) != 30 {
		t.Fatalf("ParseKey(%q): %v", k, err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 43), id + "." + secret + "x", id + ".sec ret" + secret[:22]} {
		if _, _, err := ParseKey(bad); err == nil {
			t.Errorf("ParseKey(%q) accepted", bad)
		}
	}
	raw, err := Dump(k)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("dump contains the key secret")
	}
	var d struct {
		Admins []struct {
			Username    string
			Status      int
			Permissions []string
			Filters     struct {
				AllowAPIKeyAuth bool `json:"allow_api_key_auth"`
			}
		}
		APIKeys []struct{ ID, Name, Key, Admin string } `json:"api_keys"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Admins) != 1 || d.Admins[0].Username != ServiceAdmin || d.Admins[0].Status != 1 || !d.Admins[0].Filters.AllowAPIKeyAuth {
		t.Fatalf("admins: %+v", d.Admins)
	}
	for _, p := range d.Admins[0].Permissions {
		if p == "*" || strings.Contains(p, "admin") || strings.Contains(p, "api") {
			t.Errorf("service admin has broad permission %q", p)
		}
	}
	if len(d.APIKeys) != 1 || d.APIKeys[0].ID != id || d.APIKeys[0].Admin != ServiceAdmin {
		t.Fatalf("api keys: %+v", d.APIKeys)
	}
	if bcrypt.CompareHashAndPassword([]byte(d.APIKeys[0].Key), []byte(secret)) != nil {
		t.Error("key hash is not bcrypt(secret)")
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(p, []byte("new"), 0o440, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	st, _ := os.Stat(p)
	if string(b) != "new" || st.Mode().Perm() != 0o440 {
		t.Fatalf("%q %v", b, st.Mode())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("temp file left behind: %v", ents)
	}
}

func TestCheck(t *testing.T) {
	key, _ := NewKey()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			w.WriteHeader(200)
		case r.Header.Get("X-SFTPGO-API-KEY") == key:
			_, _ = w.Write([]byte("[]"))
		default:
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"the provided api key cannot be authenticated"}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	if err := Check(ctx, srv.URL, key, time.Second); err != nil {
		t.Fatalf("valid key: %v", err)
	}
	other, _ := NewKey()
	if err := Check(ctx, srv.URL, other, time.Second); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("wrong key: %v", err)
	}
	if err := Check(ctx, srv.URL, "garbage", time.Second); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("malformed key: %v", err)
	}
	srv.Close()
	if err := Check(ctx, srv.URL, key, 1500*time.Millisecond); err == nil || errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("down server: %v", err)
	}
}
