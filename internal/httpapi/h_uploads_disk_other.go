//go:build !linux

package httpapi

import "errors"

// upDiskFree is unsupported off Linux; the disk floor check is skipped.
func upDiskFree(string) (free, total uint64, err error) {
	return 0, 0, errors.New("statfs unsupported")
}
