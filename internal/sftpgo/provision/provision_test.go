// SPDX-License-Identifier: AGPL-3.0-only

package provision

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestQueueRetriesUntilSuccess(t *testing.T) {
	q := newQueue(quietLog(), 2, 5*time.Millisecond, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go q.run(ctx, time.Second)
	var n atomic.Int32
	q.add("k", func(context.Context) error {
		if n.Add(1) < 4 {
			return errors.New("sftpgo down")
		}
		return nil
	})
	deadline := time.Now().Add(2 * time.Second)
	for q.pending() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if q.pending() != 0 || n.Load() != 4 {
		t.Fatalf("pending=%d attempts=%d", q.pending(), n.Load())
	}
}

func TestQueueCoalescesAndReruns(t *testing.T) {
	q := newQueue(quietLog(), 1, time.Millisecond, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go q.run(ctx, time.Second)
	var n atomic.Int32
	release := make(chan struct{})
	q.add("k", func(context.Context) error { n.Add(1); <-release; return nil })
	for n.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	q.add("k", func(context.Context) error { return nil }) // arrives while running: must re-run
	q.add("k", func(context.Context) error { return nil })
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for q.pending() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if q.pending() != 0 {
		t.Fatal("queue did not drain")
	}
}

func TestSameAccess(t *testing.T) {
	a := &userdef.User{Permissions: map[string][]string{"/": {"list"}, "/P": {"download", "list"}},
		VirtualFolders: []userdef.VirtualFolder{{Name: "prj-1", VirtualPath: "/P"}}}
	b := &userdef.User{Permissions: map[string][]string{"/": {"list"}, "/P": {"list", "download"}},
		VirtualFolders: []userdef.VirtualFolder{{Name: "prj-1", VirtualPath: "/P", QuotaSize: 5}}}
	if !sameAccess(a, b) {
		t.Fatal("order and quota must not count as drift")
	}
	b.Permissions["/P"] = []string{"list", "download", "upload"}
	if sameAccess(a, b) {
		t.Fatal("added permission is drift")
	}
	b.Permissions["/P"] = []string{"list", "download"}
	b.Permissions["/P/x"] = []string{}
	if sameAccess(a, b) {
		t.Fatal("added empty subdirectory entry is drift")
	}
}

func TestProtocolStillAllowed(t *testing.T) {
	a := &Account{Input: userdef.Input{Protocols: []userdef.Protocol{userdef.ProtoSFTP, userdef.ProtoFTPS}}}
	for proto, want := range map[string]bool{"SFTP": true, "SSH": true, "FTP": true, "DAV": false, "HTTP": false, "": false} {
		if got := protocolStillAllowed(a, proto); got != want {
			t.Errorf("%q: got %v want %v", proto, got, want)
		}
	}
}

func TestIPRules(t *testing.T) {
	pf := netip.MustParsePrefix
	a := &Account{IPAllow: []netip.Prefix{pf("10.0.0.0/8")}, IPDeny: []netip.Prefix{pf("10.1.0.0/16")}}
	for ip, want := range map[string]bool{"10.2.3.4": true, "10.1.2.3": false, "192.0.2.1": false, "": false, "garbage": false} {
		if got := a.IPAllowed(ip); got != want {
			t.Errorf("%q: got %v want %v", ip, got, want)
		}
	}
	if !(&Account{}).IPAllowed("") {
		t.Error("no rules must allow")
	}
}
