// SPDX-License-Identifier: AGPL-3.0-only

// Command easyftp is the single EasyFTP binary: API server, worker,
// migrations and host tooling.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// exitError carries a specific process exit code.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err := newRoot().ExecuteContext(ctx)
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "easyftp:", err)
	var ee *exitError
	switch {
	case errors.As(err, &ee):
		os.Exit(ee.code)
	case config.IsConfigError(err):
		os.Exit(2)
	}
	os.Exit(1)
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "easyftp",
		Short:         "EasyFTP file exchange server",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newServe(), newWorker(), newMigrate(), newInit(), newDoctor(), newVersion(), newAudit(), newAdmin(), newBackup(), newRestore(), newApply(), newSFTPGo())
	return root
}
