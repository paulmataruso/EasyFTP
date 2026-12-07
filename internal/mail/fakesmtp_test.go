// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// received is one message accepted by the fake server.
type received struct {
	From, To, Data string
	User           string // from AUTH PLAIN
	TLS            bool
}

// fakeSMTP implements just enough SMTP: EHLO, STARTTLS, AUTH PLAIN, MAIL, RCPT, DATA, RSET, QUIT.
type fakeSMTP struct {
	ln       net.Listener
	cert     *tls.Certificate
	CAs      *x509.CertPool
	implicit bool // wrap connections in TLS immediately
	noTLS    bool // do not advertise STARTTLS

	mu       sync.Mutex
	msgs     []received
	failNext int    // reply failCode to the next N DATA commands
	failCode string // e.g. "451 try later" or "550 no such user"
	conns    int
}

func selfSigned(t *testing.T) (*tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func newFakeSMTP(t *testing.T, implicit bool) *fakeSMTP {
	t.Helper()
	cert, pool := selfSigned(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, cert: cert, CAs: pool, implicit: implicit}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) config(sec string) Config {
	return Config{Enabled: true, Host: "127.0.0.1", Port: f.port(), Security: sec, FromAddress: "noreply@example.test", FromName: "EasyFTP"}
}

func (f *fakeSMTP) sender() *Sender {
	return &Sender{TLSConfig: &tls.Config{RootCAs: f.CAs}, DialTimeout: 2 * time.Second, IOTimeout: 5 * time.Second}
}

func (f *fakeSMTP) fail(n int, reply string) {
	f.mu.Lock()
	f.failNext, f.failCode = n, reply
	f.mu.Unlock()
}

func (f *fakeSMTP) messages() []received {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]received(nil), f.msgs...)
}

func (f *fakeSMTP) serve(raw net.Conn) {
	defer raw.Close()
	f.mu.Lock()
	f.conns++
	f.mu.Unlock()
	var conn net.Conn = raw
	isTLS := false
	if f.implicit {
		conn = tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*f.cert}})
		isTLS = true
	}
	r, w := bufio.NewReader(conn), func(s string) { fmt.Fprintf(conn, "%s\r\n", s) }
	w("220 fake ESMTP")
	var cur received
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"), strings.HasPrefix(up, "HELO"):
			w("250-fake")
			if !isTLS && !f.noTLS {
				w("250-STARTTLS")
			}
			w("250 AUTH PLAIN")
		case up == "STARTTLS":
			w("220 go ahead")
			conn = tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*f.cert}})
			r, isTLS = bufio.NewReader(conn), true
			w = func(s string) { fmt.Fprintf(conn, "%s\r\n", s) }
		case strings.HasPrefix(up, "AUTH PLAIN"):
			b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			if p := strings.Split(string(b), "\x00"); len(p) == 3 {
				cur.User = p[1]
			}
			w("235 ok")
		case strings.HasPrefix(up, "MAIL FROM:"):
			cur.From = strings.Trim(line[len("MAIL FROM:"):], "<> ")
			w("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			cur.To = strings.Trim(line[len("RCPT TO:"):], "<> ")
			w("250 ok")
		case up == "DATA":
			w("354 go")
			var sb strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				sb.WriteString(strings.TrimPrefix(l, "."))
			}
			f.mu.Lock()
			if f.failNext > 0 {
				f.failNext--
				reply := f.failCode
				f.mu.Unlock()
				w(reply)
				continue
			}
			cur.Data, cur.TLS = sb.String(), isTLS
			f.msgs = append(f.msgs, cur)
			f.mu.Unlock()
			cur = received{User: cur.User}
			w("250 queued " + strconv.Itoa(len(f.messages())))
		case up == "RSET", up == "NOOP":
			w("250 ok")
		case up == "QUIT":
			w("221 bye")
			return
		default:
			w("500 unknown")
		}
	}
}
