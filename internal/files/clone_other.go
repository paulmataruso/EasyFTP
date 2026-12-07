//go:build !linux

package files

import (
	"errors"
	"os"
)

func cloneFile(dst, src *os.File) error { return errors.New("reflink unsupported") }
