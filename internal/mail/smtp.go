// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// PermanentError marks a failure that retrying cannot fix (5xx reply, bad address, bad template).
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Outgoing is one rendered message.
type Outgoing struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Sender delivers messages over SMTP with timeouts. It is stdlib only.
type Sender struct {
	DialTimeout time.Duration // TCP connect and TLS handshake (default 10s)
	IOTimeout   time.Duration // whole SMTP conversation (default 60s)
	// TLSConfig, if set, is cloned for TLS connections (tests inject a root CA). ServerName defaults to the host.
	TLSConfig *tls.Config
	Hostname  string // EHLO name (default "localhost")
}

func (s *Sender) tlsConf(host string) *tls.Config {
	var c *tls.Config
	if s.TLSConfig != nil {
		c = s.TLSConfig.Clone()
	} else {
		c = &tls.Config{}
	}
	if c.ServerName == "" {
		c.ServerName = host
	}
	if c.MinVersion == 0 {
		c.MinVersion = tls.VersionTLS12
	}
	return c
}

// Send delivers one message. Errors are classified: *PermanentError for 5xx and invalid input.
func (s *Sender) Send(ctx context.Context, cfg Config, m Outgoing) error {
	if !cfg.Configured() {
		return errors.New("smtp not configured")
	}
	from := mail.Address{Name: cfg.FromName, Address: cfg.FromAddress}
	body, err := buildMessage(from, m)
	if err != nil {
		return &PermanentError{err}
	}
	dt, iot := s.DialTimeout, s.IOTimeout
	if dt <= 0 {
		dt = 10 * time.Second
	}
	if iot <= 0 {
		iot = 60 * time.Second
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	d := &net.Dialer{Timeout: dt}
	var conn net.Conn
	if cfg.Security == SecurityTLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: s.tlsConf(cfg.Host)}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(iot)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("smtp greeting: %w", classify(err))
	}
	defer c.Close()
	hn := s.Hostname
	if hn == "" {
		hn = "localhost"
	}
	if err := c.Hello(hn); err != nil {
		return fmt.Errorf("smtp ehlo: %w", classify(err))
	}
	if cfg.Security == SecurityStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("smtp server does not offer STARTTLS")
		}
		if err := c.StartTLS(s.tlsConf(cfg.Host)); err != nil {
			return fmt.Errorf("smtp starttls: %w", classify(err))
		}
	}
	if cfg.Username != "" {
		var a smtp.Auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if cfg.Security == SecurityNone {
			a = plainAuthInsecure{cfg.Username, cfg.Password} // the admin chose no transport security
		}
		if err := c.Auth(a); err != nil {
			return fmt.Errorf("smtp auth: %w", classify(err))
		}
	}
	if err := c.Mail(cfg.FromAddress); err != nil {
		return fmt.Errorf("smtp mail from: %w", classify(err))
	}
	if err := c.Rcpt(m.To); err != nil {
		return fmt.Errorf("smtp rcpt: %w", classify(err))
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", classify(err))
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp data end: %w", classify(err))
	}
	_ = c.Quit()
	return nil
}

// classify wraps 5xx replies as permanent.
func classify(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code >= 500 {
		return &PermanentError{err}
	}
	return err
}

type plainAuthInsecure struct{ user, pass string }

func (a plainAuthInsecure) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}
func (a plainAuthInsecure) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

func noCRLF(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("line break in header value")
	}
	return nil
}

func buildMessage(from mail.Address, m Outgoing) ([]byte, error) {
	for _, v := range []string{m.To, m.Subject, from.Address, from.Name} {
		if err := noCRLF(v); err != nil {
			return nil, err
		}
	}
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return nil, fmt.Errorf("recipient address: %w", err)
	}
	var id [12]byte
	_, _ = rand.Read(id[:])
	host := "localhost"
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		host = from.Address[i+1:]
	}
	var b bytes.Buffer
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", from.String())
	h("To", to.String())
	h("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	h("Date", time.Now().UTC().Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+host+">")
	h("MIME-Version", "1.0")
	h("Auto-Submitted", "auto-generated")
	mw := multipart.NewWriter(&b)
	h("Content-Type", "multipart/alternative; boundary="+mw.Boundary())
	b.WriteString("\r\n")
	for _, p := range []struct{ ct, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {p.ct + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		q := quotedprintable.NewWriter(pw)
		if _, err := io.WriteString(q, strings.ReplaceAll(p.body, "\r\n", "\n")); err != nil {
			return nil, err
		}
		_ = q.Close()
	}
	_ = mw.Close()
	return b.Bytes(), nil
}
