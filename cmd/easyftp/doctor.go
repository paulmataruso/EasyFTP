// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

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
			get := os.Getenv
			if dir != "" {
				// Host mode: the generated .env supplies settings missing from the environment.
				if envf := readDotEnv(filepath.Join(dir, ".env")); len(envf) > 0 {
					get = func(k string) string {
						if v := os.Getenv(k); v != "" {
							return v
						}
						return envf[k]
					}
				}
			}
			cfg, err := config.Load(get)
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

// readDotEnv parses simple KEY=VALUE lines (comments and blanks skipped). A missing file yields nil.
func readDotEnv(path string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok {
			m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return m
}
