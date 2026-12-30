// SPDX-License-Identifier: AGPL-3.0-only

package cadconvert

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// Server is the sidecar's HTTP API:
//
//	GET  /healthz
//	POST /convert?format=dwg|dgn   body: the drawing
//	     200 the DXF bytes
//	     413, 422 {"code": "..."}   the file cannot be converted
//	     500                        the sidecar's own trouble
type Server struct {
	Converter *Converter
	MaxInput  int64
	// After runs when a job's files are gone and before the next job starts.
	// The sidecar uses it to kill every process the converter left behind.
	After func()
	Log   *slog.Logger

	mu sync.Mutex // one conversion at a time
}

// Handler returns the sidecar's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /convert", s.convert)
	return mux
}

func (s *Server) convert(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != DWG && format != DGN {
		reply(w, http.StatusUnprocessableEntity, CodeUnsupported)
		return
	}
	maxIn := s.MaxInput
	if maxIn <= 0 {
		maxIn = DefaultMaxInput
	}
	if r.ContentLength > maxIn {
		reply(w, http.StatusRequestEntityTooLarge, CodeTooLarge)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := os.MkdirTemp(s.Converter.Scratch, "job-")
	if err != nil {
		s.internal(w, err)
		return
	}
	defer func() {
		if s.After != nil {
			s.After()
		}
		_ = os.RemoveAll(dir)
	}()

	in := filepath.Join(dir, "in."+format)
	f, err := os.OpenFile(in, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		s.internal(w, err)
		return
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, maxIn+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	if n > maxIn {
		reply(w, http.StatusRequestEntityTooLarge, CodeTooLarge)
		return
	}
	head := make([]byte, 16)
	if g, err := os.Open(in); err == nil {
		m, _ := io.ReadFull(g, head)
		head = head[:m]
		_ = g.Close()
	}
	err = Sniff(format, head)
	var out string
	if err == nil {
		out, err = s.Converter.Convert(r.Context(), format, dir)
	}
	if err != nil {
		var ce *Error
		if !errors.As(err, &ce) {
			s.internal(w, err)
			return
		}
		s.log().Warn("conversion failed", "format", format, "bytes", n, "code", ce.Code, "output", ce.Log)
		reply(w, http.StatusUnprocessableEntity, ce.Code)
		return
	}
	// Kill leftovers before reading the result, so nothing can change it.
	if s.After != nil {
		s.After()
	}
	res, err := os.Open(out)
	if err != nil {
		s.internal(w, err)
		return
	}
	defer res.Close()
	fi, err := res.Stat()
	if err != nil {
		s.internal(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	_, _ = io.Copy(w, res)
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Server) internal(w http.ResponseWriter, err error) {
	s.log().Error("conversion error", "err", err)
	reply(w, http.StatusInternalServerError, "internal_error")
}

func reply(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code})
}
