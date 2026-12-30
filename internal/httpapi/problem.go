// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

// ProblemError is returned by a handler (as the error result) to produce an
// application/problem+json response with a stable code. Anything else that a
// handler returns as an error becomes 500 internal_error without leaking the
// message. Typed 4xx response objects from the generated package may be
// returned instead when the spec lists them for the operation.
type ProblemError struct {
	Status int
	Code   string
	Title  string
	Detail string
	Errors []gen.FieldError
	// RetryAfterSeconds is set on 429 and 503.
	RetryAfterSeconds int
	Metadata          map[string]any
}

func (e *ProblemError) Error() string { return e.Code + ": " + e.Title }

var problemTitles = map[int]string{
	http.StatusBadRequest:          "Bad request",
	http.StatusNotFound:            "Not found",
	http.StatusInternalServerError: "Internal error",
	http.StatusNotImplemented:      "Not implemented",
}

// WriteProblem writes an RFC 9457 problem document.
func WriteProblem(w http.ResponseWriter, r *http.Request, p *ProblemError) {
	title := p.Title
	if title == "" {
		if title = problemTitles[p.Status]; title == "" {
			title = http.StatusText(p.Status)
		}
	}
	body := gen.Problem{
		Type:   "https://easyftp.invalid/problems/" + p.Code,
		Title:  title,
		Status: p.Status,
		Code:   p.Code,
	}
	detail := p.Detail
	if detail == "" {
		detail = problemDetail(p)
	}
	if detail != "" {
		body.Detail = &detail
	}
	if len(p.Errors) > 0 {
		body.Errors = &p.Errors
	}
	if p.Metadata != nil {
		body.Metadata = &p.Metadata
	}
	if p.RetryAfterSeconds > 0 {
		body.RetryAfterSeconds = &p.RetryAfterSeconds
	}
	if r != nil {
		inst := r.URL.Path
		body.Instance = &inst
		if id := r.Header.Get("X-Request-Id"); id != "" {
			body.RequestId = &id
		} else if id := w.Header().Get("X-Request-Id"); id != "" {
			body.RequestId = &id
		}
	}
	w.Header().Set("Content-Type", "application/problem+json")
	if p.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", itoa(p.RetryAfterSeconds))
	}
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(body)
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}

// responseError maps handler errors to problem+json (generated strict handler hook).
func (s *Server) responseError(w http.ResponseWriter, r *http.Request, err error) {
	var pe *ProblemError
	if !errors.Is(err, gen.ErrNotImplemented) {
		err = mapErr(err)
	}
	switch {
	case errors.As(err, &pe):
		WriteProblem(w, r, pe)
	case errors.Is(err, gen.ErrNotImplemented):
		WriteProblem(w, r, &ProblemError{Status: http.StatusNotImplemented, Code: "not_implemented"})
	default:
		if s.log != nil {
			s.log.Error("handler error", "method", r.Method, "path", logPath(r.URL.Path), "err", err)
		}
		WriteProblem(w, r, &ProblemError{Status: http.StatusInternalServerError, Code: "internal_error"})
	}
}

// logPath keeps signing link tokens and encrypted share ids out of the logs.
func logPath(p string) string {
	for _, pre := range []string{"/api/v1/sign/", "/api/v1/enc/"} {
		rest, ok := strings.CutPrefix(p, pre)
		if !ok {
			continue
		}
		_, tail, found := strings.Cut(rest, "/")
		if found {
			tail = "/" + tail
		}
		return pre + "***" + tail
	}
	return p
}

// requestError maps request decoding and parameter binding failures to 400.
func (s *Server) requestError(w http.ResponseWriter, r *http.Request, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		WriteProblem(w, r, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"})
		return
	}
	d := err.Error()
	if len(d) > 200 {
		d = d[:200]
	}
	WriteProblem(w, r, &ProblemError{Status: http.StatusBadRequest, Code: "validation_failed", Title: "Invalid request", Detail: strings.TrimSpace(d)})
}
