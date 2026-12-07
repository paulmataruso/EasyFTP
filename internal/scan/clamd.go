// SPDX-License-Identifier: AGPL-3.0-only

// Package scan is EasyFTP's antivirus integration: a clamd INSTREAM client, the
// scan-queue orchestration run by the worker, and the download gate that holds
// unscanned files (storage.md section 8, decision D9).
package scan

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Errors of the clamd client.
var (
	// ErrSizeLimit: clamd refused the stream (StreamMaxLength exceeded).
	ErrSizeLimit = errors.New("scan: clamd stream size limit exceeded")
	// ErrScanner: clamd answered with an ERROR line.
	ErrScanner = errors.New("scan: clamd error")
)

// Result is a scan verdict.
type Result struct {
	Infected  bool
	Signature string // set when Infected
	Raw       string // the reply line
}

// Engine scans a stream. *Client implements it; tests use fakes.
type Engine interface {
	Scan(ctx context.Context, r io.Reader) (Result, error)
	Ping(ctx context.Context) error
}

// Client talks to clamd over TCP (the "clamav" compose service, port 3310).
type Client struct {
	Addr      string        // host:port, EASYFTP_CLAMAV_ADDR
	Timeout   time.Duration // per scan, default 5 minutes
	ChunkSize int           // INSTREAM chunk size, default 64 KiB
	Dial      func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	d := c.Dial
	if d == nil {
		nd := net.Dialer{Timeout: 10 * time.Second}
		d = nd.DialContext
	}
	conn, err := d(ctx, "tcp", c.Addr)
	if err != nil {
		return nil, fmt.Errorf("scan: dial clamd: %w", err)
	}
	to := c.Timeout
	if to <= 0 {
		to = 5 * time.Minute
	}
	_ = conn.SetDeadline(time.Now().Add(to))
	return conn, nil
}

func readReply(conn net.Conn) (string, error) {
	b, err := io.ReadAll(io.LimitReader(conn, 4096))
	if err != nil && len(b) == 0 {
		return "", fmt.Errorf("scan: read clamd reply: %w", err)
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00\n")), nil
}

// Ping checks that clamd answers PONG.
func (c *Client) Ping(ctx context.Context) error {
	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("zPING\x00")); err != nil {
		return err
	}
	r, err := readReply(conn)
	if err != nil {
		return err
	}
	if r != "PONG" {
		return fmt.Errorf("scan: unexpected PING reply %q", r)
	}
	return nil
}

// Scan streams r to clamd with INSTREAM (zero-terminated command, length-prefixed
// chunks, a zero-length chunk to finish) and parses the verdict.
func (c *Client) Scan(ctx context.Context, r io.Reader) (Result, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return Result{}, fmt.Errorf("scan: send command: %w", err)
	}
	size := c.ChunkSize
	if size <= 0 {
		size = 64 << 10
	}
	buf := make([]byte, size)
	var hdr [4]byte
	var writeErr error
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			binary.BigEndian.PutUint32(hdr[:], uint32(n))
			if _, writeErr = conn.Write(hdr[:]); writeErr == nil {
				_, writeErr = conn.Write(buf[:n])
			}
			if writeErr != nil {
				break // clamd may have closed after answering (size limit): read its reply below
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return Result{}, fmt.Errorf("scan: read source: %w", rerr)
		}
	}
	if writeErr == nil {
		if _, writeErr = conn.Write([]byte{0, 0, 0, 0}); writeErr != nil {
			_ = writeErr
		}
	}
	reply, err := readReply(conn)
	if err != nil {
		if writeErr != nil {
			return Result{}, fmt.Errorf("scan: send stream: %w", writeErr)
		}
		return Result{}, err
	}
	return ParseReply(reply)
}

// ParseReply interprets a clamd reply line ("stream: OK", "stream: Sig FOUND", "... ERROR").
func ParseReply(reply string) (Result, error) {
	res := Result{Raw: reply}
	r := reply
	if i := strings.Index(r, ": "); i >= 0 && strings.HasPrefix(r, "stream") {
		r = r[i+2:]
	}
	switch {
	case r == "OK":
		return res, nil
	case strings.HasSuffix(r, " FOUND"):
		res.Infected = true
		res.Signature = strings.TrimSuffix(r, " FOUND")
		return res, nil
	case strings.Contains(r, "size limit exceeded"):
		return res, ErrSizeLimit
	case strings.HasSuffix(r, "ERROR"):
		return res, fmt.Errorf("%w: %s", ErrScanner, r)
	}
	return res, fmt.Errorf("%w: unexpected reply %q", ErrScanner, reply)
}

// EICAR is the standard antivirus test string (not malware).
var EICAR = []byte(`X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`)

var _ = bytes.NewReader
