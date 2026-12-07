// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/db"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

func newSFTPGo() *cobra.Command {
	cmd := &cobra.Command{Use: "sftpgo", Short: "SFTPGo service identity (run inside the app container)"}
	cmd.AddCommand(newSFTPGoBootstrap(), newSFTPGoRecordReset())
	return cmd
}

func newSFTPGoBootstrap() *cobra.Command {
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Verify SFTPGo accepts the service API key (idempotent, changes nothing)",
		Long: `The service admin easyftp-svc and its API key are provisioned by SFTPGo itself at
startup from the load file written by ` + "`easyftp init`" + ` (config/sftpgo/bootstrap.json;
see docs/architecture/file-transfer.md section 3). This command waits for SFTPGo and
checks that the key in the sftpgo_api_key secret file works. It exits 0 when it does
(the normal, idempotent case) and non-zero with a pointer to
` + "`easyftp admin sftpgo-reset`" + ` when it does not.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadEnv()
			if err != nil {
				return err
			}
			key, err := cfg.Secret(config.SecretSFTPGoAPIKey)
			if err != nil {
				return err
			}
			if err := bootstrap.Check(cmd.Context(), cfg.SFTPGoURL, key, wait); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "sftpgo: service identity %s is provisioned and the API key is valid (no changes)\n", bootstrap.ServiceAdmin)
			return nil
		},
	}
	cmd.Flags().DurationVar(&wait, "wait", 60*time.Second, "how long to wait for SFTPGo to become ready")
	return cmd
}

// newSFTPGoRecordReset is run by `admin sftpgo-reset` (from the host) inside the
// app container to put the reset in the audit log.
func newSFTPGoRecordReset() *cobra.Command {
	return &cobra.Command{
		Use:    "record-reset",
		Short:  "Record an operator-run service identity reset in the audit log",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadEnv()
			if err != nil {
				return err
			}
			pool, err := db.NewPool(cmd.Context(), cfg, db.RoleApp)
			if err != nil {
				return err
			}
			defer pool.Close()
			ev := writer.SystemEvent("security.sftpgo.drift_detected", "cli")
			ev.Metadata = map[string]any{
				"detail": "sftpgo-reset: the SFTPGo service admin and API key were re-provisioned by an operator; every other admin and API key was removed",
			}
			if err := writer.Record(cmd.Context(), pool, ev); err != nil {
				return errors.Join(errors.New("audit log unavailable"), err)
			}
			return nil
		},
	}
}
