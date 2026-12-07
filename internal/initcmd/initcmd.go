// SPDX-License-Identifier: AGPL-3.0-only

// Package initcmd implements `easyftp init`: host layout, secrets, host keys,
// FTPS certificate, rendered SFTPGo config and .env.
package initcmd

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// Options are the `easyftp init` flags.
type Options struct {
	Dir            string
	TLSMode        string
	Hostname       string
	PublicURL      string
	BindAddr       string
	HTTPPort       int
	HTTPSPort      int
	SFTPPort       int
	FTPPort        int      // published explicit-FTPS port (default 21)
	FTPSImplicit   int      // published implicit-FTPS port, 0 = off
	TrustedProxies []string // EASYFTP_TRUSTED_PROXIES; empty = the compose backend subnet default
	ACMEEmail      string
	AllowInsecure  bool
	FTPEnabled     bool
	ClamAVEnabled  bool // EASYFTP_CLAMAV_ENABLED and COMPOSE_PROFILES=av (the clamav service)
	UID, GID       int
	Force          bool
}

// Item records what happened to one path.
type Item struct {
	Path   string
	Kind   string // dir, secret, key, tls, config, env
	Action string // created, kept, overwritten
}

// Result is the outcome of Run.
type Result struct {
	Items    []Item
	Warnings []string
	Env      *config.Config
}

// Run performs the initialisation. Existing secrets, keys and rendered files
// are kept unless opts.Force is set.
func Run(opts Options) (*Result, error) {
	cfg, err := resolve(&opts)
	if err != nil {
		return nil, err
	}
	w := &writer{opts: opts, res: &Result{Env: cfg}}
	if err := w.layout(cfg); err != nil {
		return nil, err
	}
	if err := w.secrets(cfg); err != nil {
		return nil, err
	}
	if err := w.hostKeys(cfg); err != nil {
		return nil, err
	}
	if err := w.tlsCert(cfg); err != nil {
		return nil, err
	}
	if err := w.sftpgoConfig(cfg); err != nil {
		return nil, err
	}
	if err := w.envFile(cfg); err != nil {
		return nil, err
	}
	if opts.Force {
		w.res.Warnings = append(w.res.Warnings,
			"--force regenerated secrets: an existing Postgres data directory still holds the OLD database passwords")
	}
	return w.res, nil
}

// resolve fills defaults and validates the result with the same rules the
// server applies at startup.
func resolve(o *Options) (*config.Config, error) {
	if o.Dir == "" {
		return nil, fmt.Errorf("--dir is required")
	}
	abs, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	o.Dir = abs
	if o.TLSMode == "" {
		o.TLSMode = config.TLSAcme
	}
	if o.BindAddr == "" {
		o.BindAddr = "0.0.0.0"
	}
	if net.ParseIP(o.BindAddr) == nil {
		return nil, &config.Error{Msg: fmt.Sprintf("--bind-addr: %q is not an IP address", o.BindAddr)}
	}
	if o.HTTPPort == 0 {
		o.HTTPPort = 80
	}
	if o.HTTPSPort == 0 {
		o.HTTPSPort = 443
	}
	if o.SFTPPort == 0 {
		o.SFTPPort = 2222
	}
	if o.FTPPort == 0 {
		o.FTPPort = 21
	}
	if o.TLSMode == config.TLSAcme && o.ACMEEmail == "" {
		return nil, &config.Error{Msg: "--acme-email is required in acme mode (Caddy cannot register with Let's Encrypt without it)"}
	}
	if o.UID == 0 && o.GID == 0 {
		o.UID, o.GID = 1000, 1000
	}
	if o.Hostname == "" && o.PublicURL != "" {
		if u, err := url.Parse(o.PublicURL); err == nil {
			o.Hostname = u.Hostname()
		}
	}
	if o.Hostname == "" {
		return nil, &config.Error{Msg: "--public-hostname (or --public-url) is required: it names the FTPS certificate and links"}
	}
	env := map[string]string{
		"EASYFTP_TLS_MODE":               o.TLSMode,
		"EASYFTP_PUBLIC_HOSTNAME":        o.Hostname,
		"EASYFTP_PUBLIC_URL":             o.PublicURL,
		"EASYFTP_BIND_ADDR":              o.BindAddr,
		"EASYFTP_HTTP_PORT":              fmt.Sprint(o.HTTPPort),
		"EASYFTP_HTTPS_PORT":             fmt.Sprint(o.HTTPSPort),
		"EASYFTP_SFTP_PORT":              fmt.Sprint(o.SFTPPort),
		"EASYFTP_FTP_PORT":               fmt.Sprint(o.FTPPort),
		"EASYFTP_FTPS_IMPLICIT_PORT":     fmt.Sprint(o.FTPSImplicit),
		"EASYFTP_TRUSTED_PROXIES":        strings.Join(o.TrustedProxies, ","),
		"EASYFTP_ACME_EMAIL":             o.ACMEEmail,
		"EASYFTP_UID":                    fmt.Sprint(o.UID),
		"EASYFTP_GID":                    fmt.Sprint(o.GID),
		"EASYFTP_ALLOW_INSECURE_HTTP":    fmt.Sprint(o.AllowInsecure),
		"EASYFTP_FTP_ENABLED":            fmt.Sprint(o.FTPEnabled),
		"EASYFTP_CLAMAV_ENABLED":         fmt.Sprint(o.ClamAVEnabled),
		"EASYFTP_DATA_ROOT":              filepath.Join(o.Dir, "data"),
		"EASYFTP_CONFIG_DIR":             filepath.Join(o.Dir, "config"),
		"EASYFTP_POSTGRES_DIR":           filepath.Join(o.Dir, "postgres"),
		"EASYFTP_BACKUP_DIR":             filepath.Join(o.Dir, "backups"),
		"EASYFTP_LOG_DIR":                filepath.Join(o.Dir, "logs"),
		"EASYFTP_AUDIT_ARCHIVE_HOST_DIR": filepath.Join(o.Dir, "audit-archive"),
	}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	o.PublicURL = cfg.PublicURL
	return cfg, nil
}

// join returns a path under the init directory.
func (w *writer) join(parts ...string) string {
	return filepath.Join(append([]string{w.opts.Dir}, parts...)...)
}

func hostIsIP(h string) bool { return net.ParseIP(strings.Trim(h, "[]")) != nil }
