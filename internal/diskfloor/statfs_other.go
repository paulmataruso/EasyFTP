//go:build !linux

package diskfloor

import "errors"

func statfs(string) (free, total uint64, err error) { return 0, 0, errors.New("statfs unsupported") }
