// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// publicPrefix is the path Caddy serves the Document Server under.
const publicPrefix = "/onlyoffice/"

var errNotDocServerURL = errors.New("office: not a document server url")

// RewriteURL turns a Document Server file URL, which may carry the public
// address, into the internal one under base. Anything that is not a Document
// Server URL is refused, so a callback can never make the app fetch elsewhere.
func RewriteURL(raw, base string) (string, error) {
	base = strings.TrimRight(base, "/") + "/"
	if strings.HasPrefix(raw, base) {
		return raw, nil
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if ok && (scheme == "http" || scheme == "https") {
		if i := strings.Index(rest, "/"); i >= 0 && strings.HasPrefix(rest[i:], publicPrefix) {
			return base + rest[i+len(publicPrefix):], nil
		}
	}
	return "", errNotDocServerURL
}

// Internal implements DocServer.
func (c *Client) Internal(raw string) (string, error) { return RewriteURL(raw, c.BaseURL) }

// Client talks to the Document Server.
type Client struct {
	BaseURL string // http://documentserver
	Secret  []byte
	HTTP    *http.Client
	Poll    time.Duration // between conversion polls (default 2s)
}

func (c *Client) client() *http.Client {
	h := http.Client{}
	if c.HTTP != nil {
		h = *c.HTTP
	}
	// A redirect could lead away from the Document Server.
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &h
}

// post sends a signed JSON request and decodes the JSON answer.
func (c *Client) post(ctx context.Context, path string, body map[string]any, out any) error {
	token, err := SignJWT(c.Secret, map[string]any{"payload": body}, time.Now(), 5*time.Minute)
	if err != nil {
		return err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("office: document server %s: %s", path, res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

// ConversionError is a nonzero error code of the /converter API.
type ConversionError struct{ Code int }

func (e *ConversionError) Error() string { return fmt.Sprintf("office: conversion error %d", e.Code) }

// Permanent reports whether retrying the same input cannot help. -1 unknown,
// -2 timeout, -4 download failure, -6 and -8 (database, token) may pass later.
func (e *ConversionError) Permanent() bool {
	switch e.Code {
	case -1, -2, -4, -6, -8:
		return false
	}
	return true
}

// ConvertRequest is one document conversion.
type ConvertRequest struct {
	Key, Title, URL, From, To string
}

// Convert runs a conversion to completion (bounded by ctx) and returns the
// internal URL of the result.
func (c *Client) Convert(ctx context.Context, r ConvertRequest) (string, error) {
	body := map[string]any{"async": true, "key": r.Key, "title": r.Title, "url": r.URL, "filetype": r.From, "outputtype": r.To}
	if r.From == "csv" || r.From == "txt" {
		body["codePage"], body["delimiter"] = 65001, 4 // UTF-8, comma
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for {
		var out struct {
			Error      int    `json:"error"`
			EndConvert bool   `json:"endConvert"`
			FileURL    string `json:"fileUrl"`
		}
		if err := c.post(ctx, "/converter", body, &out); err != nil {
			return "", err
		}
		if out.Error != 0 {
			return "", &ConversionError{Code: out.Error}
		}
		if out.EndConvert {
			return RewriteURL(out.FileURL, c.BaseURL)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(poll):
		}
	}
}

// Command error codes of the CommandService.
const (
	CommandOK         = 0
	CommandUnknownKey = 1
)

// Command sends a CommandService request ("info", "forcesave", "drop") for a key
// and returns its error code.
func (c *Client) Command(ctx context.Context, command, key string) (int, error) {
	var out struct {
		Error int `json:"error"`
	}
	err := c.post(ctx, "/command", map[string]any{"c": command, "key": key}, &out)
	return out.Error, err
}

// Download opens a Document Server file (public or internal URL) and reports
// its length (-1 when unknown).
func (c *Client) Download(ctx context.Context, rawURL string) (io.ReadCloser, int64, error) {
	u, err := RewriteURL(rawURL, c.BaseURL)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	res, err := c.client().Do(req)
	if err != nil {
		return nil, 0, errors.New("office: download from the document server failed") // the URL holds an access hash
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, 0, fmt.Errorf("office: download from the document server: %s", res.Status)
	}
	return res.Body, res.ContentLength, nil
}
