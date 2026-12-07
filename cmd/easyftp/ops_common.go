// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// opsFlags are the flags shared by backup, restore and apply.
type opsFlags struct {
	dir, deployDir, project string
}

func (f *opsFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.dir, "dir", "/srv/easyftp", "host base directory")
	cmd.Flags().StringVar(&f.deployDir, "deploy-dir", "deploy", "directory holding docker-compose.yml and its overlays")
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "docker compose project name (default: the compose file's name)")
}

func (f *opsFlags) check() error {
	if _, err := os.Stat(filepath.Join(f.deployDir, "docker-compose.yml")); err != nil {
		return fmt.Errorf("--deploy-dir %q has no docker-compose.yml: %w", f.deployDir, err)
	}
	return nil
}

// confirm asks a yes/no question on stdin.
func confirm(in io.Reader, out io.Writer, prompt string) bool {
	fmt.Fprintf(out, "%s [y/N] ", prompt)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}
