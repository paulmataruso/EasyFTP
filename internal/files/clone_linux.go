// SPDX-License-Identifier: AGPL-3.0-only

//go:build linux

package files

import (
	"os"
	"syscall"
)

const ficlone = 0x40049409 // FICLONE ioctl

// cloneFile makes dst a reflink of src (XFS, btrfs); it fails on other filesystems.
func cloneFile(dst, src *os.File) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, dst.Fd(), ficlone, src.Fd())
	if e != 0 {
		return e
	}
	return nil
}
