package main

import (
	"context"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/platform/logging"
	"github.com/paulmataruso/easyftp/internal/worker"
)

func newWorker() *cobra.Command {
	var healthcheck bool
	cmd := &cobra.Command{
		Use:   "worker",
		Short: "Run the background worker (heartbeat only in Phase 3)",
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
				config.SecretDBWorker, config.SecretAuditSignature)...)
			pool, err := db.NewPool(cmd.Context(), cfg, db.RoleWorker)
			if err != nil {
				return err
			}
			defer pool.Close()
			log.Info("worker starting", "id", worker.ID())
			worker.Run(cmd.Context(), pool, worker.ID(), worker.Interval, log)
			log.Info("worker stopped")
			return nil
		},
	}
	cmd.Flags().BoolVar(&healthcheck, "healthcheck", false, "exit 0 if the heartbeat is fresh (30s), else 1")
	return cmd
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
