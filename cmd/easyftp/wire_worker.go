// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/cadpreview"
	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"github.com/paulmataruso/easyftp/internal/encshare"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/reconcile"
	"github.com/paulmataruso/easyftp/internal/notify"
	"github.com/paulmataruso/easyftp/internal/office"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/preview"
	"github.com/paulmataruso/easyftp/internal/scan"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/worker"
)

// extraJobs assembles every job beyond the audit pipeline: mail, protocol
// capture, storage jobs and admin notifications. The audit jobs (sealer,
// partitions, archive, verify) and the kill switch CloseAllSessions loop are
// already started by worker.Audit.Run; the provision Reconcile stays in serve.
func extraJobs(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, au *worker.Audit, log *slog.Logger) ([]worker.Job, error) {
	var jobs []worker.Job

	mailer, _, err := mailerFor(cfg, pool, log)
	if err != nil {
		return nil, err
	}
	jobs = append(jobs, worker.MailJobs(mailer, log)...)

	apiKey, err := cfg.Secret(config.SecretSFTPGoAPIKey)
	if err != nil {
		return nil, err
	}
	sgc, err := client.New(client.Config{BaseURL: cfg.SFTPGoURL, APIKey: apiKey})
	if err != nil {
		return nil, err
	}
	builder := provision.NewBuilder(pool)
	ftpPlain := func(ctx context.Context) (bool, error) {
		p, err := builder.Protocols(ctx)
		return p.FTP, err
	}
	jobs = append(jobs, worker.CaptureJobs(worker.CaptureConfig{Pool: pool, SFTPGo: sgc, FTPPlain: ftpPlain, Log: log})...)

	fs, err := files.OpenFS(cfg.DataRoot)
	if err != nil {
		return nil, err
	}
	fsvc := files.New(pool, fs, files.DBSettings{DB: pool, ClamEnabled: cfg.ClamAVEnabled}, log)
	fj := &worker.FileJobs{
		Files: fsvc, Log: log,
		Reconciler: &reconcile.Reconciler{Files: fsvc, Log: log},
		Previews:   &preview.Previewer{Root: fs.Root()},
	}
	// The scanner is always built: it only finds work once antivirus is enabled
	// (env default or the antivirus.enabled setting), so an idle clamd costs nothing.
	fj.Scanner = &scan.Scanner{Files: fsvc, Engine: &scan.Client{Addr: cfg.ClamAVAddr}, Log: log}
	jobs = append(jobs, fj.Jobs()...)
	jobs = append(jobs, worker.Job{Name: "encrypted_share_sweep", Interval: time.Hour, Immediate: true, Run: func(ctx context.Context) error {
		_, err := encshare.Sweep(ctx, sqlc.New(pool), fs.Root(), time.Now())
		return err
	}})

	officeSecret, err := cfg.Secret(config.SecretOfficeJWT)
	if err != nil {
		return nil, err
	}
	linkKey, err := cfg.Secret(config.SecretSessionKey)
	if err != nil {
		return nil, err
	}
	jobs = append(jobs, officeJobs(cfg, pool, au, fsvc, []byte(officeSecret), []byte(linkKey), log)...)
	jobs = append(jobs, cadJobs(cfg, pool, au, fsvc, fs.Root(), log)...)

	// The tus abandoned-upload purge runs in serve (it needs the API wiring).

	// Admin email notifications. The kill switch callback runs inside Evaluate,
	// so it only hands off to a goroutine that retries until the store accepts writes.
	au.Monitor.OnChange(func(old, cur killswitch.State) {
		if cur.Level != killswitch.Tripped || old.Reason == "audit health not yet evaluated" {
			return
		}
		go notifyKillSwitch(ctx, pool, cur, log)
	})
	// system.startup once per worker start, and security.insecure_transport at
	// startup and daily while http mode is active (security.md T37).
	tn := &transportNotice{pool: pool, mode: cfg.TLSMode}
	jobs = append(jobs, worker.Job{Name: "audit.transport_notice", Interval: time.Hour, Immediate: true, Run: tn.run})

	// "Verify now" from the API: the app role cannot run the verifier (no
	// signing key, no write on verification_runs), so it leaves a request in
	// app.settings and this job runs it.
	jobs = append(jobs, worker.Job{Name: "audit.verify_requests", Interval: 15 * time.Second, Immediate: true, Run: func(ctx context.Context) error {
		return runVerifyRequest(ctx, pool, au, log)
	}})
	jobs = append(jobs, worker.Job{Name: "audit.mismatch_notify", Interval: 5 * time.Minute, Immediate: true, Run: func(ctx context.Context) error {
		return notifyMismatch(ctx, pool, log)
	}})
	return jobs, nil
}

// officeJobs runs file conversions and releases stale "being edited" locks.
func officeJobs(cfg *config.Config, pool *pgxpool.Pool, au *worker.Audit, fsvc *files.Service, secret, linkKey []byte, log *slog.Logger) []worker.Job {
	q := sqlc.New(pool)
	ds := &office.Client{BaseURL: cfg.OfficeURL, Secret: secret}
	gate := &scan.Gate{DB: pool, Settings: fsvc.Settings}
	floor := &diskfloor.Floor{Dir: cfg.DataRoot, Load: diskfloor.FromDB(pool)}
	runner := &office.Runner{
		Jobs: q, Files: fsvc, Open: fsvc.OpenFile, DS: ds, LinkKey: linkKey, AppURL: cfg.OfficeAppURL,
		Perms: office.DBPerms(pool, authz.Authorizer{Store: authzstore.New(pool)}),
		Scan: func(ctx context.Context, n files.Node) (string, error) {
			d, err := gate.CheckNode(ctx, n)
			if err != nil || d.Allowed {
				return "", err
			}
			return d.Reason, nil
		},
		Floor: floor.Check,
		Quota: func(ctx context.Context, projectID pgtype.UUID, size int64) (bool, error) {
			qt, err := q.UploadsProjectQuota(ctx, projectID)
			if err != nil {
				return false, err
			}
			return !qt.QuotaBytes.Valid || qt.UsedBytes+qt.ReservedBytes+size <= qt.QuotaBytes.Int64, nil
		},
		Writable:   func() bool { return killswitch.Ready(au.Monitor) == nil },
		Tx:         office.PGTx,
		Record:     func(ctx context.Context, ev *audit.Event) error { return writer.Record(ctx, pool, ev) },
		StagingDir: officeStaging(cfg), Log: log,
	}
	return []worker.Job{
		{Name: "file_convert", Interval: 2 * time.Second, Immediate: true, Run: func(ctx context.Context) error {
			for { // drain the queue
				ran, err := runner.RunOnce(ctx)
				if err != nil || !ran || ctx.Err() != nil {
					return err
				}
			}
		}},
		{Name: "office_session_reap", Interval: 5 * time.Minute, Run: func(ctx context.Context) error {
			return office.Reap(ctx, q, ds, time.Now())
		}},
	}
}

// cadJobs converts DWG and DGN drawings for the viewer through the sidecar.
func cadJobs(cfg *config.Config, pool *pgxpool.Pool, au *worker.Audit, fsvc *files.Service, root *os.Root, log *slog.Logger) []worker.Job {
	q := sqlc.New(pool)
	gate := &scan.Gate{DB: pool, Settings: fsvc.Settings}
	floor := &diskfloor.Floor{Dir: cfg.DataRoot, Load: diskfloor.FromDB(pool)}
	runner := &cadpreview.Runner{
		Jobs: q, Sidecar: cadpreview.NewClient(cfg.CADConvertSocket), Open: fsvc.OpenFile,
		Scan: func(ctx context.Context, n files.Node) (string, error) {
			d, err := gate.CheckNode(ctx, n)
			if err != nil || d.Allowed {
				return "", err
			}
			return d.Reason, nil
		},
		Floor: floor.Check, Root: root, Log: log,
	}
	return []worker.Job{
		{Name: "cad_convert", Interval: 2 * time.Second, Immediate: true, Run: func(ctx context.Context) error {
			for { // drain the queue
				if killswitch.Ready(au.Monitor) != nil {
					return nil
				}
				ran, err := runner.RunOnce(ctx)
				if err != nil || !ran || ctx.Err() != nil {
					return err
				}
			}
		}},
		{Name: "cad_job_purge", Interval: time.Hour, Run: q.PurgeCADJobs},
	}
}

func notifyKillSwitch(ctx context.Context, pool *pgxpool.Pool, st killswitch.State, log *slog.Logger) {
	key := "t" + strconv.FormatInt(st.Since.Unix(), 10)
	for attempt := 0; attempt < 30 && ctx.Err() == nil; attempt++ {
		err := store.WithTx(ctx, pool, func(tx pgx.Tx) error {
			return notify.KillSwitchActivated(ctx, tx, st.Reason, "system", key)
		})
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
	log.Error("kill switch notification not delivered", "reason", st.Reason)
}

// notifyMismatch emails admins when the latest verification run found a
// mismatch. The dedupe key is the run's finish time, so each run mails once
// however often this job looks, and API or CLI triggered runs are covered too.
func notifyMismatch(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	last, err := verifier.GetLastRun(ctx, pool)
	if err != nil || last == nil || last.Result != "mismatch" {
		return err
	}
	if time.Since(last.FinishedAt) > 24*time.Hour {
		return nil
	}
	detail := fmt.Sprintf("audit verification found a mismatch at sequence %d (run finished %s)", last.FirstBadSeq, last.FinishedAt.UTC().Format(time.RFC3339))
	return store.WithTx(ctx, pool, func(tx pgx.Tx) error {
		return notify.AuditMismatch(ctx, tx, detail, strconv.FormatInt(last.FinishedAt.Unix(), 10))
	})
}

// runVerifyRequest runs a pending API verification request (section
// audit_verify_request, written by startVerification) once.
func runVerifyRequest(ctx context.Context, pool *pgxpool.Pool, au *worker.Audit, log *slog.Logger) error {
	var req struct {
		ID          string    `json:"id"`
		RequestedAt time.Time `json:"requested_at"`
		Full        bool      `json:"full"`
	}
	err := pool.QueryRow(ctx, `SELECT value->>'id', (value->>'requested_at')::timestamptz, COALESCE((value->>'full')::boolean, false)
		FROM app.settings WHERE section = 'audit_verify_request'`).Scan(&req.ID, &req.RequestedAt, &req.Full)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Stale requests (the API stops reporting them as pending after its window) are ignored.
	if req.ID == "" || time.Since(req.RequestedAt) > verifyRequestWindow {
		return nil
	}
	var started bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.verification_runs WHERE started_at >= $1)`, req.RequestedAt).Scan(&started); err != nil {
		return err
	}
	if started {
		return nil
	}
	log.Info("running requested audit verification", "request_id", req.ID, "deep", req.Full)
	_, err = au.VerifyNow(ctx, "manual", req.Full)
	return err
}

// verifyRequestWindow matches the API's auditVerifyWindow (h_auditapi.go).
const verifyRequestWindow = time.Hour

// transportNotice records the transport mode in the audit log: system.startup
// (metadata transport) once per start, and security.insecure_transport at
// start and then every 24 hours while the mode is http. A failed write is
// retried on the next hourly run.
type transportNotice struct {
	pool         *pgxpool.Pool
	mode         string
	started      bool
	lastInsecure time.Time
}

func (t *transportNotice) run(ctx context.Context) error {
	if !t.started {
		ev := writer.SystemEvent("system.startup", "worker")
		ev.Metadata = map[string]any{"transport": t.mode}
		if err := writer.Record(ctx, t.pool, ev); err != nil {
			return err
		}
		t.started = true
	}
	if t.mode != config.TLSHTTP || time.Since(t.lastInsecure) < 24*time.Hour {
		return nil
	}
	ev := writer.SystemEvent("security.insecure_transport", "worker")
	ev.Metadata = map[string]any{"mode": t.mode, "note": "plain HTTP is active: credentials, cookies and files cross the network unencrypted"}
	if err := writer.Record(ctx, t.pool, ev); err != nil {
		return err
	}
	t.lastInsecure = time.Now()
	return nil
}
