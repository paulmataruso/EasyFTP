// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/ops"
	"github.com/paulmataruso/easyftp/internal/version"
)

func newBackup() *cobra.Command {
	var f opsFlags
	var out, dataMode string
	var include, noData bool
	var keep int
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Back up databases, config, secrets, audit archives and (optionally) data",
		Long: "Writes a directory <out>/easyftp-backup-<UTC time>/ holding pg_dump files for the app and SFTPGo\n" +
			"databases, a tar of config/ (secrets, keys, TLS), .env, a tar of audit-archive/ (archives and\n" +
			"anchors.jsonl), optionally the data directory, and manifest.json (versions, schema version,\n" +
			"audit chain head, sha256 of every part). The stack must be running. The backup contains secrets.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := f.check(); err != nil {
				return err
			}
			mode := dataMode
			switch {
			case include && noData:
				return fmt.Errorf("--include-data and --no-data are mutually exclusive")
			case include && mode == "":
				mode = ops.DataTar
			case noData:
				mode = ops.DataNone
			}
			if mode == "" {
				mode = ops.DataNone
			}
			w := cmd.OutOrStdout()
			res, err := ops.Backup(cmd.Context(), ops.BackupOptions{
				Dir: f.dir, Out: out, DeployDir: f.deployDir, Project: f.project, DataMode: mode, Keep: keep,
				Version: version.Version, Commit: version.Commit, Log: w,
			})
			if err != nil {
				return err
			}
			m := res.Manifest
			fmt.Fprintf(w, "\nbackup written: %s\n", res.Dir)
			fmt.Fprintf(w, "  schema version %d, postgres %s, data mode %s\n", m.SchemaVersion, m.Postgres, m.DataMode)
			if m.AuditHead != nil {
				fmt.Fprintf(w, "  audit chain head: seq %d hash %s\n", m.AuditHead.Seq, m.AuditHead.Hash)
			}
			for _, p := range m.Parts {
				fmt.Fprintf(w, "  %-18s %12d bytes  sha256 %s\n", p.Name, p.Bytes, p.SHA256[:16])
			}
			for _, p := range res.Pruned {
				fmt.Fprintf(w, "  retention: removed %s\n", p)
			}
			for _, s := range m.Warnings {
				fmt.Fprintln(w, "warning:", s)
			}
			fmt.Fprintln(w, "warning: copy this backup off the host, and keep audit-archive/anchors.jsonl somewhere root cannot rewrite")
			return nil
		},
	}
	f.bind(cmd)
	cmd.Flags().StringVar(&out, "out", "", "backup output directory (default <dir>/backups)")
	cmd.Flags().BoolVar(&include, "include-data", false, "also archive the data directory (tar; staging and previews excluded)")
	cmd.Flags().BoolVar(&noData, "no-data", false, "skip the data directory (the default, with a warning in the manifest)")
	cmd.Flags().StringVar(&dataMode, "data-mode", "", "data handling: none, tar, or rsync (hardlink snapshot against the previous backup)")
	cmd.Flags().IntVar(&keep, "keep", 7, "retain this many backups, pruning the oldest (0 keeps all)")
	return cmd
}
