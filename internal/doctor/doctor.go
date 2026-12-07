// SPDX-License-Identifier: AGPL-3.0-only

// Package doctor implements the host and container preflight checks.
package doctor

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// Status of one check.
type Status string

// Check outcomes. Only Fail makes the doctor exit non-zero.
const (
	Pass Status = "PASS"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

// Result is one row of the report.
type Result struct {
	Name   string
	Status Status
	Detail string
}

// Params selects what to inspect.
type Params struct {
	Cfg        *config.Config
	DataDir    string
	SecretsDir string
	// Host is true when run on the host against the full layout: missing
	// secrets are failures there, but expected in a container that mounts only a subset.
	Host bool
}

// Run executes every check.
func Run(p Params) []Result {
	rs := []Result{checkTLS(p.Cfg)}
	rs = append(rs, checkStorage(p)...)
	rs = append(rs, checkSecrets(p)...)
	return rs
}

// Failed reports whether any result is a failure.
func Failed(rs []Result) bool {
	for _, r := range rs {
		if r.Status == Fail {
			return true
		}
	}
	return false
}

// Print renders the table.
func Print(w io.Writer, rs []Result) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tCHECK\tDETAIL")
	for _, r := range rs {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Status, r.Name, r.Detail)
	}
	tw.Flush()
}

func checkTLS(c *config.Config) Result {
	if err := c.CheckTLSRule(); err != nil {
		return Result{"tls-mode", Fail, err.Error()}
	}
	if c.TLSMode == config.TLSHTTP {
		return Result{"tls-mode", Warn, "http mode with explicit opt-in: cleartext transport, trusted LAN or VPN only"}
	}
	return Result{"tls-mode", Pass, c.TLSMode}
}

var dataSubdirs = []string{"projects", "trash", "versions", "staging"}

func checkStorage(p Params) []Result {
	var rs []Result
	devs := map[string]uint64{}
	for _, d := range dataSubdirs {
		var st syscall.Stat_t
		if err := syscall.Stat(filepath.Join(p.DataDir, d), &st); err != nil {
			return append(rs, Result{"same-device", Fail, fmt.Sprintf("cannot stat %s: %v", filepath.Join(p.DataDir, d), err)})
		}
		devs[d] = uint64(st.Dev)
	}
	same := true
	for _, d := range dataSubdirs[1:] {
		same = same && devs[d] == devs[dataSubdirs[0]]
	}
	if same {
		rs = append(rs, Result{"same-device", Pass, strings.Join(dataSubdirs, ", ") + " share one filesystem"})
	} else {
		rs = append(rs, Result{"same-device", Fail, fmt.Sprintf("data subdirectories span filesystems %v; renames across them fail with EXDEV", devs)})
	}
	rs = append(rs, renameProbe(p.DataDir))
	rs = append(rs, freeSpace(p))
	return rs
}

// renameProbe performs the two renames the product depends on: staging to
// projects (upload finalise) and projects to trash (delete).
func renameProbe(dataDir string) Result {
	f, err := os.CreateTemp(filepath.Join(dataDir, "staging"), ".doctor-*")
	if err != nil {
		return Result{"rename-probe", Fail, fmt.Sprintf("cannot write to staging: %v", err)}
	}
	f.Close()
	cur := f.Name()
	defer func() { os.Remove(cur) }()
	for _, dir := range []string{"projects", "trash"} {
		next := filepath.Join(dataDir, dir, filepath.Base(cur))
		if err := os.Rename(cur, next); err != nil {
			return Result{"rename-probe", Fail, fmt.Sprintf("rename into %s failed: %v", dir, err)}
		}
		cur = next
	}
	return Result{"rename-probe", Pass, "staging -> projects -> trash renames succeed"}
}

func freeSpace(p Params) Result {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p.DataDir, &s); err != nil {
		return Result{"free-space", Fail, err.Error()}
	}
	free, total := s.Bavail*uint64(s.Bsize), s.Blocks*uint64(s.Bsize)
	if total == 0 {
		return Result{"free-space", Warn, "filesystem reports zero size"}
	}
	pct := float64(free) / float64(total) * 100
	detail := fmt.Sprintf("%.1f%% free (%d MiB)", pct, free>>20)
	minBytes := uint64(p.Cfg.MinFreeBytes)
	if pct < float64(p.Cfg.MinFreePercent) || (minBytes > 0 && free < minBytes) {
		return Result{"free-space", Fail, detail + ": below the upload-refusal threshold"}
	}
	return Result{"free-space", Pass, detail}
}

func checkSecrets(p Params) []Result {
	var rs []Result
	var bad, missing, ok []string
	for _, name := range config.SecretNames {
		st, err := os.Stat(filepath.Join(p.SecretsDir, name))
		switch {
		case os.IsNotExist(err):
			missing = append(missing, name)
		case err != nil:
			bad = append(bad, name+": "+err.Error())
		case st.Mode().Perm()&0o007 != 0:
			bad = append(bad, fmt.Sprintf("%s is world-accessible (%04o)", name, st.Mode().Perm()))
		case st.Size() == 0:
			bad = append(bad, name+" is empty")
		default:
			ok = append(ok, name)
		}
	}
	if len(bad) > 0 {
		rs = append(rs, Result{"secrets", Fail, strings.Join(bad, "; ")})
	} else {
		rs = append(rs, Result{"secrets", Pass, fmt.Sprintf("%d files, none world-accessible", len(ok))})
	}
	if len(missing) > 0 {
		st := Warn
		if p.Host {
			st = Fail
		}
		rs = append(rs, Result{"secrets-present", st, "missing: " + strings.Join(missing, ", ")})
	}
	return rs
}
