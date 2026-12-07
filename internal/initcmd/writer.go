// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

type writer struct {
	opts      Options
	res       *Result
	chownWarn bool
	newKey    bool // a new SFTPGo API key was generated: bootstrap.json must follow
}

func (w *writer) note(path, kind, action string) {
	w.res.Items = append(w.res.Items, Item{Path: path, Kind: kind, Action: action})
}

// own applies ownership best-effort: only root can chown arbitrarily, so a
// non-root run (typically tests or a trial) leaves ownership alone and says so.
func (w *writer) own(path string, uid, gid int) {
	if err := os.Chown(path, uid, gid); err != nil && !w.chownWarn {
		if errors.Is(err, syscall.EPERM) {
			w.chownWarn = true
			w.res.Warnings = append(w.res.Warnings,
				"could not set file ownership (not running as root): re-run `easyftp init` with sudo or chown the tree to the UID:GID before starting the stack")
		}
	}
}

// mkdir creates dir (and parents) with mode and owner. Existing directories
// keep their contents; mode and owner are re-applied.
func (w *writer) mkdir(path string, mode fs.FileMode, uid, gid int) error {
	_, statErr := os.Stat(path)
	if err := os.MkdirAll(path, mode); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	w.own(path, uid, gid)
	action := "created"
	if statErr == nil {
		action = "kept"
	}
	w.note(path, "dir", action)
	return nil
}

// file writes data atomically unless the file exists and Force is off.
// It reports whether the file was written.
func (w *writer) file(path, kind string, data []byte, mode fs.FileMode, uid, gid int) (bool, error) {
	action := "created"
	if _, err := os.Lstat(path); err == nil {
		if !w.opts.Force {
			w.note(path, kind, "kept")
			return false, nil
		}
		action = "overwritten"
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return false, err
	}
	w.own(tmp.Name(), uid, gid)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	w.note(path, kind, action)
	return true, nil
}
