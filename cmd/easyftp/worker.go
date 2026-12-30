// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"os"
	"time"

	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/audit/auditcfg"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	sftpgoclient "github.com/paulmataruso/easyftp/internal/sftpgo/client"

	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/platform/logging"
	"github.com/paulmataruso/easyftp/internal/worker"
)

func newWorker() *cobra.Command {
	var healthcheck bool
	cmd := &cobra.Command{
		Use:   "worker",
		Short: "Run the background worker (heartbeat, audit sealer, checkpoints, verification, archival)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if healthcheck {
				return runHealthcheck(cmd.Context())
			}
			cfg, err := loadValidated()
			if err != nil {
				return err
			}
			log := logging.New(os.Stdout, logging.ParseLevel(cfg.LogLevel), secretValues(cfg,
				config.SecretDBWorker, config.SecretOfficeJWT, config.SecretAuditSignature, config.SecretSFTPGoAPIKey, config.SecretSessionKey)...)
			pool, err := db.NewPool(cmd.Context(), cfg, db.RoleWorker)
			if err != nil {
				return err
			}
			defer pool.Close()
			log.Info("worker starting", "id", worker.ID())
			ctx := cmd.Context()
			au, err := startAudit(ctx, cfg, pool, log)
			if err != nil {
				return err // fail closed: no audit pipeline, no worker
			}
			extra, err := extraJobs(ctx, cfg, pool, au, log)
			if err != nil {
				return err
			}
			for _, j := range append(au.Jobs(), extra...) {
				log.Info("worker job registered", "job", j.Name, "interval", j.Interval.String(), "immediate", j.Immediate)
			}
			log.Info("worker loops registered", "loops", "audit.sealer, audit.anchor, audit.killswitch(CloseAllSessions)")
			done := make(chan struct{})
			go func() { defer close(done); au.Run(ctx) }()
			go worker.RunJobs(ctx, log, extra...)
			worker.Run(ctx, pool, worker.ID(), worker.Interval, log)
			<-done
			log.Info("worker stopped")
			return nil
		},
	}
	cmd.Flags().BoolVar(&healthcheck, "healthcheck", false, "exit 0 if the heartbeat is fresh (30s), else 1")
	return cmd
}

// startAudit builds the audit pipeline: sealer, checkpoints, anchoring,
// verification, archival and the kill switch monitor.
func startAudit(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*worker.Audit, error) {
	key, err := auditdb.LoadKey(cfg)
	if err != nil {
		return nil, err
	}
	s, err := auditcfg.Load(ctx, pool, os.Getenv)
	if err != nil {
		return nil, &config.Error{Msg: err.Error()}
	}
	var sessions killswitch.SessionCloser
	if apiKey, err := cfg.Secret(config.SecretSFTPGoAPIKey); err == nil {
		if c, err := sftpgoclient.New(sftpgoclient.Config{BaseURL: cfg.SFTPGoURL, APIKey: apiKey}); err == nil {
			sessions = c
		}
	}
	return worker.NewAudit(ctx, pool, key, s, sessions, log)
}

// runHealthcheck deliberately skips full config validation: it only needs the DB.
func runHealthcheck(ctx context.Context) error {
	cfg, err := config.LoadEnv()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := db.NewPool(ctx, cfg, db.RoleWorker)
	if err != nil {
		return err
	}
	defer pool.Close()
	return worker.Healthcheck(ctx, pool, worker.ID(), worker.MaxAge)
}
