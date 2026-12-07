// SPDX-License-Identifier: AGPL-3.0-only

// Package tusd is a small, dependency-free implementation of the tus 1.0.0
// resumable upload protocol (core plus the creation, creation-with-upload,
// termination, expiration and checksum extensions) over a directory of
// staging files.
//
// It is protocol only. Authentication, authorisation, quota, audit and the
// final move into the project tree are the Hooks of the embedding application
// (internal/httpapi h_uploads.go). The data file of upload ID is <Dir>/<ID>
// and its metadata sidecar is <Dir>/<ID>.info (JSON). The offset of an upload
// is always the size of the data file, so a PATCH that dies mid-body keeps
// what arrived and the client resumes from HEAD.
//
// Why not github.com/tus/tusd/v2: tusd brings its own hook model, store
// abstraction, lock and metrics plumbing and a large transitive dependency
// tree. EasyFTP needs fail-closed hooks that run inside its own request
// pipeline (session, CSRF, problem+json errors, audit transactions), a
// staging file that the storage core can rename atomically, and a purge job.
// The protocol is about 500 lines; owning it keeps the security-relevant
// behaviour (owner binding, no path from client input, fixed file names)
// reviewable and the dependency graph unchanged.
package tusd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Version is the only supported protocol version.
const Version = "1.0.0"

// Extensions advertised in Tus-Extension.
const Extensions = "creation,creation-with-upload,termination,expiration,checksum"

// Upload is the state of one upload, persisted as <ID>.info.
type Upload struct {
	ID      string            `json:"id"`
	Length  int64             `json:"length"`
	Meta    map[string]string `json:"meta"`    // decoded Upload-Metadata (untrusted)
	Owner   string            `json:"owner"`   // set by Hooks.Create; binds the upload to a principal
	Extra   map[string]string `json:"extra"`   // application state, set by Hooks.Create
	Created time.Time         `json:"created"` // creation time
}

// Error is a protocol-level failure the hooks may return; the handler hands
// every error to WriteError, which decides the response.
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string { return fmt.Sprintf("tus %d %s: %s", e.Status, e.Code, e.Msg) }

// Hooks connects the protocol to the application. Every hook that returns an
// error aborts the request; Create and Access are fail closed.
type Hooks interface {
	// Create validates a creation request (session, authz, quota, names) and
	// fills up.Owner and up.Extra. It runs before any file exists.
	Create(r *http.Request, up *Upload) error
	// Access checks that the caller may use an existing upload (owner binding).
	// A denial must look like a missing upload (404).
	Access(r *http.Request, up *Upload) error
	// Progress is told the new offset after a PATCH (also after a partial one).
	Progress(r *http.Request, up *Upload, offset int64)
	// Finish runs when the last byte arrived, with the data file path. A nil
	// error means the application consumed (moved) the file. On error, keep
	// reports a transient failure: the staging file stays so that a PATCH
	// without a body retries the finish; otherwise the upload is dropped.
	Finish(r *http.Request, up *Upload, dataPath string) (keep bool, err error)
	// Terminate runs for a client DELETE before the files are removed.
	Terminate(r *http.Request, up *Upload, offset int64) error
}

// Handler serves the tus endpoint mounted at Base (for example "/uploads/").
type Handler struct {
	Dir   string // staging directory (must exist or be creatable)
	Base  string // URL prefix, with leading and trailing slash
	Hooks Hooks
	// WriteError renders an error response (the application uses problem+json).
	WriteError func(w http.ResponseWriter, r *http.Request, err error)
	// Expiry is how long an idle upload lives (Upload-Expires); 0 disables the header.
	Expiry time.Duration
	// MaxSize is advertised in Tus-Max-Size when positive (enforced by Hooks.Create).
	MaxSize int64
	Now     func() time.Time
}

var idRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether s looks like an upload id (a lowercase UUID).
func ValidID(s string) bool { return idRe.MatchString(s) }

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// locks serialises writers of one upload across handler instances (the purge
// job builds its own Handler). Keyed by the absolute data file path.
var locks sync.Map // string -> *sync.Mutex

func lockFor(path string) *sync.Mutex {
	m, _ := locks.LoadOrStore(path, new(sync.Mutex))
	return m.(*sync.Mutex)
}

var errLocked = &Error{Status: 423, Code: "upload_locked", Msg: "another request is writing to this upload"}

func (h *Handler) dataPath(id string) string { return filepath.Join(h.Dir, id) }
func (h *Handler) infoPath(id string) string { return filepath.Join(h.Dir, id+".info") }

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hd := w.Header()
	hd.Set("Tus-Resumable", Version)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	rest := strings.TrimPrefix(r.URL.Path, h.Base)
	if rest == r.URL.Path {
		h.WriteError(w, r, &Error{Status: 404, Code: "not_found"})
		return
	}
	if r.Method == http.MethodOptions {
		hd.Set("Tus-Version", Version)
		hd.Set("Tus-Extension", Extensions)
		hd.Set("Tus-Checksum-Algorithm", "sha256")
		if h.MaxSize > 0 {
			hd.Set("Tus-Max-Size", strconv.FormatInt(h.MaxSize, 10))
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Method override is not supported. Version negotiation (HEAD excepted per spec).
	if r.Method != http.MethodHead && r.Header.Get("Tus-Resumable") != Version {
		hd.Set("Tus-Version", Version)
		h.WriteError(w, r, &Error{Status: http.StatusPreconditionFailed, Code: "tus_version", Msg: "Tus-Resumable must be " + Version})
		return
	}
	if rest == "" {
		if r.Method != http.MethodPost {
			hd.Set("Allow", "POST, OPTIONS")
			h.WriteError(w, r, &Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed"})
			return
		}
		h.create(w, r)
		return
	}
	if !ValidID(rest) {
		h.WriteError(w, r, &Error{Status: 404, Code: "not_found"})
		return
	}
	switch r.Method {
	case http.MethodHead:
		h.head(w, r, rest)
	case http.MethodPatch:
		h.patch(w, r, rest)
	case http.MethodDelete:
		h.terminate(w, r, rest)
	default:
		hd.Set("Allow", "HEAD, PATCH, DELETE, OPTIONS")
		h.WriteError(w, r, &Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed"})
	}
}

// ParseMetadata decodes an Upload-Metadata header ("key base64,key2 base64").
func ParseMetadata(v string) (map[string]string, error) {
	out := map[string]string{}
	if strings.TrimSpace(v) == "" {
		return out, nil
	}
	if len(v) > 16<<10 {
		return nil, errors.New("metadata too large")
	}
	for _, pair := range strings.Split(v, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		k, enc, _ := strings.Cut(pair, " ")
		if k == "" || len(k) > 64 || strings.ContainsAny(k, " ,") {
			return nil, errors.New("bad metadata key")
		}
		var val []byte
		if enc != "" {
			var err error
			if val, err = base64.StdEncoding.DecodeString(strings.TrimSpace(enc)); err != nil {
				if val, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(enc)); err != nil {
					return nil, errors.New("bad metadata value")
				}
			}
		}
		if _, dup := out[k]; dup {
			return nil, errors.New("duplicate metadata key")
		}
		if len(out) >= 32 {
			return nil, errors.New("too many metadata keys")
		}
		out[k] = string(val)
	}
	return out, nil
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upload-Defer-Length") != "" {
		h.WriteError(w, r, &Error{Status: 400, Code: "validation_failed", Msg: "Upload-Defer-Length is not supported"})
		return
	}
	length, err := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
	if err != nil || length < 0 {
		h.WriteError(w, r, &Error{Status: 400, Code: "validation_failed", Msg: "Upload-Length is required"})
		return
	}
	meta, err := ParseMetadata(r.Header.Get("Upload-Metadata"))
	if err != nil {
		h.WriteError(w, r, &Error{Status: 400, Code: "validation_failed", Msg: err.Error()})
		return
	}
	up := &Upload{ID: uuid.Must(uuid.NewV7()).String(), Length: length, Meta: meta, Extra: map[string]string{}, Created: h.now().UTC()}
	if err := h.Hooks.Create(r, up); err != nil {
		h.WriteError(w, r, err)
		return
	}
	if err := os.MkdirAll(h.Dir, 0o750); err != nil {
		h.WriteError(w, r, err)
		return
	}
	f, err := os.OpenFile(h.dataPath(up.ID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	_ = f.Close()
	if err := h.writeInfo(up); err != nil {
		_ = os.Remove(h.dataPath(up.ID))
		h.WriteError(w, r, err)
		return
	}
	loc := h.Base + up.ID
	w.Header().Set("Location", loc)
	// creation-with-upload: a body with the offset content type is the first chunk.
	if r.ContentLength != 0 && r.Header.Get("Content-Type") == "application/offset+octet-stream" {
		off, err := h.appendBody(w, r, up, 0)
		if err != nil {
			// The upload exists; the client resumes from HEAD. Report the failure.
			h.WriteError(w, r, err)
			return
		}
		w.Header().Set("Upload-Offset", strconv.FormatInt(off, 10))
		h.setExpires(w, up)
		w.WriteHeader(http.StatusCreated)
		return
	}
	if length == 0 { // nothing to wait for: an empty file completes at creation
		if err := h.finish(r, up); err != nil {
			h.WriteError(w, r, err)
			return
		}
	}
	w.Header().Set("Upload-Offset", "0")
	h.setExpires(w, up)
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) head(w http.ResponseWriter, r *http.Request, id string) {
	up, off, err := h.load(r, id)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(off, 10))
	w.Header().Set("Upload-Length", strconv.FormatInt(up.Length, 10))
	h.setExpires(w, up)
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, id string) {
	if ct := r.Header.Get("Content-Type"); ct != "application/offset+octet-stream" {
		h.WriteError(w, r, &Error{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Msg: "Content-Type must be application/offset+octet-stream"})
		return
	}
	up, _, err := h.load(r, id)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	var off int64
	want, perr := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if perr != nil || want < 0 {
		h.WriteError(w, r, &Error{Status: 400, Code: "validation_failed", Msg: "Upload-Offset is required"})
		return
	}
	mu := lockFor(h.dataPath(id))
	if !mu.TryLock() {
		h.WriteError(w, r, errLocked)
		return
	}
	defer mu.Unlock()
	// Re-read the offset under the lock.
	if st, err := os.Stat(h.dataPath(id)); err == nil {
		off = st.Size()
	} else {
		h.WriteError(w, r, &Error{Status: 404, Code: "not_found"})
		return
	}
	if want != off {
		h.WriteError(w, r, &Error{Status: http.StatusConflict, Code: "offset_mismatch", Msg: "Upload-Offset does not match the server offset " + strconv.FormatInt(off, 10)})
		return
	}
	newOff, err := h.appendLocked(w, r, up, off)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(newOff, 10))
	h.setExpires(w, up)
	w.WriteHeader(http.StatusNoContent)
}

// appendBody takes the upload lock, then appends (creation-with-upload).
func (h *Handler) appendBody(w http.ResponseWriter, r *http.Request, up *Upload, off int64) (int64, error) {
	mu := lockFor(h.dataPath(up.ID))
	if !mu.TryLock() {
		return off, errLocked
	}
	defer mu.Unlock()
	return h.appendLocked(w, r, up, off)
}

// appendLocked streams the request body into the data file at off (the file
// size), verifies the optional chunk checksum, reports progress and, when the
// upload is complete, finishes it. The caller holds the upload lock.
func (h *Handler) appendLocked(w http.ResponseWriter, r *http.Request, up *Upload, off int64) (int64, error) {
	if off == up.Length { // retry of a failed finish: no body expected
		if r.ContentLength > 0 {
			return off, &Error{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large", Msg: "the upload is already complete"}
		}
		return off, h.finish(r, up)
	}
	var wantSum []byte
	if hdr := r.Header.Get("Upload-Checksum"); hdr != "" {
		alg, b64, _ := strings.Cut(hdr, " ")
		if alg != "sha256" {
			return off, &Error{Status: 400, Code: "validation_failed", Msg: "unsupported checksum algorithm"}
		}
		sum, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil || len(sum) != sha256.Size {
			return off, &Error{Status: 400, Code: "validation_failed", Msg: "bad Upload-Checksum"}
		}
		wantSum = sum
	}
	if r.ContentLength > 0 && off+r.ContentLength > up.Length {
		return off, &Error{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large", Msg: "the chunk goes beyond the declared Upload-Length"}
	}
	f, err := os.OpenFile(h.dataPath(up.ID), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return off, &Error{Status: 404, Code: "not_found"}
	}
	remaining := up.Length - off
	hash := sha256.New()
	// Read one byte more than allowed to detect a body past Upload-Length.
	rb := &readErr{r: r.Body}
	src := io.LimitReader(rb, remaining+1)
	n, cerr := io.Copy(io.MultiWriter(f, hash), src)
	if rb.err != nil && cerr != nil {
		cerr = &Error{Status: http.StatusBadRequest, Code: "upload_interrupted", Msg: "the request body ended early"}
	}
	if serr := f.Sync(); serr != nil && cerr == nil {
		cerr = serr
	}
	if clerr := f.Close(); clerr != nil && cerr == nil {
		cerr = clerr
	}
	if n > remaining {
		_ = os.Truncate(h.dataPath(up.ID), off)
		return off, &Error{Status: http.StatusRequestEntityTooLarge, Code: "file_too_large", Msg: "the chunk goes beyond the declared Upload-Length"}
	}
	if wantSum != nil && cerr == nil {
		if string(hash.Sum(nil)) != string(wantSum) {
			_ = os.Truncate(h.dataPath(up.ID), off)
			return off, &Error{Status: 460, Code: "checksum_mismatch", Msg: "the chunk checksum does not match"}
		}
	}
	newOff := off + n
	h.Hooks.Progress(r, up, newOff)
	if cerr != nil {
		// Client went away or I/O failed: keep what arrived, the client resumes via HEAD.
		return newOff, cerr
	}
	if newOff == up.Length {
		if err := h.finish(r, up); err != nil {
			return newOff, err
		}
	}
	return newOff, nil
}

// readErr remembers a failure of the request body (client gone), to tell it
// apart from a failure to write the staging file.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// finish hands a complete upload to the application and cleans up.
func (h *Handler) finish(r *http.Request, up *Upload) error {
	keep, err := h.Hooks.Finish(r, up, h.dataPath(up.ID))
	if err == nil || !keep {
		h.remove(up.ID)
	}
	return err
}

func (h *Handler) terminate(w http.ResponseWriter, r *http.Request, id string) {
	up, off, err := h.load(r, id)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	mu := lockFor(h.dataPath(id))
	if !mu.TryLock() {
		h.WriteError(w, r, errLocked)
		return
	}
	defer mu.Unlock()
	if st, err := os.Stat(h.dataPath(id)); err == nil {
		off = st.Size()
	}
	if err := h.Hooks.Terminate(r, up, off); err != nil {
		h.WriteError(w, r, err)
		return
	}
	h.remove(id)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) remove(id string) {
	_ = os.Remove(h.dataPath(id))
	_ = os.Remove(h.infoPath(id))
}

// Remove deletes an upload's files (used by the application after a failure it handled itself).
func (h *Handler) Remove(id string) {
	if ValidID(id) {
		h.remove(id)
	}
}

func (h *Handler) setExpires(w http.ResponseWriter, up *Upload) {
	if h.Expiry <= 0 {
		return
	}
	act := h.activity(up.ID, up.Created)
	w.Header().Set("Upload-Expires", act.Add(h.Expiry).UTC().Format(http.TimeFormat))
}

// activity is the last time the upload was written to.
func (h *Handler) activity(id string, fallback time.Time) time.Time {
	if st, err := os.Stat(h.dataPath(id)); err == nil && st.ModTime().After(fallback) {
		return st.ModTime()
	}
	return fallback
}

// load reads the sidecar, runs the owner check and returns the offset.
func (h *Handler) load(r *http.Request, id string) (*Upload, int64, error) {
	up, err := h.readInfo(id)
	if err != nil {
		return nil, 0, &Error{Status: 404, Code: "not_found"}
	}
	if err := h.Hooks.Access(r, up); err != nil {
		return nil, 0, err
	}
	st, err := os.Stat(h.dataPath(id))
	if err != nil {
		return nil, 0, &Error{Status: 404, Code: "not_found"}
	}
	return up, st.Size(), nil
}

func (h *Handler) readInfo(id string) (*Upload, error) {
	b, err := os.ReadFile(h.infoPath(id))
	if err != nil {
		return nil, err
	}
	up := &Upload{}
	if err := json.Unmarshal(b, up); err != nil {
		return nil, err
	}
	if up.ID != id {
		return nil, errors.New("tusd: info id mismatch")
	}
	return up, nil
}

// writeInfo stores the sidecar atomically.
func (h *Handler) writeInfo(up *Upload) error {
	b, err := json.Marshal(up)
	if err != nil {
		return err
	}
	tmp := h.infoPath(up.ID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, h.infoPath(up.ID))
}

// Info is what PurgeIdle reports to its callback.
type Info struct {
	Upload *Upload // nil for an orphan data file without a sidecar
	ID     string
	Offset int64
	Last   time.Time
}

// PurgeIdle removes uploads with no write for at least olderThan (storage.md
// section 5.3). For each upload with a sidecar, onAbandoned runs first (audit
// and transfer row); if it fails the upload is kept for the next run. Orphan
// data or sidecar files (no counterpart) older than the cutoff are removed
// silently. Uploads currently being written (locked) are skipped.
func (h *Handler) PurgeIdle(ctx context.Context, olderThan time.Duration, onAbandoned func(context.Context, Info) error) (int, error) {
	ents, err := os.ReadDir(h.Dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := h.now().Add(-olderThan)
	seen := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		id := strings.TrimSuffix(strings.TrimSuffix(name, ".tmp"), ".info")
		if ValidID(id) {
			seen[id] = true
		}
	}
	purged := 0
	var firstErr error
	for id := range seen {
		if err := ctx.Err(); err != nil {
			return purged, err
		}
		dp, ip := h.dataPath(id), h.infoPath(id)
		var last time.Time
		var size int64
		hasData := false
		if st, err := os.Stat(dp); err == nil {
			last, size, hasData = st.ModTime(), st.Size(), true
		}
		hasInfo := false
		if st, err := os.Stat(ip); err == nil {
			hasInfo = true
			if st.ModTime().After(last) {
				last = st.ModTime()
			}
		}
		if last.IsZero() || last.After(cutoff) {
			continue
		}
		mu := lockFor(dp)
		if !mu.TryLock() {
			continue
		}
		func() {
			defer mu.Unlock()
			// A write that landed between the stat and the lock keeps the upload alive.
			if st, err := os.Stat(dp); err == nil && st.ModTime().After(cutoff) {
				return
			}
			if hasInfo && hasData && onAbandoned != nil {
				if up, err := h.readInfo(id); err == nil {
					if err := onAbandoned(ctx, Info{Upload: up, ID: id, Offset: size, Last: last}); err != nil {
						if firstErr == nil {
							firstErr = err
						}
						return
					}
				}
			}
			h.remove(id)
			_ = os.Remove(ip + ".tmp")
			purged++
		}()
	}
	return purged, firstErr
}
