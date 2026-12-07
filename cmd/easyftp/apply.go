// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/ops"
)

func newApply() *cobra.Command {
	var f opsFlags
	var yes, allowHTTP bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply pending transport and protocol settings: re-render .env and SFTPGo config, restart affected services",
		Long: "Reads the transport and protocols settings saved through the API, re-renders .env and\n" +
			"config/sftpgo/sftpgo.json, shows a diff, and (after confirmation) recreates the affected\n" +
			"containers and clears pending_apply. Switching to http mode additionally requires\n" +
			"--allow-insecure-http (it sets EASYFTP_ALLOW_INSECURE_HTTP=true).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := f.check(); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			plan, err := ops.PlanApply(cmd.Context(), ops.ApplyOptions{
				Dir: f.dir, DeployDir: f.deployDir, Project: f.project, AllowInsecureHTTP: allowHTTP, Log: w})
			if err != nil {
				return err
			}
			if plan.Empty() && !plan.Pending {
				fmt.Fprintln(w, "nothing to apply: running configuration already matches the saved settings")
				return nil
			}
			if len(plan.Changes) > 0 {
				fmt.Fprintln(w, "changes:\n  "+strings.Join(plan.Changes, "\n  "))
			}
			fmt.Fprint(w, plan.EnvDiff)
			fmt.Fprint(w, plan.SFTPGoDiff)
			if plan.Empty() {
				fmt.Fprintln(w, "no file changes; pending_apply will be cleared")
			}
			if !yes && !confirm(cmd.InOrStdin(), w, "Apply and restart affected services?") {
				return &exitError{code: 1, err: fmt.Errorf("aborted")}
			}
			if err := plan.Execute(cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintln(w, "applied")
			return nil
		},
	}
	f.bind(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&allowHTTP, "allow-insecure-http", false, "required to switch to http mode (cleartext)")
	return cmd
}
