// SPDX-License-Identifier: AGPL-3.0-only

// Package client is a small REST client for the SFTPGo admin API (v2.7.6).
//
// Authentication uses an API key in the X-SFTPGO-API-KEY header (verified in
// the spike, Q10; the admin profile needs allow_api_key_auth). Every call runs
// under a per-attempt context timeout. Only idempotent GETs are retried. The
// API key is never logged, never included in errors and is redacted when the
// Config is printed.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

// APIKeyHeader is the header SFTPGo reads the API key from.
const APIKeyHeader = "X-SFTPGO-API-KEY"

const (
	apiPrefix        = "/api/v2"
	maxResponseBytes = 8 << 20
	pageSize         = 500 // SFTPGo maximum
)

// Typed error sentinels; test with errors.Is.
var (
	ErrNotFound     = errors.New("sftpgo: not found")
	ErrUnauthorized = errors.New("sftpgo: unauthorized")
	ErrUnavailable  = errors.New("sftpgo: unavailable")
	ErrBadRequest   = errors.New("sftpgo: bad request")
	ErrConflict     = errors.New("sftpgo: conflict")
)

// APIError describes a failed call. It matches one of the sentinels via
// errors.Is and never contains credentials.
type APIError struct {
	Op      string // e.g. "GET /users/alice"
	Status  int    // HTTP status, 0 for transport errors
	Message string // SFTPGo "message"/"error" text when present
	Err     error  // underlying transport error, if any
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("sftpgo ")
	b.WriteString(e.Op)
	if e.Status != 0 {
		fmt.Fprintf(&b, ": HTTP %d", e.Status)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

func (e *APIError) Unwrap() error { return e.Err }

// Is maps the error to the typed sentinels.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
	case ErrBadRequest:
		return e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity
	case ErrConflict:
		return e.Status == http.StatusConflict
	case ErrUnavailable:
		return e.Status == 0 && e.Err != nil || e.Status >= 500 || e.Status == http.StatusTooManyRequests
	}
	return false
}

// IsNotFound reports whether err is a 404.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// Config configures a Client.
type Config struct {
	BaseURL      string        // e.g. http://sftpgo:8080
	APIKey       string        // secret
	HTTPClient   *http.Client  // optional; its Timeout is ignored in favour of Timeout
	Timeout      time.Duration // per attempt; default 10s
	MaxRetries   int           // extra attempts for GETs; default 2, negative = 0
	RetryBackoff time.Duration // first backoff, doubled each retry; default 200ms
}

// String redacts the API key.
func (c Config) String() string {
	return fmt.Sprintf("client.Config{BaseURL:%q APIKey:[redacted]}", c.BaseURL)
}

// GoString redacts the API key for %#v.
func (c Config) GoString() string { return c.String() }

// Client talks to the SFTPGo REST API. It is safe for concurrent use.
type Client struct {
	base    *url.URL
	key     string
	hc      *http.Client
	timeout time.Duration
	retries int
	backoff time.Duration
}

// New validates cfg and builds a Client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("sftpgo client: BaseURL must be an absolute http(s) URL")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("sftpgo client: APIKey is required")
	}
	c := &Client{base: u, key: cfg.APIKey, hc: cfg.HTTPClient, timeout: cfg.Timeout, retries: cfg.MaxRetries, backoff: cfg.RetryBackoff}
	if c.hc == nil {
		c.hc = &http.Client{}
	} else {
		cp := *c.hc
		c.hc = &cp
	}
	c.hc.Timeout = 0 // per-attempt context timeout instead
	if c.timeout <= 0 {
		c.timeout = 10 * time.Second
	}
	if c.retries == 0 {
		c.retries = 2
	} else if c.retries < 0 {
		c.retries = 0
	}
	if c.backoff <= 0 {
		c.backoff = 200 * time.Millisecond
	}
	return c, nil
}

// String never reveals the key.
func (c *Client) String() string { return "sftpgo.Client{" + c.base.Host + "}" }

type apiResponse struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

// do performs one logical call (with retries when idempotent) and decodes a
// JSON body into out when out != nil and the body is non-empty.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, root bool, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("sftpgo: encode request: %w", err)
		}
	}
	full := path
	if !root {
		full = apiPrefix + path
	}
	op := method + " " + path
	attempts := 1
	if method == http.MethodGet {
		attempts += c.retries
	}
	var lastErr error
	delay := c.backoff
	for i := 0; i < attempts; i++ {
		if i > 0 {
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return &APIError{Op: op, Err: ctx.Err()}
			case <-t.C:
			}
			delay *= 2
		}
		err := c.once(ctx, op, method, full, query, payload, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil || !retryable(err) {
			return err
		}
	}
	return lastErr
}

func retryable(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Status == 0 {
		return ae.Err != nil
	}
	return ae.Status >= 500 || ae.Status == http.StatusTooManyRequests
}

func (c *Client) once(ctx context.Context, op, method, path string, query url.Values, payload []byte, out any) error {
	actx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	u := *c.base
	u.RawPath = strings.TrimRight(u.EscapedPath(), "/") + path // path is already escaped
	if p, err := url.PathUnescape(u.RawPath); err == nil {
		u.Path = p
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(actx, method, u.String(), rdr)
	if err != nil {
		return &APIError{Op: op, Err: errors.New("build request failed")}
	}
	req.Header.Set(APIKeyHeader, c.key)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// url.Error contains the URL but never headers; unwrap to the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return &APIError{Op: op, Err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &APIError{Op: op, Status: 0, Err: fmt.Errorf("read body: %w", err)}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		ae := &APIError{Op: op, Status: resp.StatusCode}
		var r apiResponse
		if json.Unmarshal(data, &r) == nil {
			ae.Message = r.Message
			if ae.Message == "" {
				ae.Message = r.Error
			}
		}
		return ae
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return &APIError{Op: op, Status: resp.StatusCode, Message: "invalid JSON response"}
		}
	}
	return nil
}

// Healthz calls GET /healthz (unauthenticated on the server side, outside
// /api/v2). A non-2xx or transport failure yields an ErrUnavailable error.
func (c *Client) Healthz(ctx context.Context) error {
	err := c.do(ctx, http.MethodGet, "/healthz", nil, true, nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status != 0 && ae.Status < 500 && ae.Status != http.StatusTooManyRequests {
		// Non-5xx failure is still "not healthy".
		return &APIError{Op: ae.Op, Status: ae.Status, Message: ae.Message, Err: ErrUnavailable}
	}
	return err
}

// ---- users ----

// GetUser returns the stored user. ErrNotFound if absent.
func (c *Client) GetUser(ctx context.Context, username string) (*userdef.User, error) {
	var u userdef.User
	if err := c.do(ctx, http.MethodGet, "/users/"+esc(username), nil, false, nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// ListUsers returns every user, paging through the API.
func (c *Client) ListUsers(ctx context.Context) ([]userdef.User, error) {
	var all []userdef.User
	for offset := 0; ; offset += pageSize {
		var page []userdef.User
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(offset)}, "order": {"ASC"}}
		if err := c.do(ctx, http.MethodGet, "/users", q, false, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < pageSize {
			return all, nil
		}
	}
}

// UpdateUser replaces the user with the compiled definition (PUT). With
// disconnect the user's live sessions are dropped (spike Q10). ErrNotFound if
// the user does not exist. The body carries no password, so SFTPGo keeps any
// stored hash; delete the user instead when credentials must be wiped.
func (c *Client) UpdateUser(ctx context.Context, u *userdef.User, disconnect bool) error {
	var q url.Values
	if disconnect {
		q = url.Values{"disconnect": {"1"}}
	}
	return c.do(ctx, http.MethodPut, "/users/"+esc(u.Username), q, false, u, nil)
}

// DeleteUser removes the user and drops its sessions immediately (spike Q10).
// ErrNotFound if absent; callers that treat that as success can use IsNotFound.
func (c *Client) DeleteUser(ctx context.Context, username string) error {
	return c.do(ctx, http.MethodDelete, "/users/"+esc(username), nil, false, nil, nil)
}

// ---- connections ----

// Connection is an active SFTPGo session.
type Connection struct {
	Username       string `json:"username"`
	ConnectionID   string `json:"connection_id"`
	ClientVersion  string `json:"client_version"`
	RemoteAddress  string `json:"remote_address"`
	ConnectionTime int64  `json:"connection_time"` // unix ms
	LastActivity   int64  `json:"last_activity"`   // unix ms
	Protocol       string `json:"protocol"`
	// ActiveTransfers are the transfers in flight on this connection.
	ActiveTransfers []ActiveTransfer `json:"active_transfers"`
}

// ActiveTransfer is one in-flight transfer of a connection.
type ActiveTransfer struct {
	OperationType string `json:"operation_type"` // upload | download
	StartTime     int64  `json:"start_time"`     // unix ms
	Size          int64  `json:"size"`
	VirtualPath   string `json:"path"`
}

// ListConnections returns the active connections.
func (c *Client) ListConnections(ctx context.Context) ([]Connection, error) {
	var out []Connection
	if err := c.do(ctx, http.MethodGet, "/connections", nil, false, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CloseConnection closes one session by id. ErrNotFound if it already ended.
func (c *Client) CloseConnection(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/connections/"+esc(id), nil, false, nil, nil)
}

// CloseUserConnections closes every active connection of username and returns
// how many were closed. Connections that vanish meanwhile are not errors.
func (c *Client) CloseUserConnections(ctx context.Context, username string) (int, error) {
	conns, err := c.ListConnections(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, cn := range conns {
		if cn.Username != username {
			continue
		}
		switch err := c.CloseConnection(ctx, cn.ConnectionID); {
		case err == nil:
			n++
		case IsNotFound(err):
		case firstErr == nil:
			firstErr = err
		}
	}
	return n, firstErr
}

// ---- folders ----

// Folder is an SFTPGo virtual folder object.
type Folder struct {
	Name            string `json:"name"`
	MappedPath      string `json:"mapped_path"`
	Description     string `json:"description,omitempty"`
	UsedQuotaSize   int64  `json:"used_quota_size,omitempty"`
	UsedQuotaFiles  int32  `json:"used_quota_files,omitempty"`
	LastQuotaUpdate int64  `json:"last_quota_update,omitempty"`
}

// GetFolder returns a folder object. ErrNotFound if absent.
func (c *Client) GetFolder(ctx context.Context, name string) (*Folder, error) {
	var f Folder
	if err := c.do(ctx, http.MethodGet, "/folders/"+esc(name), nil, false, nil, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// ListFolders returns every folder object.
func (c *Client) ListFolders(ctx context.Context) ([]Folder, error) {
	var all []Folder
	for offset := 0; ; offset += pageSize {
		var page []Folder
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(offset)}, "order": {"ASC"}}
		if err := c.do(ctx, http.MethodGet, "/folders", q, false, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < pageSize {
			return all, nil
		}
	}
}

// CreateFolder creates a folder object (POST). Existing names yield an error.
func (c *Client) CreateFolder(ctx context.Context, f Folder) error {
	body := struct {
		Name        string `json:"name"`
		MappedPath  string `json:"mapped_path"`
		Description string `json:"description,omitempty"`
	}{f.Name, f.MappedPath, f.Description}
	return c.do(ctx, http.MethodPost, "/folders", nil, false, body, nil)
}

// UpdateFolder updates a folder object (PUT). EasyFTP never changes
// mapped_path of an existing project folder; this exists for repair.
func (c *Client) UpdateFolder(ctx context.Context, f Folder) error {
	body := struct {
		Name        string `json:"name"`
		MappedPath  string `json:"mapped_path"`
		Description string `json:"description,omitempty"`
	}{f.Name, f.MappedPath, f.Description}
	return c.do(ctx, http.MethodPut, "/folders/"+esc(f.Name), nil, false, body, nil)
}

// DeleteFolder removes a folder object. ErrNotFound if absent.
func (c *Client) DeleteFolder(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/folders/"+esc(name), nil, false, nil, nil)
}

// EnsureFolder makes sure the folder object exists with the wanted mapped
// path: it creates a missing object and returns created=true. If an object
// exists with a different mapped_path it is left untouched (SFTPGo keeps the
// stored one, spike Q1) and the stored object is returned together with
// ErrConflict so the caller can raise drift.
func (c *Client) EnsureFolder(ctx context.Context, name, mappedPath string) (created bool, stored *Folder, err error) {
	f, err := c.GetFolder(ctx, name)
	switch {
	case err == nil:
		if f.MappedPath != mappedPath {
			return false, f, &APIError{Op: "ensure folder " + name, Status: http.StatusConflict,
				Message: fmt.Sprintf("mapped_path is %q, want %q", f.MappedPath, mappedPath)}
		}
		return false, f, nil
	case !IsNotFound(err):
		return false, nil, err
	}
	if err := c.CreateFolder(ctx, Folder{Name: name, MappedPath: mappedPath}); err != nil {
		return false, nil, err
	}
	return true, &Folder{Name: name, MappedPath: mappedPath}, nil
}

// QuotaMode selects how a folder quota usage update is applied.
type QuotaMode string

// Quota modes of PUT /quotas/folders/{name}/usage (spike Q10).
const (
	QuotaAdd   QuotaMode = "add"
	QuotaReset QuotaMode = "reset"
)

// UpdateFolderQuotaUsage adds to or resets the folder's used quota.
func (c *Client) UpdateFolderQuotaUsage(ctx context.Context, name string, mode QuotaMode, size int64, files int32) error {
	body := struct {
		Size  int64 `json:"used_quota_size"`
		Files int32 `json:"used_quota_files"`
	}{size, files}
	return c.do(ctx, http.MethodPut, "/quotas/folders/"+esc(name)+"/usage",
		url.Values{"mode": {string(mode)}}, false, body, nil)
}

func esc(s string) string { return url.PathEscape(s) }
