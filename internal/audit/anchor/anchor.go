// SPDX-License-Identifier: AGPL-3.0-only

// Package anchor publishes signed checkpoints outside the database, so that
// rewriting the audit log needs more than control of the audit host.
//
// Sinks are pluggable. Two are implemented (owner decision D7 is open; "file"
// is the default):
//
//	file     appends one JSON line per checkpoint to anchors.jsonl, fsynced.
//	         The file is meant to be backed up or shipped off-host.
//	webhook  HTTP POST of the checkpoint JSON to a SIEM URL, retried with
//	         exponential backoff.
package anchor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
)

// Sink receives each signed checkpoint exactly-once-or-more. Publish must be
// idempotent in effect (a duplicate line or POST is harmless).
type Sink interface {
	// Kind names the sink ("file", "webhook"); it is the key of the receipt.
	Kind() string
	// Publish delivers c and returns a receipt reference (file offset, HTTP status...).
	Publish(ctx context.Context, c audit.Checkpoint) (ref string, err error)
}

// Line is the JSON written per checkpoint by every sink.
type Line struct {
	Type           string           `json:"type"` // "easyftp.audit.checkpoint"
	InstallationID string           `json:"installation_id,omitempty"`
	Checkpoint     audit.Checkpoint `json:"checkpoint"`
	PublishedAt    string           `json:"published_at"`
}

const lineType = "easyftp.audit.checkpoint"

func encode(installationID string, c audit.Checkpoint) ([]byte, error) {
	return json.Marshal(Line{Type: lineType, InstallationID: installationID, Checkpoint: c,
		PublishedAt: time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")})
}

// ---- file sink ----

// File appends checkpoints to a local JSONL file (mode 0600, O_APPEND, fsync).
type File struct {
	Path           string
	InstallationID string
	mu             sync.Mutex
}

func (f *File) Kind() string { return "file" }

func (f *File) Publish(_ context.Context, c audit.Checkpoint) (string, error) {
	b, err := encode(f.InstallationID, c)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o750); err != nil {
		return "", fmt.Errorf("anchor file: %w", err)
	}
	fh, err := os.OpenFile(f.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return "", fmt.Errorf("anchor file: %w", err)
	}
	defer fh.Close()
	off, err := fh.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	if _, err := fh.Write(append(b, '\n')); err != nil {
		return "", fmt.Errorf("anchor file: %w", err)
	}
	if err := fh.Sync(); err != nil {
		return "", fmt.Errorf("anchor file: fsync: %w", err)
	}
	return fmt.Sprintf("%s@%d", filepath.Base(f.Path), off), nil
}

// ReadFile parses an anchors.jsonl file. A missing file yields no checkpoints.
func ReadFile(path string) ([]audit.Checkpoint, error) {
	fh, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var out []audit.Checkpoint
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var l Line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return out, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		out = append(out, l.Checkpoint)
	}
	return out, sc.Err()
}

// ---- webhook sink ----

// Webhook POSTs each checkpoint to a SIEM endpoint.
type Webhook struct {
	URL            string
	Token          string // optional bearer token
	InstallationID string
	Retries        int           // attempts, default 5
	Backoff        time.Duration // first retry delay, doubled each time; default 1s
	Client         *http.Client  // default: 10 s timeout, no redirects
}

func (w *Webhook) Kind() string { return "webhook" }

func (w *Webhook) client() *http.Client {
	if w.Client != nil {
		return w.Client
	}
	return &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (w *Webhook) Publish(ctx context.Context, c audit.Checkpoint) (string, error) {
	u, err := url.Parse(w.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("anchor webhook: invalid URL")
	}
	body, err := encode(w.InstallationID, c)
	if err != nil {
		return "", err
	}
	attempts, backoff := w.Retries, w.Backoff
	if attempts < 1 {
		attempts = 5
	}
	if backoff <= 0 {
		backoff = time.Second
	}
	var last error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return "", errors.Join(last, ctx.Err())
			case <-time.After(backoff):
			}
			backoff *= 2
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprintf("easyftp-audit-%d-%s", c.ChainSeq, c.ChainHash))
		if w.Token != "" {
			req.Header.Set("Authorization", "Bearer "+w.Token)
		}
		resp, err := w.client().Do(req)
		if err != nil {
			last = fmt.Errorf("anchor webhook: %w", urlErrWithoutURL(err))
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			return fmt.Sprintf("http %d", resp.StatusCode), nil
		}
		last = fmt.Errorf("anchor webhook: HTTP %d", resp.StatusCode)
		if resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
			return "", last // a client error will not get better by retrying
		}
	}
	return "", last
}

// urlErrWithoutURL strips the request URL (which may embed credentials) from a transport error.
func urlErrWithoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
