// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/ops"
)

func newRestore() *cobra.Command {
	var f opsFlags
	var from string
	var yes bool
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore a backup (stops the stack, replaces config, databases and data, restarts, verifies the audit chain)",
		Long: "Verifies the backup's sha256 digests and schema version first, then stops the stack and replaces\n" +
			"config/, audit-archive/, data/ (when the backup has it) and both databases. Existing directories are\n" +
			"renamed to <name>.pre-restore-<time>, never deleted. After restart it runs migrations, then\n" +
			"`audit verify`, and checks the restored chain head equals or extends the backup's.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if from == "" {
				return fmt.Errorf("--from is required")
			}
			if err := f.check(); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			m, err := ops.PreflightRestore(from, f.dir, nil)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "backup %s\n  taken %s, easyftp %s, schema %d, data mode %s, all part digests verified\n", from, m.CreatedAt, m.EasyFTP, m.SchemaVersion, m.DataMode)
			if m.AuditHead != nil {
				fmt.Fprintf(w, "  audit chain head at backup: seq %d\n", m.AuditHead.Seq)
			}
			fmt.Fprintf(w, "This will STOP the stack in %s and REPLACE its databases, config and secrets", f.dir)
			if m.Part("data") != nil {
				fmt.Fprint(w, " and data")
			}
			fmt.Fprintln(w, ".")
			if !yes && !confirm(cmd.InOrStdin(), w, "Continue?") {
				return &exitError{code: 1, err: fmt.Errorf("aborted")}
			}
			rep, err := ops.Restore(cmd.Context(), ops.RestoreOptions{From: from, Dir: f.dir, DeployDir: f.deployDir, Project: f.project, Log: w})
			if rep != nil {
				fmt.Fprintln(w, "\nrestore report")
				for _, d := range rep.MovedAside {
					fmt.Fprintf(w, "  moved aside: %s (delete when satisfied; it holds the pre-restore state)\n", d)
				}
				if rep.RestoredHead != nil {
					fmt.Fprintf(w, "  audit chain head after restore: seq %d\n", rep.RestoredHead.Seq)
				}
				if rep.AuditVerifyOut != "" {
					fmt.Fprint(os.Stdout, rep.AuditVerifyOut)
				}
				for _, n := range rep.Notes {
					fmt.Fprintln(w, "  note:", n)
				}
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(w, "  RESTORE OK: audit verify passed and the chain head matches the backup")
			return nil
		},
	}
	f.bind(cmd)
	cmd.Flags().StringVar(&from, "from", "", "backup directory to restore")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}
