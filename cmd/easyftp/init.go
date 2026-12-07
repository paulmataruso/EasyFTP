// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/initcmd"
)

func newInit() *cobra.Command {
	var o initcmd.Options
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create the host layout, secrets, keys, certificate and configuration",
		Long: "Creates the directory tree, generates secrets, SFTP host keys and a self-signed FTPS certificate,\n" +
			"renders the SFTPGo configuration and writes .env. Existing secrets, keys and files are never\n" +
			"overwritten unless --force is given. Run as root so ownership can be applied.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := initcmd.Run(o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			counts := map[string]int{}
			for _, it := range res.Items {
				counts[it.Action]++
				if it.Kind != "dir" || it.Action != "kept" {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", it.Action, it.Kind, it.Path)
				}
			}
			tw.Flush()
			fmt.Fprintf(out, "\n%d created, %d kept, %d overwritten\n", counts["created"], counts["kept"], counts["overwritten"])
			fmt.Fprintf(out, "TLS mode %s, public URL %s\n", res.Env.TLSMode, res.Env.PublicURL)
			for _, w := range res.Warnings {
				fmt.Fprintln(out, "warning:", w)
			}
			fmt.Fprintf(out, "next: docker compose --env-file %s/.env -f deploy/docker-compose.yml up -d\n", o.Dir)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Dir, "dir", "/srv/easyftp", "base directory")
	f.StringVar(&o.TLSMode, "tls-mode", "acme", "acme, selfsigned, http or external")
	f.StringVar(&o.Hostname, "public-hostname", "", "public DNS name or IP (names the FTPS certificate)")
	f.StringVar(&o.PublicURL, "public-url", "", "canonical base URL (default: derived from hostname, mode and port)")
	f.StringVar(&o.BindAddr, "bind-addr", "0.0.0.0", "interface address for published ports")
	f.IntVar(&o.HTTPPort, "http-port", 80, "published HTTP port")
	f.IntVar(&o.HTTPSPort, "https-port", 443, "published HTTPS port")
	f.IntVar(&o.SFTPPort, "sftp-port", 2222, "published SFTP port")
	f.IntVar(&o.FTPPort, "ftp-port", 21, "published explicit-FTPS port (with --ftp-enabled)")
	f.IntVar(&o.FTPSImplicit, "ftps-implicit-port", 0, "implicit-FTPS port shown to users (0 = off)")
	f.StringSliceVar(&o.TrustedProxies, "trusted-proxies", nil, "CIDRs/IPs whose X-Forwarded-For is trusted (default: the compose backend network)")
	f.StringVar(&o.ACMEEmail, "acme-email", "", "ACME account email (required in acme mode)")
	f.BoolVar(&o.AllowInsecure, "allow-insecure-http", false, "required with --tls-mode http")
	f.BoolVar(&o.FTPEnabled, "ftp-enabled", false, "enable explicit FTPS in the SFTPGo config")
	f.BoolVar(&o.ClamAVEnabled, "clamav", false, "enable ClamAV scanning (starts the clamav service, profile av; about 1-3 GB RAM)")
	f.IntVar(&o.UID, "uid", 1000, "runtime user id for app, worker and sftpgo")
	f.IntVar(&o.GID, "gid", 1000, "runtime group id")
	f.BoolVar(&o.Force, "force", false, "overwrite existing secrets, keys and generated files")
	return cmd
}
