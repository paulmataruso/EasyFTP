// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/auditcfg"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi"
	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/office"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/scan"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// mailerFor builds the outbox mailer used by both processes. The SMTP settings
// come from app.settings (SettingsConfig); the password is sealed with a key
// derived from session_key.
func mailerFor(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*mail.Mailer, []byte, error) {
	sk, err := cfg.Secret(config.SecretSessionKey)
	if err != nil {
		return nil, nil, err
	}
	key := []byte(sk)
	return &mail.Mailer{
		DB: pool, Config: mail.SettingsConfig(pool, key),
		BaseURL: func() string { return cfg.PublicURL },
		Sender:  &mail.Sender{}, Log: log,
	}, key, nil
}

// mailAdapter implements httpapi.MailService over *mail.Mailer so the session
// key never enters httpapi.
type mailAdapter struct {
	*mail.Mailer
	key []byte
}

func (m mailAdapter) SealPassword(pw string) (string, error) { return mail.SealPassword(m.key, pw) }

// scanGateAdapter adapts scan.Gate (pgtype.UUID) to hooks.ScanGate (string ids).
type scanGateAdapter struct{ g *scan.Gate }

func (a scanGateAdapter) Allowed(ctx context.Context, projectID, path string) (bool, error) {
	id, err := ids.Parse(projectID)
	if err != nil {
		return false, err
	}
	return a.g.Allowed(ctx, pgtype.UUID(id), path)
}

// dataDirProber says whether a path SFTPGo reports is a directory. Rename and
// copy payloads do not say, and capture runs it after the operation. Both
// containers mount the same data root, so a stat is authoritative; paths
// outside the data root are unknown.
// TODO(files): swap for the files-index IsDir helper once the handler agent exports it.
func dataDirProber(dataRoot string) capture.DirProber {
	root := filepath.Clean(dataRoot)
	return func(p string) (bool, bool) {
		p = filepath.Clean(p)
		if p != root && !strings.HasPrefix(p, root+string(filepath.Separator)) {
			return false, false
		}
		st, err := os.Lstat(p)
		if err != nil {
			return false, false
		}
		return st.IsDir(), true
	}
}

// serveWiring is everything serve adds on top of the core handlers.
type serveWiring struct {
	Monitor *killswitch.Monitor
	Files   *files.Service
	Gate    *scan.Gate
	Mail    httpapi.MailService
	Capture *capture.Recorder
	Index   *hookIndexer
	Authz   authz.Authorizer
	Floor   *diskfloor.Floor
	Close   func()
}

// wireServe builds the services shared by the API and the hook listener and
// starts the kill switch monitor. The monitor fails closed until its first
// evaluation completes.
func wireServe(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, builder *provision.Builder, log *slog.Logger) (*serveWiring, error) {
	w := &serveWiring{}
	lagTrip := auditcfg.Defaults().LagTrip
	if s, err := auditcfg.Load(ctx, pool, os.Getenv); err == nil {
		lagTrip = s.LagTrip
	} else {
		log.Warn("audit settings not loadable in serve, using default kill switch lag", "err", err)
	}
	w.Monitor = killswitch.New(pool, killswitch.SQLProbe(pool), killswitch.Config{LagTrip: lagTrip}, log)
	go w.Monitor.Run(ctx)

	fs, err := files.OpenFS(cfg.DataRoot) // creates projects/, staging/tus, previews/ ...
	if err != nil {
		return nil, err
	}
	w.Close = func() { _ = fs.Close() }
	settings := files.DBSettings{DB: pool, ClamEnabled: cfg.ClamAVEnabled}
	w.Files = files.New(pool, fs, settings, log)
	w.Gate = &scan.Gate{DB: pool, Settings: settings}
	w.Index = newHookIndexer(w.Files, log)

	if m, key, err := mailerFor(cfg, pool, log); err == nil {
		w.Mail = mailAdapter{Mailer: m, key: key}
	} else {
		log.Warn("mail service unavailable", "err", err)
	}
	w.Floor = &diskfloor.Floor{Dir: cfg.DataRoot, Load: diskfloor.FromDB(pool)}
	w.Authz = authz.Authorizer{Store: authzstore.NewCached(pool)} // revision-keyed (migration 00025)
	w.Capture = &capture.Recorder{
		DB: pool, Resolver: capture.PGResolver{DB: pool}, Log: log,
		FTPPlain: func(ctx context.Context) (bool, error) {
			p, err := builder.Protocols(ctx)
			return p.FTP, err
		},
		IsDir: dataDirProber(cfg.DataRoot),
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataRoot, "branding"), 0o750); err != nil {
		return nil, err
	}
	httpapi.ConfigureSettings(httpapi.SettingsConfig{BrandingDir: filepath.Join(cfg.DataRoot, "branding")})
	return w, nil
}

// officeDeps wires the OnlyOffice endpoints and the save-back.
func officeDeps(cfg *config.Config, pool *pgxpool.Pool, w *serveWiring, secret, linkKey []byte, log *slog.Logger) *httpapi.OfficeDeps {
	return &httpapi.OfficeDeps{Secret: secret, LinkKey: linkKey, AppURL: cfg.OfficeAppURL, Saver: &office.Saver{
		Sessions: sqlc.New(pool), Files: w.Files, DS: &office.Client{BaseURL: cfg.OfficeURL, Secret: secret},
		Perms: office.DBPerms(pool, w.Authz), Floor: w.Floor.Check,
		Writable:   func() bool { return killswitch.Ready(w.Monitor) == nil },
		Tx:         office.PGTx,
		Record:     func(ctx context.Context, ev *audit.Event) error { return writer.Record(ctx, pool, ev) },
		StagingDir: officeStaging(cfg), Log: log,
	}}
}

func officeStaging(cfg *config.Config) string {
	return filepath.Join(cfg.DataRoot, "staging", "office")
}

// hookDeps fills the capture, kill switch, authorization and scan fields.
func (w *serveWiring) hookDeps(d hooks.Deps) hooks.Deps {
	d.Capture, d.Kill, d.Authz, d.Scan = w.Capture, w.Monitor, w.Authz, scanGateAdapter{w.Gate}
	d.KillSwitch = killAllow{w.Monitor}
	d.Index = w.Index
	d.Floor = w.Floor
	return d
}

// killAllow adapts the monitor to hooks.KillSwitch (login denial on trip).
type killAllow struct{ m *killswitch.Monitor }

func (k killAllow) Allow() bool { return k.m.State().Allow() }
