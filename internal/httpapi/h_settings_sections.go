// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

// settingsBase are the envelope fields every section document carries. They
// are accepted on input (clients echo what they read) and never stored.
type settingsBase struct {
	Section   string          `json:"section,omitempty"`
	Version   *int            `json:"version,omitempty"`
	UpdatedAt json.RawMessage `json:"updated_at,omitempty"`
	UpdatedBy json.RawMessage `json:"updated_by,omitempty"`
}

// vErrs collects field errors.
type vErrs []gen.FieldError

func (v *vErrs) add(field, code, msg string) {
	*v = append(*v, gen.FieldError{Field: field, Code: code, Message: &msg})
}

func (v *vErrs) intIn(field string, val, lo, hi int) {
	if val < lo || val > hi {
		v.add(field, "out_of_range", fmt.Sprintf("must be between %d and %d", lo, hi))
	}
}

func (v *vErrs) oneOf(field, val string, allowed ...string) {
	if !slices.Contains(allowed, val) {
		v.add(field, "invalid_value", "must be one of: "+strings.Join(allowed, ", "))
	}
}

func (v *vErrs) port(field string, p int) { v.intIn(field, p, 1, 65535) }

// section is a strictly typed settings document. A fresh value holds the
// defaults; JSON decoding (unknown fields rejected) overlays the request.
type section interface {
	validate(v *vErrs)
}

type secDef struct {
	cap    authz.Capability
	stepUp bool
	create func(s *Server) section
}

var settingsOrder = []string{"protocols", "transport", "security", "session", "upload", "email", "storage", "retention", "antivirus", "sharing", "audit", "backup"}

var settingsDefs = map[string]secDef{
	"protocols": {authz.CapProtocolsManage, true, func(*Server) section { return newProtocols() }},
	"transport": {authz.CapProtocolsManage, true, func(s *Server) section { return newTransport(s) }},
	"security":  {authz.CapSecurityManage, true, func(*Server) section { return newSecurity() }},
	"session":   {authz.CapSecurityManage, false, func(*Server) section { return newSession() }},
	"upload":    {authz.CapSettingsManage, false, func(*Server) section { return newUpload() }},
	"email":     {authz.CapSettingsManage, false, func(*Server) section { return newEmail() }},
	"storage":   {authz.CapSettingsManage, false, func(*Server) section { return newStorage() }},
	"retention": {authz.CapSettingsManage, false, func(*Server) section { return newRetention() }},
	"antivirus": {authz.CapSettingsManage, false, func(s *Server) section { return newAntivirus(s) }},
	"sharing":   {authz.CapSettingsManage, false, func(*Server) section { return newSharing() }},
	"audit":     {authz.CapAuditSettings, true, func(*Server) section { return newAudit() }},
	"backup":    {authz.CapSettingsManage, false, func(*Server) section { return newBackup() }},
}

// ------------------------------------------------------------- protocols

type protocolsSection struct {
	settingsBase
	SFTP struct {
		Enabled            bool            `json:"enabled"`
		Port               int             `json:"port"`
		HostKeyFingerprint json.RawMessage `json:"host_key_fingerprint,omitempty"`
	} `json:"sftp"`
	FTPS struct {
		Enabled        bool   `json:"enabled"`
		Port           int    `json:"port"`
		PassivePortMin int    `json:"passive_port_min"`
		PassivePortMax int    `json:"passive_port_max"`
		PassiveIP      string `json:"passive_ip"`
	} `json:"ftps"`
	FTP struct {
		Enabled bool `json:"enabled"`
		Port    int  `json:"port"`
	} `json:"ftp"`
	WebDAV struct {
		Enabled bool            `json:"enabled"`
		URL     json.RawMessage `json:"url,omitempty"`
	} `json:"webdav"`
}

func newProtocols() *protocolsSection {
	p := &protocolsSection{}
	p.SFTP.Enabled, p.SFTP.Port = true, 2022
	p.FTPS.Enabled, p.FTPS.Port, p.FTPS.PassivePortMin, p.FTPS.PassivePortMax = true, 21, 50000, 50100
	p.FTP.Port = 2121 // plain FTP is off by default (D4)
	p.WebDAV.Enabled = true
	return p
}

func (p *protocolsSection) validate(v *vErrs) {
	v.port("sftp.port", p.SFTP.Port)
	v.port("ftps.port", p.FTPS.Port)
	v.port("ftp.port", p.FTP.Port)
	v.port("ftps.passive_port_min", p.FTPS.PassivePortMin)
	v.port("ftps.passive_port_max", p.FTPS.PassivePortMax)
	if p.FTPS.PassivePortMin > p.FTPS.PassivePortMax {
		v.add("ftps.passive_port_min", "out_of_range", "must not exceed passive_port_max")
	}
	if p.FTPS.PassiveIP != "" {
		if _, err := netip.ParseAddr(p.FTPS.PassiveIP); err != nil {
			v.add("ftps.passive_ip", "invalid_ip", "must be an IP address")
		}
	}
	seen := map[int]string{}
	for _, e := range []struct {
		n    string
		on   bool
		port int
	}{{"sftp", p.SFTP.Enabled, p.SFTP.Port}, {"ftps", p.FTPS.Enabled, p.FTPS.Port}, {"ftp", p.FTP.Enabled, p.FTP.Port}} {
		if !e.on {
			continue
		}
		if o, dup := seen[e.port]; dup {
			v.add(e.n+".port", "port_conflict", "port is already used by "+o)
		}
		seen[e.port] = e.n
	}
}

// ------------------------------------------------------------- transport

type transportSection struct {
	settingsBase
	TLSMode        string          `json:"tls_mode"`
	PublicURL      string          `json:"public_url"`
	TrustedProxies []string        `json:"trusted_proxies"`
	AllowInsecure  json.RawMessage `json:"allow_insecure_http,omitempty"`
	Certificate    json.RawMessage `json:"certificate,omitempty"`
	PendingApply   json.RawMessage `json:"pending_apply,omitempty"`
}

func newTransport(s *Server) *transportSection {
	return &transportSection{TLSMode: s.d.TLSMode, PublicURL: s.d.PublicURL, TrustedProxies: []string{}}
}

func (t *transportSection) validate(v *vErrs) {
	v.oneOf("tls_mode", t.TLSMode, "acme", "selfsigned", "http", "external")
	u, err := url.Parse(t.PublicURL)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
		v.add("public_url", "invalid_url", "must be an http(s) URL without credentials, query or fragment")
	case u.Scheme == "http" && t.TLSMode != "http":
		v.add("public_url", "invalid_url", "must be https unless tls_mode is http")
	}
	if t.TrustedProxies == nil {
		t.TrustedProxies = []string{}
	}
	if len(t.TrustedProxies) > 64 {
		v.add("trusted_proxies", "too_many", "at most 64 entries")
	}
	for i, p := range t.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			if _, err := netip.ParseAddr(p); err != nil {
				v.add(fmt.Sprintf("trusted_proxies[%d]", i), "invalid_cidr", "must be an IP address or CIDR")
			}
		}
	}
}

// ------------------------------------------------------------- security

type securitySection struct {
	settingsBase
	PasswordMinLength     int  `json:"password_min_length"`
	BreachedPasswordCheck bool `json:"breached_password_check"`
	Lockout               struct {
		Threshold       int `json:"threshold"`
		DurationMinutes int `json:"duration_minutes"`
		WindowMinutes   int `json:"window_minutes"`
	} `json:"lockout"`
	AdminAreaIPAllowlistEnabled bool `json:"admin_area_ip_allowlist_enabled"`
	ProtocolIPAllowlistEnabled  bool `json:"protocol_ip_allowlist_enabled"`
	NotifyOnNewIPLogin          bool `json:"notify_on_new_ip_login"`
}

func newSecurity() *securitySection {
	s := &securitySection{PasswordMinLength: 12, BreachedPasswordCheck: true, NotifyOnNewIPLogin: true}
	s.Lockout.Threshold, s.Lockout.DurationMinutes, s.Lockout.WindowMinutes = 10, 15, 15 // matches authn.DefaultThrottle (IPUser.LockAt)
	return s
}

func (s *securitySection) validate(v *vErrs) {
	v.intIn("password_min_length", s.PasswordMinLength, 12, 128)
	v.intIn("lockout.threshold", s.Lockout.Threshold, 1, 100)
	v.intIn("lockout.duration_minutes", s.Lockout.DurationMinutes, 1, 1440)
	v.intIn("lockout.window_minutes", s.Lockout.WindowMinutes, 1, 1440)
}

// ------------------------------------------------------------- session

type sessionSection struct {
	settingsBase
	AdminIdleMinutes   int `json:"admin_idle_minutes"`
	AdminAbsoluteHours int `json:"admin_absolute_hours"`
	ClientIdleHours    int `json:"client_idle_hours"`
	ClientAbsoluteDays int `json:"client_absolute_days"`
}

func newSession() *sessionSection {
	return &sessionSection{AdminIdleMinutes: 30, AdminAbsoluteHours: 12, ClientIdleHours: 8, ClientAbsoluteDays: 14}
}

func (s *sessionSection) validate(v *vErrs) {
	v.intIn("admin_idle_minutes", s.AdminIdleMinutes, 5, 1440)
	v.intIn("admin_absolute_hours", s.AdminAbsoluteHours, 1, 168)
	v.intIn("client_idle_hours", s.ClientIdleHours, 1, 168)
	v.intIn("client_absolute_days", s.ClientAbsoluteDays, 1, 90)
	if s.AdminIdleMinutes > s.AdminAbsoluteHours*60 {
		v.add("admin_idle_minutes", "out_of_range", "must not exceed admin_absolute_hours")
	}
	if s.ClientIdleHours > s.ClientAbsoluteDays*24 {
		v.add("client_idle_hours", "out_of_range", "must not exceed client_absolute_days")
	}
}

// ------------------------------------------------------------- upload

type uploadSection struct {
	settingsBase
	MaxFileBytes         *int64   `json:"max_file_bytes"`
	ChunkMiB             int      `json:"chunk_mib"`
	MaxConcurrentUploads int      `json:"max_concurrent_uploads"`
	AbandonAfterHours    int      `json:"abandon_after_hours"`
	DefaultConflict      string   `json:"default_conflict"`
	DeniedExtensions     []string `json:"denied_extensions"`
	AllowedExtensions    []string `json:"allowed_extensions"`
}

func newUpload() *uploadSection {
	return &uploadSection{ChunkMiB: 32, MaxConcurrentUploads: 4, AbandonAfterHours: 24, DefaultConflict: "prompt",
		DeniedExtensions: []string{}, AllowedExtensions: []string{}}
}

var extRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]{0,15}$`)

func normExts(v *vErrs, field string, in []string) []string {
	out := make([]string, 0, len(in))
	if len(in) > 200 {
		v.add(field, "too_many", "at most 200 entries")
		return out
	}
	for i, e := range in {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if !extRe.MatchString(e) {
			v.add(fmt.Sprintf("%s[%d]", field, i), "invalid_extension", "must be a file extension such as pdf")
			continue
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

func (u *uploadSection) validate(v *vErrs) {
	if u.MaxFileBytes != nil && *u.MaxFileBytes < 1 {
		v.add("max_file_bytes", "out_of_range", "must be positive or null")
	}
	v.intIn("chunk_mib", u.ChunkMiB, 32, 64)
	v.intIn("max_concurrent_uploads", u.MaxConcurrentUploads, 1, 32)
	v.intIn("abandon_after_hours", u.AbandonAfterHours, 1, 720)
	v.oneOf("default_conflict", u.DefaultConflict, "prompt", "replace", "keep_both", "skip")
	u.DeniedExtensions = normExts(v, "denied_extensions", u.DeniedExtensions)
	u.AllowedExtensions = normExts(v, "allowed_extensions", u.AllowedExtensions)
	for _, e := range u.AllowedExtensions {
		if slices.Contains(u.DeniedExtensions, e) {
			v.add("allowed_extensions", "conflict", e+" is both allowed and denied")
		}
	}
}

// ------------------------------------------------------------- email

type emailSection struct {
	settingsBase
	Enabled         bool            `json:"enabled"`
	SMTPHost        string          `json:"smtp_host"`
	SMTPPort        int             `json:"smtp_port"`
	SMTPSecurity    string          `json:"smtp_security"`
	SMTPUsername    string          `json:"smtp_username"`
	SMTPPassword    *string         `json:"smtp_password,omitempty"` // write-only; nil keeps, "" clears
	SMTPPasswordSet json.RawMessage `json:"smtp_password_set,omitempty"`
	FromAddress     string          `json:"from_address"`
	FromName        string          `json:"from_name"`
}

func newEmail() *emailSection { return &emailSection{SMTPPort: 587, SMTPSecurity: "starttls"} }

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

func (e *emailSection) validate(v *vErrs) {
	e.SMTPHost = strings.TrimSpace(e.SMTPHost)
	v.port("smtp_port", e.SMTPPort)
	v.oneOf("smtp_security", e.SMTPSecurity, "none", "starttls", "tls")
	if e.SMTPHost != "" && !hostRe.MatchString(e.SMTPHost) {
		v.add("smtp_host", "invalid_host", "must be a host name or IP address")
	}
	if len(e.SMTPUsername) > 255 {
		v.add("smtp_username", "too_long", "at most 255 characters")
	}
	if e.SMTPPassword != nil && len(*e.SMTPPassword) > 1024 {
		v.add("smtp_password", "too_long", "at most 1024 characters")
	}
	if len(e.FromName) > 100 || strings.ContainsAny(e.FromName, "\r\n") {
		v.add("from_name", "invalid_value", "at most 100 characters, one line")
	}
	if e.FromAddress != "" {
		if a, err := mail.ParseAddress(e.FromAddress); err != nil || a.Address != e.FromAddress {
			v.add("from_address", "invalid_email", "must be a plain email address")
		}
	}
	if e.Enabled {
		if e.SMTPHost == "" {
			v.add("smtp_host", "required", "required when email is enabled")
		}
		if e.FromAddress == "" {
			v.add("from_address", "required", "required when email is enabled")
		}
	}
}

// ------------------------------------------------------------- storage

type storageSection struct {
	settingsBase
	DiskFreeFloorPercent float64  `json:"disk_free_floor_percent"`
	DiskFreeFloorBytes   *int64   `json:"disk_free_floor_bytes"`
	ProtocolCopyMaxBytes int64    `json:"protocol_copy_max_bytes"`
	AllowUnversioned     bool     `json:"allow_unversioned"`
	TrashFailMode        string   `json:"trash_fail_mode"`
	DownloadsMaxMbps     *float64 `json:"downloads_max_mbps"`
	// ClientsCanCreateProjects lets client masters create projects; the quota
	// (null = none) is applied to every project a client creates.
	ClientsCanCreateProjects bool   `json:"clients_can_create_projects"`
	ClientProjectQuotaBytes  *int64 `json:"client_project_quota_bytes"`
}

func newStorage() *storageSection {
	return &storageSection{DiskFreeFloorPercent: 5, ProtocolCopyMaxBytes: 5_000_000_000, TrashFailMode: "deny", ClientsCanCreateProjects: true}
}

func (s *storageSection) validate(v *vErrs) {
	if s.DiskFreeFloorPercent < 0 || s.DiskFreeFloorPercent > 100 {
		v.add("disk_free_floor_percent", "out_of_range", "must be between 0 and 100")
	}
	if s.DiskFreeFloorBytes != nil && *s.DiskFreeFloorBytes < 0 {
		v.add("disk_free_floor_bytes", "out_of_range", "must not be negative")
	}
	if s.ProtocolCopyMaxBytes < 0 {
		v.add("protocol_copy_max_bytes", "out_of_range", "must not be negative")
	}
	v.oneOf("trash_fail_mode", s.TrashFailMode, "deny", "allow_unrecoverable_audited")
	if s.DownloadsMaxMbps != nil && *s.DownloadsMaxMbps <= 0 {
		v.add("downloads_max_mbps", "out_of_range", "must be positive or null")
	}
	if s.ClientProjectQuotaBytes != nil && *s.ClientProjectQuotaBytes < 1 {
		v.add("client_project_quota_bytes", "out_of_range", "must be at least 1 byte or null")
	}
}

// ------------------------------------------------------------- retention

type retentionSection struct {
	settingsBase
	TrashDays        int    `json:"trash_days"`
	VersionKeepCount int    `json:"version_keep_count"`
	VersionKeepDays  int    `json:"version_keep_days"`
	VersionRule      string `json:"version_rule"`
	QuarantineDays   int    `json:"quarantine_days"`
}

func newRetention() *retentionSection {
	return &retentionSection{TrashDays: 30, VersionKeepCount: 10, VersionKeepDays: 90, VersionRule: "any", QuarantineDays: 30}
}

func (r *retentionSection) validate(v *vErrs) {
	v.intIn("trash_days", r.TrashDays, 0, 3650)
	v.intIn("version_keep_count", r.VersionKeepCount, 1, 1000)
	v.intIn("version_keep_days", r.VersionKeepDays, 0, 3650)
	v.oneOf("version_rule", r.VersionRule, "any", "all")
	v.intIn("quarantine_days", r.QuarantineDays, 1, 3650)
}

// ------------------------------------------------------------- antivirus

type antivirusSection struct {
	settingsBase
	Enabled             bool            `json:"enabled"`
	ScanMode            string          `json:"scan_mode"`
	MaxScanBytes        int64           `json:"max_scan_bytes"`
	OversizePolicy      string          `json:"oversize_policy"`
	SignaturesUpdatedAt json.RawMessage `json:"signatures_updated_at,omitempty"`
	ClamdReachable      json.RawMessage `json:"clamd_reachable,omitempty"`
}

func newAntivirus(s *Server) *antivirusSection {
	return &antivirusSection{Enabled: s.d.ClamAV, ScanMode: "hold_until_scanned", MaxScanBytes: 25_000_000, OversizePolicy: "skip"}
}

func (a *antivirusSection) validate(v *vErrs) {
	v.oneOf("scan_mode", a.ScanMode, "hold_until_scanned", "async")
	v.oneOf("oversize_policy", a.OversizePolicy, "skip", "hold")
	if a.MaxScanBytes < 1 || a.MaxScanBytes > 2_000_000_000 {
		v.add("max_scan_bytes", "out_of_range", "must be between 1 and 2000000000")
	}
}

// ------------------------------------------------------------- sharing

type sharingSection struct {
	settingsBase
	Enabled             bool `json:"enabled"`
	RequireExpiry       bool `json:"require_expiry"`
	MaxExpiryDays       int  `json:"max_expiry_days"`
	RequirePassword     bool `json:"require_password"`
	AllowUploadRequests bool `json:"allow_upload_requests"`
}

func newSharing() *sharingSection {
	return &sharingSection{Enabled: true, MaxExpiryDays: 90, AllowUploadRequests: true}
}

func (s *sharingSection) validate(v *vErrs) { v.intIn("max_expiry_days", s.MaxExpiryDays, 1, 3650) }

// ------------------------------------------------------------- audit

type auditSection struct {
	settingsBase
	RetentionYears        int            `json:"retention_years"`
	HotRetentionMonths    int            `json:"hot_retention_months"`
	CategoryRetentionYear map[string]int `json:"category_retention_years"`
	Anchoring             struct {
		Kind   string         `json:"kind"`
		Config map[string]any `json:"config"`
	} `json:"anchoring"`
}

func newAudit() *auditSection {
	a := &auditSection{RetentionYears: 7, HotRetentionMonths: 12, CategoryRetentionYear: map[string]int{}}
	a.Anchoring.Kind = "none"
	a.Anchoring.Config = map[string]any{}
	return a
}

var auditCategories = []string{"auth", "account", "project", "file", "folder", "share", "admin", "security", "system", "audit"}

func (a *auditSection) validate(v *vErrs) {
	v.intIn("retention_years", a.RetentionYears, 1, 50)
	v.intIn("hot_retention_months", a.HotRetentionMonths, 1, 600)
	if a.CategoryRetentionYear == nil {
		a.CategoryRetentionYear = map[string]int{}
	}
	for k, y := range a.CategoryRetentionYear {
		if !slices.Contains(auditCategories, k) {
			v.add("category_retention_years."+k, "invalid_value", "unknown audit category")
		}
		v.intIn("category_retention_years."+k, y, 1, 50)
	}
	v.oneOf("anchoring.kind", a.Anchoring.Kind, "none", "siem", "email", "s3_object_lock", "rfc3161")
	if a.Anchoring.Config == nil {
		a.Anchoring.Config = map[string]any{}
	}
	if len(a.Anchoring.Config) > 32 {
		v.add("anchoring.config", "too_many", "at most 32 keys")
	}
	for k, val := range a.Anchoring.Config {
		switch val.(type) {
		case string, bool, float64, nil:
		default:
			v.add("anchoring.config."+k, "invalid_value", "must be a string, number or boolean")
		}
	}
}

// ------------------------------------------------------------- backup

type backupSection struct {
	settingsBase
	Enabled       bool            `json:"enabled"`
	ScheduleCron  string          `json:"schedule_cron"`
	KeepCount     int             `json:"keep_count"`
	LastSuccessAt json.RawMessage `json:"last_success_at,omitempty"`
}

func newBackup() *backupSection { return &backupSection{ScheduleCron: "30 2 * * *", KeepCount: 7} }

var cronField = regexp.MustCompile(`^[0-9A-Za-z*/,\-?]{1,64}$`)

func (b *backupSection) validate(v *vErrs) {
	f := strings.Fields(b.ScheduleCron)
	ok := len(f) == 5
	for _, x := range f {
		ok = ok && cronField.MatchString(x)
	}
	if !ok {
		v.add("schedule_cron", "invalid_cron", "must be a five-field cron expression")
	}
	v.intIn("keep_count", b.KeepCount, 1, 1000)
}
