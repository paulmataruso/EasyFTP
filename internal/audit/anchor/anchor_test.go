// SPDX-License-Identifier: AGPL-3.0-only

package anchor

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
)

func cp(t *testing.T, seq int64) (audit.Checkpoint, ed25519.PublicKey) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, err := audit.SignCheckpoint(priv, seq, audit.Genesis("x"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return c, pub
}

func TestFileSinkAppendsAndReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "anchors.jsonl")
	f := &File{Path: path, InstallationID: "inst"}
	c1, pub := cp(t, 5)
	for i := 0; i < 2; i++ {
		if _, err := f.Publish(context.Background(), c1); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadFile(path)
	if err != nil || len(got) != 2 || got[1].ChainSeq != 5 || got[0].VerifySignature(pub) != nil {
		t.Fatalf("%+v %v", got, err)
	}
	if none, err := ReadFile(filepath.Join(t.TempDir(), "missing")); err != nil || none != nil {
		t.Fatal("missing file must read as empty")
	}
}

func TestWebhookRetriesThenSucceeds(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Idempotency-Key") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	c, _ := cp(t, 1)
	w := &Webhook{URL: srv.URL, Token: "tok", Retries: 5, Backoff: time.Millisecond}
	ref, err := w.Publish(context.Background(), c)
	if err != nil || ref != "http 202" || hits.Load() != 3 {
		t.Fatalf("%q %v hits=%d", ref, err, hits.Load())
	}
}

func TestWebhookGivesUpAndDoesNotRetryClientErrors(t *testing.T) {
	var hits atomic.Int32
	code := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(code) }))
	defer srv.Close()
	c, _ := cp(t, 1)
	w := &Webhook{URL: srv.URL, Retries: 3, Backoff: time.Millisecond}
	if _, err := w.Publish(context.Background(), c); err == nil || hits.Load() != 3 {
		t.Fatalf("err=%v hits=%d", err, hits.Load())
	}
	hits.Store(0)
	code = http.StatusForbidden
	if _, err := w.Publish(context.Background(), c); err == nil || hits.Load() != 1 {
		t.Fatalf("4xx must not be retried: err=%v hits=%d", err, hits.Load())
	}
	// redirects are not followed
	hits.Store(0)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, srv.URL, http.StatusFound) }))
	defer redir.Close()
	if _, err := (&Webhook{URL: redir.URL, Retries: 1}).Publish(context.Background(), c); err == nil || hits.Load() != 0 {
		t.Fatalf("redirect followed: %v %d", err, hits.Load())
	}
	if _, err := (&Webhook{URL: "ftp://x"}).Publish(context.Background(), c); err == nil {
		t.Fatal("bad URL accepted")
	}
}
