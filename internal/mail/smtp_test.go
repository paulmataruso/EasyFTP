// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"testing"
	"time"
)

var out1 = Outgoing{To: "alice@example.test", Subject: "Hello there", Text: "plain body", HTML: "<p>html body</p>"}

func TestSendPlainNone(t *testing.T) {
	f := newFakeSMTP(t, false)
	cfg := f.config(SecurityNone)
	cfg.Username, cfg.Password = "u", "p"
	if err := f.sender().Send(context.Background(), cfg, out1); err != nil {
		t.Fatal(err)
	}
	m := f.messages()
	if len(m) != 1 || m[0].To != "alice@example.test" || m[0].From != "noreply@example.test" || m[0].User != "u" || m[0].TLS {
		t.Fatalf("unexpected: %+v", m)
	}
	for _, want := range []string{"Subject: Hello there", "multipart/alternative", "text/plain", "text/html", "Auto-Submitted"} {
		if !strings.Contains(m[0].Data, want) {
			t.Errorf("missing %q in message", want)
		}
	}
}

func TestSendSTARTTLS(t *testing.T) {
	f := newFakeSMTP(t, false)
	cfg := f.config(SecurityStartTLS)
	cfg.Username, cfg.Password = "u", "p"
	if err := f.sender().Send(context.Background(), cfg, out1); err != nil {
		t.Fatal(err)
	}
	if m := f.messages(); len(m) != 1 || !m[0].TLS {
		t.Fatalf("message not received over TLS: %+v", m)
	}
}

func TestSendImplicitTLS(t *testing.T) {
	f := newFakeSMTP(t, true)
	if err := f.sender().Send(context.Background(), f.config(SecurityTLS), out1); err != nil {
		t.Fatal(err)
	}
	if m := f.messages(); len(m) != 1 || !m[0].TLS {
		t.Fatalf("message not received over TLS: %+v", m)
	}
}

func TestTLSRejectsUntrustedCertificate(t *testing.T) {
	f := newFakeSMTP(t, false)
	s := &Sender{TLSConfig: &tls.Config{}, DialTimeout: 2 * time.Second, IOTimeout: 5 * time.Second} // no custom root
	if err := s.Send(context.Background(), f.config(SecurityStartTLS), out1); err == nil {
		t.Fatal("expected certificate verification failure")
	}
	if len(f.messages()) != 0 {
		t.Fatal("message delivered despite failed TLS")
	}
}

func TestSTARTTLSNeverDowngrades(t *testing.T) {
	f := newFakeSMTP(t, false)
	f.noTLS = true
	if err := f.sender().Send(context.Background(), f.config(SecurityStartTLS), out1); err == nil {
		t.Fatal("expected failure when STARTTLS is not offered")
	}
	if len(f.messages()) != 0 {
		t.Fatal("message sent in clear text")
	}
}

func TestPermanentAndTransientClassification(t *testing.T) {
	f := newFakeSMTP(t, false)
	f.fail(1, "550 mailbox unavailable")
	var perm *PermanentError
	if err := f.sender().Send(context.Background(), f.config(SecurityNone), out1); !errors.As(err, &perm) {
		t.Fatalf("5xx should be permanent, got %v", err)
	}
	f.fail(1, "451 try again later")
	if err := f.sender().Send(context.Background(), f.config(SecurityNone), out1); err == nil || errors.As(err, &perm) {
		t.Fatalf("4xx should be transient, got %v", err)
	}
}

func TestHeaderInjectionRejected(t *testing.T) {
	f := newFakeSMTP(t, false)
	bad := out1
	bad.Subject = "Hi\r\nBcc: evil@example.test"
	var perm *PermanentError
	if err := f.sender().Send(context.Background(), f.config(SecurityNone), bad); !errors.As(err, &perm) {
		t.Fatalf("expected permanent error, got %v", err)
	}
	bad = out1
	bad.To = "a@example.test\r\nBcc: evil@example.test"
	if err := f.sender().Send(context.Background(), f.config(SecurityNone), bad); err == nil {
		t.Fatal("expected error")
	}
	if len(f.messages()) != 0 {
		t.Fatal("injected message delivered")
	}
}

func TestConnectTimeoutAndRefused(t *testing.T) {
	cfg := Config{Enabled: true, Host: "127.0.0.1", Port: 1, Security: SecurityNone, FromAddress: "a@b.test"}
	if err := (&Sender{DialTimeout: time.Second}).Send(context.Background(), cfg, out1); err == nil {
		t.Fatal("expected connection error")
	}
}

func TestSealPassword(t *testing.T) {
	s, err := SealPassword([]byte("key"), "hunter2")
	if err != nil || strings.Contains(s, "hunter2") {
		t.Fatalf("seal: %v %q", err, s)
	}
	if p, err := OpenPassword([]byte("key"), s); err != nil || p != "hunter2" {
		t.Fatalf("open: %v %q", err, p)
	}
	if _, err := OpenPassword([]byte("other"), s); err == nil {
		t.Fatal("wrong key must fail")
	}
}
