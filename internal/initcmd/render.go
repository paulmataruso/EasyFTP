// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

//go:embed templates/sftpgo.json.tmpl
var sftpgoTmpl string

// sftpgoParams feeds the SFTPGo config template.
type sftpgoParams struct {
	HookBase         string
	HookSecret       string
	DBHost           string
	DBPort           int
	DBName           string
	DBPassword       string
	DBSSLMode        int
	FTPEnabled       bool
	FTPSImplicitPort int
	PassiveIP        string
	PassiveMin       int
	PassiveMax       int
}

// sslModeNumber maps libpq sslmode names to SFTPGo's numeric setting.
func sslModeNumber(m string) (int, error) {
	switch m {
	case "disable":
		return 0, nil
	case "require":
		return 1, nil
	case "verify-ca":
		return 2, nil
	case "verify-full":
		return 3, nil
	}
	return 0, &config.Error{Msg: fmt.Sprintf("EASYFTP_DB_SSLMODE %q is not supported by the SFTPGo config", m)}
}

// RenderSFTPGo renders sftpgo.json from the template.
func RenderSFTPGo(p sftpgoParams) ([]byte, error) {
	t, err := template.New("sftpgo").Funcs(template.FuncMap{
		"json": func(s string) (string, error) {
			b, err := json.Marshal(s)
			return string(b), err
		},
	}).Parse(sftpgoTmpl)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, p); err != nil {
		return nil, err
	}
	if !json.Valid(buf.Bytes()) {
		return nil, fmt.Errorf("rendered SFTPGo config is not valid JSON")
	}
	return buf.Bytes(), nil
}

func (w *writer) sftpgoConfig(cfg *config.Config) error {
	path := w.join("config", "sftpgo", "sftpgo.json")
	hook, err := config.ReadSecret(w.join("config", "secrets"), config.SecretHook)
	if err != nil {
		return err
	}
	dbpw, err := config.ReadSecret(w.join("config", "secrets"), config.SecretDBSFTPGo)
	if err != nil {
		return err
	}
	ssl, err := sslModeNumber(cfg.DBSSLMode)
	if err != nil {
		return err
	}
	data, err := RenderSFTPGo(sftpgoParams{
		HookBase: "http://app:8081/internal/sftpgo", HookSecret: hook,
		DBHost: cfg.DBHost, DBPort: cfg.DBPort, DBName: cfg.SFTPGoDBName, DBPassword: dbpw, DBSSLMode: ssl,
		FTPEnabled: cfg.FTPEnabled, FTPSImplicitPort: cfg.FTPSImplicit, PassiveIP: cfg.FTPPassiveIP,
		PassiveMin: cfg.FTPPassiveMin, PassiveMax: cfg.FTPPassiveMax,
	})
	if err != nil {
		return err
	}
	// Holds the hook secret and the sftpgo DB password, so same mode as secrets.
	if _, err = w.file(path, "config", data, 0o440, 0, w.opts.GID); err != nil {
		return err
	}
	return w.sftpgoLoadFile(filepath.Join(filepath.Dir(path), bootstrap.DumpFile))
}

// sftpgoLoadFile writes the SFTPGo data-provider load file (`serve --loaddata-from`)
// that provisions the easyftp-svc admin and its API key: only a bcrypt hash of the
// key, never the key. Re-rendered when the key was regenerated.
func (w *writer) sftpgoLoadFile(path string) error {
	key, err := config.ReadSecret(w.join("config", "secrets"), config.SecretSFTPGoAPIKey)
	if err != nil {
		return err
	}
	dump, err := bootstrap.Dump(key)
	if err != nil {
		return err
	}
	force := w.opts.Force
	w.opts.Force = force || w.newKey
	defer func() { w.opts.Force = force }()
	_, err = w.file(path, "config", dump, 0o440, 0, w.opts.GID)
	return err
}

// envVars lists every EASYFTP_* variable for .env, in a stable order.
func envVars(cfg *config.Config) []string {
	m := map[string]string{
		"EASYFTP_PUBLIC_HOSTNAME":        cfg.PublicHostname,
		"EASYFTP_PUBLIC_URL":             cfg.PublicURL,
		"EASYFTP_DATA_ROOT":              cfg.DataRoot,
		"EASYFTP_CONFIG_DIR":             cfg.ConfigDir,
		"EASYFTP_POSTGRES_DIR":           cfg.PostgresDir,
		"EASYFTP_BACKUP_DIR":             cfg.BackupDir,
		"EASYFTP_LOG_DIR":                cfg.LogDir,
		"EASYFTP_AUDIT_ARCHIVE_HOST_DIR": cfg.AuditArchiveDir,
		"EASYFTP_UID":                    fmt.Sprint(cfg.UID),
		"EASYFTP_GID":                    fmt.Sprint(cfg.GID),
		"EASYFTP_HTTP_PORT":              fmt.Sprint(cfg.HTTPPort),
		"EASYFTP_HTTPS_PORT":             fmt.Sprint(cfg.HTTPSPort),
		"EASYFTP_SFTP_PORT":              fmt.Sprint(cfg.SFTPPort),
		"EASYFTP_FTP_ENABLED":            fmt.Sprint(cfg.FTPEnabled),
		"EASYFTP_FTP_PORT":               fmt.Sprint(cfg.FTPPort),
		"EASYFTP_FTPS_IMPLICIT_PORT":     fmt.Sprint(cfg.FTPSImplicit),
		"EASYFTP_FTP_PASSIVE_MIN":        fmt.Sprint(cfg.FTPPassiveMin),
		"EASYFTP_FTP_PASSIVE_MAX":        fmt.Sprint(cfg.FTPPassiveMax),
		"EASYFTP_FTP_PASSIVE_IP":         cfg.FTPPassiveIP,
		"EASYFTP_FTP_PASSIVE_IP_LAN":     cfg.FTPPassiveLAN,
		"EASYFTP_BIND_ADDR":              cfg.BindAddr,
		"EASYFTP_TLS_MODE":               cfg.TLSMode,
		"EASYFTP_ALLOW_INSECURE_HTTP":    fmt.Sprint(cfg.AllowInsecure),
		"EASYFTP_ACME_EMAIL":             cfg.ACMEEmail,
		"EASYFTP_ACME_CA":                cfg.ACMECA,
		"EASYFTP_TRUSTED_PROXIES":        strings.Join(cfg.TrustedProxies, " "),
		"EASYFTP_SMTP_HOST":              cfg.SMTPHost,
		"EASYFTP_SMTP_PORT":              cfg.SMTPPort,
		"EASYFTP_SMTP_USER":              cfg.SMTPUser,
		"EASYFTP_SMTP_FROM":              cfg.SMTPFrom,
		"EASYFTP_SMTP_TLS":               cfg.SMTPTLS,
		"EASYFTP_MAX_UPLOAD_BYTES":       "",
		"EASYFTP_TUS_CHUNK_BYTES":        fmt.Sprint(cfg.TusChunkBytes),
		"EASYFTP_MIN_FREE_BYTES":         "",
		"EASYFTP_DB_HOST":                cfg.DBHost,
		"EASYFTP_DB_PORT":                fmt.Sprint(cfg.DBPort),
		"EASYFTP_DB_NAME":                cfg.DBName,
		"EASYFTP_SFTPGO_DB_NAME":         cfg.SFTPGoDBName,
		"EASYFTP_DB_SSLMODE":             cfg.DBSSLMode,
		"EASYFTP_CLAMAV_ENABLED":         fmt.Sprint(cfg.ClamAVEnabled),
		"EASYFTP_CLAMAV_ADDR":            cfg.ClamAVAddr,
	}
	if cfg.MaxUploadBytes > 0 {
		m["EASYFTP_MAX_UPLOAD_BYTES"] = fmt.Sprint(cfg.MaxUploadBytes)
	}
	if cfg.MinFreeBytes > 0 {
		m["EASYFTP_MIN_FREE_BYTES"] = fmt.Sprint(cfg.MinFreeBytes)
	}
	if cfg.ClamAVEnabled {
		// Compose reads COMPOSE_PROFILES from --env-file: the clamav service
		// (profile av) then starts with every plain `docker compose up`.
		m["COMPOSE_PROFILES"] = "av"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+m[k])
	}
	return lines
}

func (w *writer) envFile(cfg *config.Config) error {
	header := "# Generated by easyftp init. Contains no secrets (those live in config/secrets/).\n" +
		"# Use with: docker compose --env-file " + w.join(".env") + " -f deploy/docker-compose.yml up -d\n"
	data := []byte(header + strings.Join(envVars(cfg), "\n") + "\n")
	_, err := w.file(w.join(".env"), "env", data, 0o644, 0, w.opts.GID)
	return err
}
