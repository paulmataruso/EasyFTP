// SPDX-License-Identifier: AGPL-3.0-only

package cadpreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
)

// DefaultSocket is where deploy/docker-compose.yml puts the sidecar's socket.
const DefaultSocket = "/run/cadconvert/convert.sock"

// Client talks to the converter sidecar.
type Client struct{ http *http.Client }

// NewClient returns a client of the sidecar listening on the Unix socket.
func NewClient(socket string) *Client {
	return &Client{http: &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
		// The sidecar is untrusted: it must not send the worker anywhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("cadpreview: unexpected redirect") },
	}}
}

// Convert sends size bytes of src and returns the DXF stream. A file the sidecar
// cannot convert is a *cadconvert.Error; anything else may be retried.
func (c *Client) Convert(ctx context.Context, format string, src io.Reader, size int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://cadconvert/convert?format="+format, io.NopCloser(src))
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cadpreview: converter: %w", err)
	}
	if res.StatusCode == http.StatusOK {
		return res.Body, nil
	}
	defer res.Body.Close()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
	if res.StatusCode == http.StatusUnprocessableEntity || res.StatusCode == http.StatusRequestEntityTooLarge {
		// Only codes of our own reach the database and the UI.
		switch body.Code {
		case cadconvert.CodeTooLarge, cadconvert.CodeUnsupported, cadconvert.CodeDGNv8, cadconvert.CodeTimeout, cadconvert.CodeOutputTooLarge:
			return nil, &cadconvert.Error{Code: body.Code}
		}
		return nil, &cadconvert.Error{Code: cadconvert.CodeFailed}
	}
	return nil, fmt.Errorf("cadpreview: converter answered %d", res.StatusCode)
}
