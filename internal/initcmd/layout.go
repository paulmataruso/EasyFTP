// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"io/fs"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

type dirSpec struct {
	rel   []string
	mode  fs.FileMode
	owner string // "app" = UID:GID, "cfg" = root:GID, "root" = root:root, "pg" = 70:70
}

// layout is docker.md section 4.
var layoutSpecs = []dirSpec{
	{[]string{"config"}, 0o750, "cfg"},
	{[]string{"config", "secrets"}, 0o750, "cfg"},
	{[]string{"config", "tls"}, 0o750, "cfg"},
	{[]string{"config", "sftpgo"}, 0o750, "cfg"},
	{[]string{"config", "sftpgo", "keys"}, 0o750, "cfg"},
	{[]string{"data"}, 0o750, "app"},
	{[]string{"data", "projects"}, 0o750, "app"},
	{[]string{"data", "trash"}, 0o750, "app"},
	{[]string{"data", "versions"}, 0o750, "app"},
	{[]string{"data", "quarantine"}, 0o750, "app"},
	{[]string{"data", "staging"}, 0o750, "app"},
	{[]string{"data", "staging", "tus"}, 0o750, "app"},
	{[]string{"data", "staging", "sftpgo-tmp"}, 0o750, "app"},
	{[]string{"data", "homes"}, 0o750, "app"},
	{[]string{"data", "homes", "empty"}, 0o550, "app"},
	{[]string{"data", "branding"}, 0o750, "app"},
	{[]string{"data", "previews"}, 0o750, "app"},
	{[]string{"data", "encrypted"}, 0o750, "app"},
	// postgres:18-alpine runs as UID/GID 70 and only chowns PGDATA, not its parent (the mount point).
	{[]string{"postgres"}, 0o700, "pg"},
	{[]string{"logs"}, 0o755, "root"},
	{[]string{"logs", "sftpgo"}, 0o750, "app"},
	{[]string{"backups"}, 0o700, "app"},
	{[]string{"audit-archive"}, 0o750, "app"},
}

func (w *writer) layout(cfg *config.Config) error {
	if err := w.mkdir(w.opts.Dir, 0o755, 0, 0); err != nil {
		return err
	}
	for _, s := range layoutSpecs {
		uid, gid := w.ids(s.owner)
		if err := w.mkdir(w.join(s.rel...), s.mode, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) ids(owner string) (uid, gid int) {
	switch owner {
	case "app":
		return w.opts.UID, w.opts.GID
	case "cfg":
		return 0, w.opts.GID
	case "pg":
		return 70, 70
	}
	return 0, 0
}
