// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/httpapi"
	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/platform/logging"
	"github.com/paulmataruso/easyftp/internal/service/adminboot"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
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
			officeSecret, err := cfg.Secret(config.SecretOfficeJWT)
			if err != nil {
				return err
			}
			// Signs office content and callback links; the Document Server never sees it.
			officeLinkKey, err := cfg.Secret(config.SecretSessionKey)
			if err != nil {
				return err
			}
			log := logging.New(os.Stdout, logging.ParseLevel(cfg.LogLevel), secretValues(cfg,
				config.SecretOfficeJWT, config.SecretHook, config.SecretDBApp, config.SecretSessionKey, config.SecretCSRFKey, config.SecretSFTPGoAPIKey)...)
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

			csrfKey, err := cfg.Secret(config.SecretCSRFKey)
			if err != nil {
				return err
			}
			csrf, err := authn.NewCSRF([]byte(csrfKey), cfg.PublicURL)
			if err != nil {
				return err
			}
			proxies, err := parseProxies(cfg.TrustedProxies)
			if err != nil {
				return err
			}
			hasher := authn.NewHasher(authn.DefaultParams(), 4)
			audw := auditlog.NewPGWriter() // the integrator swaps in internal/audit/writer behind auditlog.Writer
			bootstrapAdminFromEnv(ctx, adminboot.Deps{DB: pool, Audit: audw, Hasher: hasher, Policy: authn.DefaultPolicy()},
				cfg.SecretsDir, cfg.TLSMode, cfg.AllowInsecure, log)
			sfKey, err := cfg.Secret(config.SecretSFTPGoAPIKey)
			if err != nil {
				return err
			}
			sgc, err := client.New(client.Config{BaseURL: cfg.SFTPGoURL, APIKey: sfKey})
			if err != nil {
				return err
			}
			builder := provision.NewBuilder(pool)
			cache := hooks.NewCredCache(0)
			prop := provision.New(sgc, builder, cache, provision.Config{Logger: log})
			// The propagation queue and its 2-minute Reconcile loop run here, in the
			// process whose handlers enqueue UserChanged/ProjectChanged and which owns
			// the T11 credential cache that Reconcile and user deletes must invalidate.
			// The worker must not run a second copy (the in-process queue would not see
			// handler events and the cache would not be shared).
			go prop.Start(ctx)
			wire, err := wireServe(ctx, cfg, pool, builder, log)
			if err != nil {
				return err
			}
			defer wire.Close()
			app := httpapi.NewApp(httpapi.Deps{
				Propagator: prop, SFTPGo: sgc, Kill: wire.Monitor,
				Ext: httpapi.Extensions{
					Mail: wire.Mail, Files: wire.Files, Scan: wire.Gate,
					Office:           officeDeps(cfg, pool, wire, []byte(officeSecret), []byte(officeLinkKey), log),
					UploadStagingDir: filepath.Join(cfg.DataRoot, "staging", "tus"),
				},
				DB: pool, TLSMode: cfg.TLSMode, PublicURL: cfg.PublicURL, TrustedProxies: proxies,
				Hasher: hasher, Policy: authn.DefaultPolicy(), CSRF: csrf, Audit: audw, Log: log,
				GuardEnforce: true, ClamAV: cfg.ClamAVEnabled,
			})
			authenticator := app.API.Authenticator()

			// The tus upload endpoint is not part of the OpenAPI surface; it shares
			// the API's session, Origin and CSRF middleware (h_uploads.go).
			apiHandler := httpapi.NewHandler(httpapi.Options{
				TLSMode:           cfg.TLSMode,
				Log:               log,
				API:               app.API,
				Middlewares:       app.Middlewares,
				StrictMiddlewares: app.StrictMiddlewares,
				Checks: []httpapi.Check{
					httpapi.DatabaseCheck(pool),
					httpapi.SchemaCheck(pool, latest),
					httpapi.SFTPGoCheck(cfg.SFTPGoURL),
					httpapi.DataWritableCheck(cfg.DataRoot),
					{Name: "audit", Run: func(context.Context) error { return killswitch.Ready(wire.Monitor) }},
				},
			})
			mux := http.NewServeMux()
			mux.Handle("/uploads/", httpapi.NewUploadHandler(app))
			mux.Handle("/", apiHandler)
			public := httpx.NewServer(cfg.ListenAddr, mux)
			// Abandoned tus uploads are purged here (the purge needs the API's
			// storage and audit wiring); hourly, first run after one interval.
			go func() {
				t := time.NewTicker(time.Hour)
				defer t.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-t.C:
						if n, err := httpapi.PurgeAbandonedUploads(ctx, app); err != nil {
							log.Error("abandoned upload purge failed", "err", err)
						} else if n > 0 {
							log.Info("abandoned uploads purged", "count", n)
						}
					}
				}
			}()
			hook := httpx.NewServer(cfg.HookListenAddr, hooks.New(wire.hookDeps(hooks.Deps{Secret: hookSecret, Log: log, Verifier: authenticator, Accounts: builder,
				Audit: audw, DB: pool, Cache: cache})))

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

// parseProxies reads EASYFTP_TRUSTED_PROXIES entries (CIDRs or single IPs).
func parseProxies(in []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, p := range in {
		p = strings.TrimSpace(p)
		if pf, err := netip.ParsePrefix(p); err == nil {
			out = append(out, pf.Masked())
			continue
		}
		a, err := netip.ParseAddr(p)
		if err != nil {
			return nil, &config.Error{Msg: "EASYFTP_TRUSTED_PROXIES: not an IP or CIDR: " + p}
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}
