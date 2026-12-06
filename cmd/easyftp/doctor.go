package main

import (
	"errors"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/doctor"
	"github.com/paulmataruso/easyftp/internal/platform/config"
)

func newDoctor() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check storage, secrets and TLS configuration",
		Long:  "Without --dir the container paths are inspected (EASYFTP_DATA_ROOT, EASYFTP_SECRETS_DIR).\nWith --dir /srv/easyftp the host layout is inspected and missing secrets are failures.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.LoadEnv()
			if err != nil {
				return err
			}
			p := doctor.Params{Cfg: cfg, DataDir: cfg.DataRoot, SecretsDir: cfg.SecretsDir}
			if dir != "" {
				p.Host = true
				p.DataDir = filepath.Join(dir, "data")
				p.SecretsDir = filepath.Join(dir, "config", "secrets")
			}
			rs := doctor.Run(p)
			doctor.Print(cmd.OutOrStdout(), rs)
			if doctor.Failed(rs) {
				// The table already explains the failure; exit 2 is reserved for config
				// errors, but the TLS rule is one, so surface it with its own code.
				for _, r := range rs {
					if r.Name == "tls-mode" && r.Status == doctor.Fail {
						return &config.Error{Msg: r.Detail}
					}
				}
				return &exitError{code: 1, err: errors.New("one or more checks failed")}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "host base directory (e.g. /srv/easyftp)")
	return cmd
}
