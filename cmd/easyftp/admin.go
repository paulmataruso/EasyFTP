// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/ops"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/service/adminboot"
)

func newAdmin() *cobra.Command {
	cmd := &cobra.Command{Use: "admin", Short: "Portal administration (run inside the app container)"}
	cmd.AddCommand(newAdminBootstrap(), newAdminSFTPGoReset())
	return cmd
}

func newAdminBootstrap() *cobra.Command {
	var (
		o         adminboot.Options
		fromStdin bool
	)
	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Create the portal admin, or reset its password",
		Long: `Creates THE portal admin if none exists; refuses if one exists unless
--reset-password is given. The password must satisfy the password policy
(12-128 characters, not common). Exception: with EASYFTP_TLS_MODE=http and
EASYFTP_ALLOW_INSECURE_HTTP=true a weak password is accepted for a NEW admin,
with a loud warning and an audit event (for LAN test boxes only).

  docker compose exec app easyftp admin bootstrap --username admin --generate
  printf '%s' "$PW" | docker compose exec -T app easyftp admin bootstrap --username admin --password-stdin`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.Username == "" {
				return errors.New("--username is required")
			}
			if fromStdin == o.Generate {
				return errors.New("give exactly one of --password-stdin and --generate")
			}
			if fromStdin {
				b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4096))
				if err != nil {
					return err
				}
				o.Password = strings.TrimRight(string(b), "\r\n")
			}
			cfg, err := loadValidated()
			if err != nil {
				return err
			}
			o.TLSMode, o.AllowInsecureHTTP = cfg.TLSMode, cfg.AllowInsecure
			pool, err := db.NewPool(cmd.Context(), cfg, db.RoleApp)
			if err != nil {
				return err
			}
			defer pool.Close()
			res, err := adminboot.Bootstrap(cmd.Context(), adminboot.Deps{
				DB: pool, Audit: auditlog.NewPGWriter(), Hasher: authn.NewHasher(authn.DefaultParams(), 2), Policy: authn.DefaultPolicy(),
			}, o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if res.WeakAccepted {
				fmt.Fprintln(cmd.ErrOrStderr(), "WARNING: a password that violates the policy was accepted because EASYFTP_TLS_MODE=http and "+
					"EASYFTP_ALLOW_INSECURE_HTTP=true. Do NOT use this on a network you do not fully trust. "+
					"Event security.weak_password_bootstrap was recorded.")
			}
			verb := "created"
			if !res.Created {
				verb = "password reset for"
			}
			fmt.Fprintf(out, "portal admin %q %s (id %s)\n", strings.ToLower(o.Username), verb, res.UserID)
			if res.Password != "" {
				fmt.Fprintf(out, "generated password (shown once, change required at first login): %s\n", res.Password)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Username, "username", "", "admin username (3-64 chars: a-z 0-9 . _ -)")
	f.StringVar(&o.DisplayName, "display-name", "", "display name (default: the username)")
	f.StringVar(&o.Email, "email", "", "email address (optional)")
	f.BoolVar(&fromStdin, "password-stdin", false, "read the password from standard input")
	f.BoolVar(&o.Generate, "generate", false, "generate a random password and print it once")
	f.BoolVar(&o.ResetPassword, "reset-password", false, "allow changing the password of the existing admin")
	return cmd
}

// bootstrapFromEnv creates the admin at `serve` startup when there is none and
// both EASYFTP_BOOTSTRAP_ADMIN_USERNAME and the bootstrap_admin_password
// secret are present. It is a no-op otherwise.
func bootstrapAdminFromEnv(ctx context.Context, d adminboot.Deps, secretsDir string, tlsMode string, allowInsecure bool, log *slog.Logger) {
	user := strings.TrimSpace(os.Getenv("EASYFTP_BOOTSTRAP_ADMIN_USERNAME"))
	if user == "" {
		return
	}
	pw, err := config.ReadSecret(secretsDir, "bootstrap_admin_password")
	if err != nil || pw == "" {
		return
	}
	has, err := adminboot.HasAdmin(ctx, d.DB)
	if err != nil {
		log.Error("admin bootstrap: cannot check for the portal admin", "err", err)
		return
	}
	if has {
		return
	}
	res, err := adminboot.Bootstrap(ctx, d, adminboot.Options{Username: user, Password: pw, TLSMode: tlsMode, AllowInsecureHTTP: allowInsecure})
	if err != nil {
		log.Error("admin bootstrap from environment failed", "err", err)
		return
	}
	log.Warn("portal admin created from EASYFTP_BOOTSTRAP_ADMIN_USERNAME and the bootstrap_admin_password secret; remove the secret file now",
		"username", user, "user_id", res.UserID, "weak_password_accepted", res.WeakAccepted)
}

func newAdminSFTPGoReset() *cobra.Command {
	var f opsFlags
	var yes bool
	cmd := &cobra.Command{
		Use:   "sftpgo-reset",
		Short: "Re-provision SFTPGo's service admin and API key (run on the host; audited)",
		Long: `Recovery for a lost or invalid sftpgo_api_key. Run on the host (it drives docker compose):
stops SFTPGo, deletes EVERY SFTPGo admin and API key, writes a new key to
config/secrets/sftpgo_api_key and a new load file to config/sftpgo/bootstrap.json, starts
SFTPGo, restarts app and worker, verifies the key, and records the reset in the audit log.
SFTPGo users, folders and quotas are untouched. Needs write access to the config directory (sudo).

  sudo easyftp admin sftpgo-reset --dir /srv/easyftp --deploy-dir deploy`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := f.check(); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "This will restart SFTPGo, app and worker in %s and replace the SFTPGo service API key.\n", f.dir)
			if !yes && !confirm(cmd.InOrStdin(), w, "Continue?") {
				return &exitError{code: 1, err: errors.New("aborted")}
			}
			if err := ops.SFTPGoReset(cmd.Context(), ops.SFTPGoResetOptions{Dir: f.dir, DeployDir: f.deployDir, Project: f.project, Log: w}); err != nil {
				return err
			}
			fmt.Fprintln(w, "SFTPGO RESET OK: service identity re-provisioned, key verified, audit event recorded")
			return nil
		},
	}
	f.bind(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}
