// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

const testKey = "s3cr3t-api-key.admin"

func newTest(t *testing.T, h http.HandlerFunc, mod ...func(*Config)) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := Config{BaseURL: srv.URL, APIKey: testKey, Timeout: 2 * time.Second, RetryBackoff: time.Millisecond}
	for _, m := range mod {
		m(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestNewValidation(t *testing.T) {
	for _, cfg := range []Config{{BaseURL: "", APIKey: "k"}, {BaseURL: "ftp://x", APIKey: "k"}, {BaseURL: "http://x"}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("expected error for %+v", cfg)
		}
	}
}

func TestAuthHeaderAndRedaction(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(APIKeyHeader) != testKey {
			t.Errorf("missing api key header")
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected bearer auth")
		}
		writeJSON(w, 200, []Connection{})
	})
	if _, err := c.ListConnections(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := Config{BaseURL: "http://x", APIKey: testKey}
	for _, s := range []string{cfg.String(), fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, c), c.String()} {
		if strings.Contains(s, testKey) {
			t.Errorf("key leaked: %s", s)
		}
	}
}

func TestHealthz(t *testing.T) {
	var path string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = io.WriteString(w, "ok")
	})
	if err := c.Healthz(context.Background()); err != nil || path != "/healthz" {
		t.Fatalf("err=%v path=%s", err, path)
	}
	bad := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }, func(c *Config) { c.MaxRetries = -1 })
	if err := bad.Healthz(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want unavailable, got %v", err)
	}
	bad = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	if err := bad.Healthz(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("404 healthz want unavailable, got %v", err)
	}
}

func TestUsers(t *testing.T) {
	u, err := userdef.Compile(userdef.Input{UserID: "1", Username: "u-1", Status: userdef.StatusActive,
		Protocols: []userdef.Protocol{userdef.ProtoSFTP}})
	if err != nil {
		t.Fatal(err)
	}
	var gotBody userdef.User
	var gotQuery string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v2/users/u-1":
			writeJSON(w, 200, map[string]any{"id": 9, "username": "u-1", "status": 1, "home_dir": "/data/homes/empty", "extra": true})
		case r.Method == "GET" && r.URL.Path == "/api/v2/users/missing":
			writeJSON(w, 404, map[string]string{"message": "", "error": "Not Found"})
		case r.Method == "GET" && r.URL.Path == "/api/v2/users":
			q := r.URL.Query()
			if q.Get("limit") != "500" || q.Get("order") != "ASC" {
				t.Errorf("query %v", q)
			}
			writeJSON(w, 200, []map[string]any{{"username": "a"}, {"username": "b"}})
		case r.Method == "PUT" && r.URL.Path == "/api/v2/users/u-1":
			gotQuery = r.URL.RawQuery
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("content-type")
			}
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), `"password":`) {
				t.Errorf("password in PUT body")
			}
			_ = json.Unmarshal(b, &gotBody)
			writeJSON(w, 200, map[string]string{"message": "User updated"})
		case r.Method == "DELETE" && r.URL.Path == "/api/v2/users/u-1":
			writeJSON(w, 200, map[string]string{"message": "User deleted"})
		case r.Method == "DELETE" && r.URL.Path == "/api/v2/users/gone":
			writeJSON(w, 404, map[string]string{"message": "user does not exist"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}, func(c *Config) { c.MaxRetries = -1 })
	ctx := context.Background()

	got, err := c.GetUser(ctx, "u-1")
	if err != nil || got.Username != "u-1" || got.HomeDir != "/data/homes/empty" {
		t.Fatalf("GetUser %v %v", got, err)
	}
	if _, err := c.GetUser(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	list, err := c.ListUsers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListUsers %v %v", list, err)
	}
	if err := c.UpdateUser(ctx, u, true); err != nil || gotQuery != "disconnect=1" || gotBody.Username != "u-1" {
		t.Fatalf("UpdateUser %v q=%q body=%+v", err, gotQuery, gotBody)
	}
	if err := c.UpdateUser(ctx, u, false); err != nil || gotQuery != "" {
		t.Fatalf("UpdateUser no disconnect: %v q=%q", err, gotQuery)
	}
	if err := c.DeleteUser(ctx, "u-1"); err != nil {
		t.Fatal(err)
	}
	err = c.DeleteUser(ctx, "gone")
	var ae *APIError
	if !IsNotFound(err) || !errors.As(err, &ae) || ae.Message != "user does not exist" {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestListUsersPaginates(t *testing.T) {
	var calls int32
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		off := r.URL.Query().Get("offset")
		n := 500
		if off == "500" {
			n = 3
		}
		page := make([]map[string]any, n)
		for i := range page {
			page[i] = map[string]any{"username": fmt.Sprintf("u%s-%d", off, i)}
		}
		writeJSON(w, 200, page)
	})
	list, err := c.ListUsers(context.Background())
	if err != nil || len(list) != 503 || calls != 2 {
		t.Fatalf("len=%d calls=%d err=%v", len(list), calls, err)
	}
}

func TestConnections(t *testing.T) {
	var deleted []string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v2/connections":
			writeJSON(w, 200, []Connection{
				{Username: "alice", ConnectionID: "SFTP_1_1", Protocol: "SFTP", RemoteAddress: "1.2.3.4:5"},
				{Username: "bob", ConnectionID: "SFTP_2_1", Protocol: "SFTP"},
				{Username: "alice", ConnectionID: "DAV_x", Protocol: "DAV"},
			})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v2/connections/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/connections/")
			deleted = append(deleted, id)
			if id == "DAV_x" {
				writeJSON(w, 404, map[string]string{"message": "gone"})
				return
			}
			writeJSON(w, 200, map[string]string{"message": "Connection closed"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	ctx := context.Background()
	conns, err := c.ListConnections(ctx)
	if err != nil || len(conns) != 3 || conns[0].RemoteAddress != "1.2.3.4:5" {
		t.Fatalf("%v %v", conns, err)
	}
	if err := c.CloseConnection(ctx, "SFTP_1_1"); err != nil {
		t.Fatal(err)
	}
	deleted = nil
	n, err := c.CloseUserConnections(ctx, "alice")
	if err != nil || n != 1 || strings.Join(deleted, ",") != "SFTP_1_1,DAV_x" {
		t.Fatalf("n=%d err=%v deleted=%v", n, err, deleted)
	}
	// 404 on single close maps to not found
	if err := c.CloseConnection(ctx, "DAV_x"); !IsNotFound(err) {
		t.Fatalf("got %v", err)
	}
}

func TestFolders(t *testing.T) {
	store := map[string]Folder{}
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/v2/folders/")
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v2/folders":
			var f Folder
			_ = json.NewDecoder(r.Body).Decode(&f)
			if _, ok := store[f.Name]; ok {
				writeJSON(w, 409, map[string]string{"message": "exists"})
				return
			}
			store[f.Name] = f
			writeJSON(w, 201, f)
		case r.Method == "GET" && r.URL.Path == "/api/v2/folders":
			var l []Folder
			for _, f := range store {
				l = append(l, f)
			}
			writeJSON(w, 200, l)
		case r.Method == "GET":
			f, ok := store[name]
			if !ok {
				writeJSON(w, 404, map[string]string{"message": "not found"})
				return
			}
			writeJSON(w, 200, f)
		case r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/usage"):
			n := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v2/quotas/folders/"), "/usage")
			var b map[string]int64
			_ = json.NewDecoder(r.Body).Decode(&b)
			if n != "prj-1" || r.URL.Query().Get("mode") != "add" || b["used_quota_size"] != 1000 || b["used_quota_files"] != 2 {
				t.Errorf("quota call %s %v %v", n, r.URL.RawQuery, b)
			}
			writeJSON(w, 200, map[string]string{"message": "Quota updated"})
		case r.Method == "PUT":
			var f Folder
			_ = json.NewDecoder(r.Body).Decode(&f)
			store[name] = f
			writeJSON(w, 200, map[string]string{"message": "Folder updated"})
		case r.Method == "DELETE":
			if _, ok := store[name]; !ok {
				writeJSON(w, 404, map[string]string{"message": "nf"})
				return
			}
			delete(store, name)
			writeJSON(w, 200, map[string]string{"message": "Folder deleted"})
		}
	})
	ctx := context.Background()
	f := Folder{Name: "prj-1", MappedPath: "/data/projects/1/files"}
	if err := c.CreateFolder(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateFolder(ctx, f); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup create: %v", err)
	}
	got, err := c.GetFolder(ctx, "prj-1")
	if err != nil || got.MappedPath != f.MappedPath {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := c.GetFolder(ctx, "nope"); !IsNotFound(err) {
		t.Fatalf("%v", err)
	}
	if l, err := c.ListFolders(ctx); err != nil || len(l) != 1 {
		t.Fatalf("%v %v", l, err)
	}
	// EnsureFolder: existing ok, missing created, mismatch conflict.
	if created, _, err := c.EnsureFolder(ctx, "prj-1", f.MappedPath); err != nil || created {
		t.Fatalf("ensure existing: %v %v", created, err)
	}
	if created, _, err := c.EnsureFolder(ctx, "prj-2", "/data/projects/2/files"); err != nil || !created {
		t.Fatalf("ensure new: %v %v", created, err)
	}
	if _, st, err := c.EnsureFolder(ctx, "prj-1", "/other"); !errors.Is(err, ErrConflict) || st.MappedPath != f.MappedPath {
		t.Fatalf("ensure mismatch: %v %v", st, err)
	}
	if err := c.UpdateFolder(ctx, Folder{Name: "prj-2", MappedPath: "/x", Description: "d"}); err != nil || store["prj-2"].MappedPath != "/x" {
		t.Fatalf("update: %v", err)
	}
	if err := c.UpdateFolderQuotaUsage(ctx, "prj-1", QuotaAdd, 1000, 2); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteFolder(ctx, "prj-2"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteFolder(ctx, "prj-2"); !IsNotFound(err) {
		t.Fatalf("%v", err)
	}
}

func TestPathEscaping(t *testing.T) {
	var raw string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		raw = r.URL.EscapedPath()
		writeJSON(w, 200, map[string]string{})
	})
	if _, err := c.GetUser(context.Background(), "a b/c"); err != nil {
		t.Fatal(err)
	}
	if raw != "/api/v2/users/a%20b%2Fc" {
		t.Fatalf("escaped path %q", raw)
	}
}

func TestBasePathPrefix(t *testing.T) {
	var p string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p = r.URL.Path; writeJSON(w, 200, []Connection{}) }))
	defer srv.Close()
	c, _ := New(Config{BaseURL: srv.URL + "/sg/", APIKey: "k"})
	if _, err := c.ListConnections(context.Background()); err != nil || p != "/sg/api/v2/connections" {
		t.Fatalf("%v %s", err, p)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		is     error
		not    []error
	}{
		{401, ErrUnauthorized, []error{ErrNotFound, ErrUnavailable}},
		{403, ErrUnauthorized, []error{ErrNotFound}},
		{404, ErrNotFound, []error{ErrUnauthorized, ErrUnavailable}},
		{400, ErrBadRequest, []error{ErrUnavailable}},
		{409, ErrConflict, []error{ErrUnavailable}},
		{500, ErrUnavailable, []error{ErrNotFound}},
		{503, ErrUnavailable, []error{ErrUnauthorized}},
	}
	for _, tc := range cases {
		c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, tc.status, map[string]string{"message": "boom", "error": "E"})
		}, func(c *Config) { c.MaxRetries = -1 })
		err := c.DeleteUser(context.Background(), "x")
		if !errors.Is(err, tc.is) {
			t.Errorf("%d: want %v got %v", tc.status, tc.is, err)
		}
		for _, n := range tc.not {
			if errors.Is(err, n) {
				t.Errorf("%d: must not match %v", tc.status, n)
			}
		}
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != tc.status || ae.Message != "boom" {
			t.Errorf("%d: APIError %+v", tc.status, ae)
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("key in error")
		}
	}
}

func TestErrorBodyNotJSON(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, "<html>bad gateway</html>")
	}, func(c *Config) { c.MaxRetries = -1 })
	err := c.DeleteUser(context.Background(), "x")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestTransportErrorIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, _ := New(Config{BaseURL: url, APIKey: testKey, MaxRetries: -1})
	err := c.Healthz(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("key leaked")
	}
}

func TestTimeout(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}, func(c *Config) { c.Timeout = 30 * time.Millisecond; c.MaxRetries = -1 })
	start := time.Now()
	err := c.Healthz(context.Background())
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("timeout not enforced")
	}
}

func TestContextCancel(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) },
		func(c *Config) { c.MaxRetries = 5; c.RetryBackoff = time.Hour })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.ListConnections(ctx)
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("expected quick failure, got %v after %v", err, time.Since(start))
	}
}

func TestRetriesOnlyIdempotentGET(t *testing.T) {
	var gets, deletes, puts, posts int32
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			if atomic.AddInt32(&gets, 1) < 3 {
				w.WriteHeader(503)
				return
			}
			writeJSON(w, 200, []Connection{})
		case "DELETE":
			atomic.AddInt32(&deletes, 1)
			w.WriteHeader(503)
		case "PUT":
			atomic.AddInt32(&puts, 1)
			w.WriteHeader(500)
		case "POST":
			atomic.AddInt32(&posts, 1)
			w.WriteHeader(500)
		}
	}, func(c *Config) { c.MaxRetries = 2 })
	ctx := context.Background()
	if _, err := c.ListConnections(ctx); err != nil || gets != 3 {
		t.Fatalf("GET retried %d times, err=%v", gets, err)
	}
	if err := c.DeleteUser(ctx, "x"); err == nil || deletes != 1 {
		t.Fatalf("DELETE attempts=%d err=%v", deletes, err)
	}
	if err := c.UpdateUser(ctx, &userdef.User{Username: "x"}, false); err == nil || puts != 1 {
		t.Fatalf("PUT attempts=%d", puts)
	}
	if err := c.CreateFolder(ctx, Folder{Name: "f", MappedPath: "/p"}); err == nil || posts != 1 {
		t.Fatalf("POST attempts=%d", posts)
	}
}

func TestNoRetryOn4xx(t *testing.T) {
	var n int32
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&n, 1); w.WriteHeader(404) })
	if _, err := c.GetUser(context.Background(), "x"); !IsNotFound(err) || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestInvalidJSONSuccess(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "not json") },
		func(c *Config) { c.MaxRetries = -1 })
	if _, err := c.GetUser(context.Background(), "x"); err == nil {
		t.Fatal("expected error")
	}
}
