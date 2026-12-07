// SPDX-License-Identifier: AGPL-3.0-only

// Package userdef compiles an EasyFTP user (plus the projects granted to it)
// into the exact SFTPGo user definition that EasyFTP returns from the
// external-auth hook. It is a pure function: no I/O, no clock, no randomness.
//
// Behaviour follows dev/architecture/file-transfer.md section 4 and the
// verified spike (dev/research/sftpgo-spike/FINDINGS.md). Notably:
//   - external_auth_cache_time lives under filters (as SFTPGo stores it); the
//     doc example shows it at the top level, the spike receiver and the
//     OpenAPI schema put it in filters.
//   - no password field is emitted.
//   - a suspended or otherwise inactive user is never compiled: Compile
//     returns ErrDenied and the hook must answer 403 (never 200 with an empty
//     body, spike Q1).
package userdef

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Fixed values of the compiled definition.
const (
	DataRoot     = "/data"
	EmptyHomeDir = DataRoot + "/homes/empty"
	ProjectsRoot = DataRoot + "/projects"
	FolderPrefix = "prj-"

	DefaultUID              = 1000
	DefaultGID              = 1000
	DefaultCacheTimeSeconds = 300
)

// SFTPGo status values.
const (
	sftpgoStatusEnabled = 1
)

// Status is the EasyFTP account status.
type Status string

// Account statuses. Only StatusActive compiles to a user.
const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
)

// Protocol is an EasyFTP protocol access policy entry.
type Protocol string

// Protocols per permissions.md section 6.
const (
	ProtoSFTP   Protocol = "sftp"
	ProtoFTPS   Protocol = "ftps"
	ProtoFTP    Protocol = "ftp"
	ProtoWebDAV Protocol = "webdav"
)

// Permission is an EasyFTP atomic file permission (permissions.md 3.1).
type Permission string

// EasyFTP permissions.
const (
	PermList      Permission = "list"
	PermDownload  Permission = "download"
	PermUpload    Permission = "upload"
	PermOverwrite Permission = "overwrite"
	PermCreateDir Permission = "create_dirs"
	PermRename    Permission = "rename"
	PermDelete    Permission = "delete"
	PermCopy      Permission = "copy"
	PermShare     Permission = "share" // web only; never mapped
)

// Errors.
var (
	// ErrDenied means no SFTPGo user must exist for this input (inactive
	// account, or no usable protocol). The hook answers 403.
	ErrDenied = errors.New("userdef: access denied")
	// ErrInvalid wraps malformed input.
	ErrInvalid = errors.New("userdef: invalid input")
)

// FolderRule narrows permissions below a project-relative path
// (permissions.md 3.3). Allowed is the set of permissions that remain; a rule
// can only remove permissions, so it is always intersected with the project
// permissions and with every enclosing rule.
type FolderRule struct {
	Path    string // project-relative, e.g. "/Contract Documents"
	Allowed []Permission
}

// Project is one granted project with its already-computed effective
// permissions (internal/authz output).
type Project struct {
	ID          string
	Name        string // display name, source of the virtual path
	Code        string // optional short project code, used for collisions
	StorageKey  string // immutable; names the folder object and the disk path
	Group       string // optional parent segment (client name, or "_Internal")
	Permissions []Permission
	Rules       []FolderRule
	QuotaBytes  int64 // 0 = unlimited
	QuotaFiles  int32 // 0 = unlimited
}

// Input is the compiler input.
type Input struct {
	UserID    string
	Username  string // SFTPGo username (immutable, SFTPGo-safe)
	ClientID  string // optional, recorded in additional_info
	PolicyRev int64  // recorded in additional_info
	Status    Status
	Protocols []Protocol // allowed protocols (protocol access policy)

	Projects []Project

	AllowedIPs        []string // CIDRs from ip_rules
	MaxUploadFileSize int64    // bytes, 0 = unlimited
	CacheTimeSeconds  int      // 0 -> DefaultCacheTimeSeconds; negative -> 0 (no cache)
	UID, GID          int      // 0 -> defaults
}

// VirtualFolder is a user-to-folder mapping.
type VirtualFolder struct {
	Name        string `json:"name"`
	MappedPath  string `json:"mapped_path"`
	VirtualPath string `json:"virtual_path"`
	QuotaSize   int64  `json:"quota_size"`
	QuotaFiles  int32  `json:"quota_files"`
}

// Filters is the SFTPGo user filters object (modelled subset).
type Filters struct {
	DeniedLoginMethods    []string `json:"denied_login_methods"`
	DeniedProtocols       []string `json:"denied_protocols"`
	MaxUploadFileSize     int64    `json:"max_upload_file_size"`
	AllowedIP             []string `json:"allowed_ip"`
	FilePatterns          []string `json:"file_patterns"`
	FTPSecurity           int      `json:"ftp_security,omitempty"`
	WebClient             []string `json:"web_client"`
	ExternalAuthCacheTime int      `json:"external_auth_cache_time"`
}

// User is the compiled SFTPGo user. Field order is the JSON order.
type User struct {
	Status         int                 `json:"status"`
	Username       string              `json:"username"`
	HomeDir        string              `json:"home_dir"`
	UID            int                 `json:"uid"`
	GID            int                 `json:"gid"`
	Permissions    map[string][]string `json:"permissions"`
	VirtualFolders []VirtualFolder     `json:"virtual_folders"`
	Filters        Filters             `json:"filters"`
	Description    string              `json:"description"`
	AdditionalInfo string              `json:"additional_info"`
}

// FolderName is the SFTPGo folder object name for a storage key.
func FolderName(storageKey string) string { return FolderPrefix + storageKey }

// MappedPath is the filesystem path a project folder object maps to.
func MappedPath(storageKey string) string { return ProjectsRoot + "/" + storageKey + "/files" }

var deniedLoginMethods = []string{
	"publickey", "keyboard-interactive", "publickey+password",
	"publickey+keyboard-interactive", "TLSCertificate", "TLSCertificate+password",
}

// webClientOptions disables every WebClient self-service option as defence in
// depth; the HTTP protocol itself is denied via denied_protocols.
var webClientOptions = []string{
	"api-key-auth-change-disabled", "info-change-disabled", "mfa-disabled",
	"password-change-disabled", "password-reset-disabled", "publickey-change-disabled",
	"shares-disabled", "shares-without-password-disabled", "tls-cert-change-disabled",
	"write-disabled",
}

// canonical order of mapped SFTPGo permissions.
var sftpgoOrder = []string{
	"list", "download", "upload", "overwrite", "create_dirs",
	"rename_files", "rename_dirs", "delete_files", "delete_dirs", "copy",
}

type permSet map[Permission]bool

var knownPerms = map[Permission]bool{
	PermList: true, PermDownload: true, PermUpload: true, PermOverwrite: true,
	PermCreateDir: true, PermRename: true, PermDelete: true, PermCopy: true, PermShare: true,
}

func newPermSet(ps []Permission) (permSet, error) {
	s := permSet{}
	for _, p := range ps {
		if !knownPerms[p] {
			return nil, fmt.Errorf("%w: unknown permission %q", ErrInvalid, p)
		}
		s[p] = true
	}
	return s, nil
}

func (s permSet) intersect(o permSet) permSet {
	r := permSet{}
	for p := range s {
		if o[p] {
			r[p] = true
		}
	}
	return r
}

// sftpgoPerms maps to SFTPGo strings, canonical order. Chmod, chown, chtimes,
// create_symlinks and "*" are never produced. SFTPGo requires upload for
// overwrite to take effect, so overwrite without upload is dropped.
func (s permSet) sftpgoPerms() []string {
	has := map[string]bool{}
	for p := range s {
		switch p {
		case PermList, PermDownload, PermUpload, PermCreateDir, PermCopy:
			has[string(p)] = true
		case PermOverwrite:
			if s[PermUpload] {
				has["overwrite"] = true
			}
		case PermRename:
			has["rename_files"], has["rename_dirs"] = true, true
		case PermDelete:
			has["delete_files"], has["delete_dirs"] = true, true
		}
	}
	out := []string{}
	for _, n := range sftpgoOrder {
		if has[n] {
			out = append(out, n)
		}
	}
	return out
}

func validateInput(in Input) error {
	if strings.TrimSpace(in.UserID) == "" {
		return fmt.Errorf("%w: empty user id", ErrInvalid)
	}
	u := in.Username
	if u == "" || len(u) > 255 || strings.ContainsAny(u, "/\\ \t\r\n\x00") {
		return fmt.Errorf("%w: bad username %q", ErrInvalid, u)
	}
	return nil
}

func validStorageKey(k string) bool {
	if k == "" || k == "." || k == ".." || len(k) > 128 {
		return false
	}
	for _, r := range k {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok {
			return false
		}
	}
	return true
}

// Compile builds the SFTPGo user for in. It returns ErrDenied for inactive
// accounts or accounts with no usable protocol.
func Compile(in Input) (*User, error) {
	if err := validateInput(in); err != nil {
		return nil, err
	}
	if in.Status != StatusActive {
		return nil, fmt.Errorf("%w: status %q", ErrDenied, in.Status)
	}
	filters, err := compileFilters(in)
	if err != nil {
		return nil, err
	}

	type prepared struct {
		p     Project
		perms permSet
	}
	var prep []prepared
	seenKey := map[string]bool{}
	for _, p := range in.Projects {
		if !validStorageKey(p.StorageKey) {
			return nil, fmt.Errorf("%w: project %q: bad storage key %q", ErrInvalid, p.ID, p.StorageKey)
		}
		if seenKey[p.StorageKey] {
			return nil, fmt.Errorf("%w: duplicate project storage key %q", ErrInvalid, p.StorageKey)
		}
		seenKey[p.StorageKey] = true
		ps, err := newPermSet(p.Permissions)
		if err != nil {
			return nil, err
		}
		if len(ps.sftpgoPerms()) == 0 {
			continue // nothing grantable over protocols: project not exposed
		}
		prep = append(prep, prepared{p, ps})
	}

	projs := make([]Project, len(prep))
	for i := range prep {
		projs[i] = prep[i].p
	}
	vpaths := assignVirtualPaths(projs)

	perms := map[string][]string{"/": {"list"}}
	folders := []VirtualFolder{}
	for i, pr := range prep {
		vp := vpaths[i]
		if g := pr.p.Group; g != "" {
			perms[parentOf(vp)] = []string{"list"}
		}
		rules, err := compileRules(vp, pr.perms, pr.p.Rules)
		if err != nil {
			return nil, fmt.Errorf("project %q: %w", pr.p.ID, err)
		}
		for path, sp := range rules {
			perms[path] = sp
		}
		folders = append(folders, VirtualFolder{
			Name:        FolderName(pr.p.StorageKey),
			MappedPath:  MappedPath(pr.p.StorageKey),
			VirtualPath: vp,
			QuotaSize:   pr.p.QuotaBytes,
			QuotaFiles:  pr.p.QuotaFiles,
		})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].VirtualPath < folders[j].VirtualPath })

	uid, gid := in.UID, in.GID
	if uid == 0 {
		uid = DefaultUID
	}
	if gid == 0 {
		gid = DefaultGID
	}
	info, err := marshalNoEscape(struct {
		EasyFTPUserID string `json:"easyftp_user_id"`
		ClientID      string `json:"client_id"`
		PolicyRev     int64  `json:"policy_rev"`
	}{in.UserID, in.ClientID, in.PolicyRev})
	if err != nil {
		return nil, err
	}
	u := &User{
		Status:         sftpgoStatusEnabled,
		Username:       in.Username,
		HomeDir:        EmptyHomeDir,
		UID:            uid,
		GID:            gid,
		Permissions:    perms,
		VirtualFolders: folders,
		Filters:        filters,
		Description:    "easyftp:user:" + in.UserID,
		AdditionalInfo: string(bytes.TrimRight(info, "\n")),
	}
	return u, nil
}

func parentOf(vp string) string {
	i := strings.LastIndex(vp, "/")
	if i <= 0 {
		return "/"
	}
	return vp[:i]
}

func compileFilters(in Input) (Filters, error) {
	has := map[Protocol]bool{}
	for _, p := range in.Protocols {
		switch p {
		case ProtoSFTP, ProtoFTPS, ProtoFTP, ProtoWebDAV:
			has[p] = true
		default:
			return Filters{}, fmt.Errorf("%w: unknown protocol %q", ErrInvalid, p)
		}
	}
	if len(has) == 0 {
		return Filters{}, fmt.Errorf("%w: no allowed protocol", ErrDenied)
	}
	denied := []string{}
	if !has[ProtoFTP] && !has[ProtoFTPS] {
		denied = append(denied, "FTP")
	}
	if !has[ProtoWebDAV] {
		denied = append(denied, "DAV")
	}
	denied = append(denied, "HTTP") // web client / user REST API always off
	if !has[ProtoSFTP] {
		denied = append(denied, "SSH")
	}
	sort.Strings(denied)

	f := Filters{
		DeniedLoginMethods:    append([]string{}, deniedLoginMethods...),
		DeniedProtocols:       denied,
		MaxUploadFileSize:     in.MaxUploadFileSize,
		AllowedIP:             append([]string{}, in.AllowedIPs...),
		FilePatterns:          []string{},
		WebClient:             append([]string{}, webClientOptions...),
		ExternalAuthCacheTime: in.CacheTimeSeconds,
	}
	sort.Strings(f.AllowedIP)
	switch {
	case in.CacheTimeSeconds == 0:
		f.ExternalAuthCacheTime = DefaultCacheTimeSeconds
	case in.CacheTimeSeconds < 0:
		f.ExternalAuthCacheTime = 0
	}
	// FTPS allowed but plain FTP not: require TLS for this user.
	if has[ProtoFTPS] && !has[ProtoFTP] {
		f.FTPSecurity = 1
	}
	return f, nil
}

// compileRules returns per-directory permission entries keyed by virtual path.
// The project's own entry (vp) is always present. Each entry is the project permission set intersected with every rule whose
// path is equal to or an ancestor of the entry's path.
func compileRules(vp string, base permSet, rules []FolderRule) (map[string][]string, error) {
	type rule struct {
		segs []string
		set  permSet
	}
	byPath := map[string]*rule{}
	for _, r := range rules {
		segs, err := cleanRelPath(r.Path)
		if err != nil {
			return nil, err
		}
		if len(segs) == 0 {
			// rule on the project root narrows the whole project
			s, err := newPermSet(r.Allowed)
			if err != nil {
				return nil, err
			}
			base = base.intersect(s)
			continue
		}
		s, err := newPermSet(r.Allowed)
		if err != nil {
			return nil, err
		}
		key := strings.Join(segs, "/")
		if ex, ok := byPath[key]; ok {
			ex.set = ex.set.intersect(s)
		} else {
			byPath[key] = &rule{segs, s}
		}
	}
	out := map[string][]string{vp: base.sftpgoPerms()}
	for _, r := range byPath {
		eff := base
		for _, o := range byPath {
			if isPrefix(o.segs, r.segs) {
				eff = eff.intersect(o.set)
			}
		}
		out[vp+"/"+strings.Join(r.segs, "/")] = eff.sftpgoPerms()
	}
	return out, nil
}

func isPrefix(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func cleanRelPath(p string) ([]string, error) {
	var segs []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
		case "..":
			return nil, fmt.Errorf("%w: rule path %q contains ..", ErrInvalid, p)
		default:
			if strings.ContainsAny(s, "\\\x00") {
				return nil, fmt.Errorf("%w: rule path %q has illegal characters", ErrInvalid, p)
			}
			segs = append(segs, s)
		}
	}
	return segs, nil
}

func marshalNoEscape(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Normalize returns a copy with nil slices/maps replaced by empty ones and
// every list sorted where order is not significant, so users decoded from
// SFTPGo and freshly compiled users compare and hash identically.
func (u User) Normalize() User {
	n := u
	n.Permissions = map[string][]string{}
	for k, v := range u.Permissions {
		c := append([]string{}, v...)
		sort.Strings(c)
		n.Permissions[k] = c
	}
	n.VirtualFolders = append([]VirtualFolder{}, u.VirtualFolders...)
	sort.Slice(n.VirtualFolders, func(i, j int) bool { return n.VirtualFolders[i].VirtualPath < n.VirtualFolders[j].VirtualPath })
	sortCopy := func(s []string) []string { c := append([]string{}, s...); sort.Strings(c); return c }
	n.Filters.DeniedLoginMethods = sortCopy(u.Filters.DeniedLoginMethods)
	n.Filters.DeniedProtocols = sortCopy(u.Filters.DeniedProtocols)
	n.Filters.AllowedIP = sortCopy(u.Filters.AllowedIP)
	n.Filters.FilePatterns = append([]string{}, u.Filters.FilePatterns...)
	n.Filters.WebClient = sortCopy(u.Filters.WebClient)
	return n
}

// JSON returns the canonical compact JSON of the normalized user. Map keys are
// sorted by encoding/json, so the output is byte-for-byte deterministic.
func (u User) JSON() ([]byte, error) {
	b, err := marshalNoEscape(u.Normalize())
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(b, "\n"), nil
}

// Hash is the stable hex SHA-256 of the canonical JSON. The drift detector
// compares Hash of the compiled user with Hash of the user fetched from SFTPGo
// (decoded into User, which ignores fields EasyFTP does not manage).
func (u User) Hash() (string, error) {
	b, err := u.JSON()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ExternalAuthResponse compiles in and returns the exact response body for
// the external-auth hook (HTTP 200, application/json). ErrDenied (or any
// error) means the hook must answer 403 and never a 200 with an empty body.
func ExternalAuthResponse(in Input) (body []byte, hash string, err error) {
	u, err := Compile(in)
	if err != nil {
		return nil, "", err
	}
	if body, err = u.JSON(); err != nil {
		return nil, "", err
	}
	if hash, err = u.Hash(); err != nil {
		return nil, "", err
	}
	return body, hash, nil
}
