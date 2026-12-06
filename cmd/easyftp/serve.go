package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/httpapi"
	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/platform/logging"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
)

// loadValidated loads the environment and applies every startup rule.
func loadValidated() (*config.Config, error) {
	cfg, err := config.LoadEnv()
	if err != nil {
		return nil, err
	}
	return cfg, cfg.Validate()
}

// secretValues reads the named secrets, for log redaction.
func secretValues(cfg *config.Config, names ...string) []string {
	var out []string
	for _, n := range names {
		if v, err := cfg.Secret(n); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func newServe() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the API server (:8080) and the SFTPGo hook listener (:8081)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadValidated()
			if err != nil {
				return err
			}
			hookSecret, err := cfg.Secret(config.SecretHook)
			if err != nil {
				return err
			}
			log := logging.New(os.Stdout, logging.ParseLevel(cfg.LogLevel), secretValues(cfg,
				config.SecretHook, config.SecretDBApp, config.SecretSessionKey, config.SecretCSRFKey)...)
			ctx := cmd.Context()
			pool, err := db.NewPool(ctx, cfg, db.RoleApp)
			if err != nil {
				return err
			}
			defer pool.Close()
			latest, err := migrations.Latest()
			if err != nil {
				return err
			}

			public := httpx.NewServer(cfg.ListenAddr, httpapi.NewHandler(httpapi.Options{
				TLSMode: cfg.TLSMode,
				Log:     log,
				Checks: []httpapi.Check{
					httpapi.DatabaseCheck(pool),
					httpapi.SchemaCheck(pool, latest),
					httpapi.SFTPGoCheck(cfg.SFTPGoURL),
					httpapi.DataWritableCheck(cfg.DataRoot),
				},
			}))
			hook := httpx.NewServer(cfg.HookListenAddr, hooks.NewHandler(hookSecret, log))

			log.Info("starting", "tls_mode", cfg.TLSMode, "public_url", cfg.PublicURL)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			var wg sync.WaitGroup
			errs := make(chan error, 2)
			for _, s := range []*http.Server{public, hook} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := httpx.Run(ctx, s, 15*time.Second, log); err != nil {
						errs <- fmt.Errorf("%s: %w", s.Addr, err)
						cancel() // one listener failing takes the process down
					}
				}()
			}
			wg.Wait()
			close(errs)
			return <-errs
		},
	}
}
