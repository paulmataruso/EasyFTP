// SPDX-License-Identifier: AGPL-3.0-only

// Package cadconvert turns DWG and DGN drawings into DXF. It is the whole logic
// of the cadconvert sidecar, which runs the converters (LibreDWG dwg2dxf, GDAL
// ogr2ogr) on untrusted files in a container with no network, a read-only root
// and no access to the data volume (deploy/docker-compose.yml). The worker
// reaches it over a Unix socket (internal/cadpreview). This package depends on
// the standard library only, so that the sidecar binary stays small.
package cadconvert

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Limits of one conversion.
const (
	DefaultMaxInput  = int64(100) << 20
	DefaultMaxOutput = int64(200) << 20
	DefaultTimeout   = 120 * time.Second
	// Address space of the converter process. It is a backstop, the container's
	// memory limit is the real bound; too low and GDAL's libraries hang.
	defaultMemory = int64(2) << 30
)

// Source formats.
const (
	DWG = "dwg"
	DGN = "dgn"
)

// Failure codes, shared with the worker and shown to users as the job detail.
const (
	CodeTooLarge       = "too_large"
	CodeUnsupported    = "unsupported_file"
	CodeDGNv8          = "dgn_v8_unsupported"
	CodeFailed         = "conversion_failed"
	CodeTimeout        = "timeout"
	CodeOutputTooLarge = "output_too_large"
)

// Error is a conversion that failed for a reason tied to the file.
type Error struct {
	Code string
	Log  string // tail of the converter's output, for the sidecar log only
}

func (e *Error) Error() string { return "cadconvert: " + e.Code }

var ole2Magic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// Sniff refuses a file whose first bytes are not of the claimed format, so that
// a converter is never pointed at some other file type (GDAL reads hundreds).
func Sniff(format string, head []byte) error {
	switch format {
	case DWG:
		// "AC1015" and friends; the oldest releases write "AC1.50", "AC2.10" or "MC0.0".
		if bytes.HasPrefix(head, []byte("AC")) || bytes.HasPrefix(head, []byte("MC0.0")) {
			return nil
		}
	case DGN:
		// MicroStation V8 is an OLE2 compound file; no offline converter reads it.
		if bytes.HasPrefix(head, ole2Magic) {
			return &Error{Code: CodeDGNv8}
		}
		// V7 design file (2D, 3D) or cell library.
		for _, m := range [][]byte{{0x08, 0x09, 0xFE, 0x02}, {0xC8, 0x09, 0xFE, 0x02}, {0x08, 0x05, 0x17, 0x00}} {
			if bytes.HasPrefix(head, m) {
				return nil
			}
		}
	}
	return &Error{Code: CodeUnsupported}
}

// Converter runs one conversion at a time in Scratch.
type Converter struct {
	Scratch   string // writable directory, a tmpfs in the container
	Dwg2dxf   string // default "dwg2dxf"
	Ogr2ogr   string // default "ogr2ogr"
	MaxOutput int64
	Timeout   time.Duration
}

func (c *Converter) maxOutput() int64 {
	if c.MaxOutput > 0 {
		return c.MaxOutput
	}
	return DefaultMaxOutput
}

// limitScript applies kernel limits to the converter before exec: CPU seconds,
// address space (KiB), written file size (512 byte blocks), open files, no core.
const limitScript = `ulimit -c 0; ulimit -n 64; ulimit -t "$1"; ulimit -v "$2"; ulimit -f "$3"; shift 3; exec "$@"`

// Convert writes in (already checked by Sniff) as DXF and returns the path of
// the result inside dir, a directory of the caller's under Scratch.
func (c *Converter) Convert(ctx context.Context, format, dir string) (string, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	in, out := filepath.Join(dir, "in."+format), filepath.Join(dir, "out.dxf")
	var argv []string
	switch format {
	case DWG:
		argv = []string{or(c.Dwg2dxf, "dwg2dxf"), "-y", "-o", out, in}
	case DGN:
		// -if pins the input driver. The SQL turns the DGN level number into the
		// DXF layer, so the viewer can toggle levels.
		argv = []string{or(c.Ogr2ogr, "ogr2ogr"), "-if", "DGN", "-f", "DXF", out, in,
			"-sql", "SELECT *, CAST(Level AS character(16)) AS Layer FROM elements"}
	default:
		return "", &Error{Code: CodeUnsupported}
	}
	args := append([]string{"-c", limitScript, "sh",
		strconv.Itoa(int(timeout/time.Second) + 1),
		strconv.FormatInt(defaultMemory/1024, 10),
		strconv.FormatInt(c.maxOutput()/512+1, 10),
	}, argv...)
	cmd := exec.CommandContext(ctx, "/bin/sh", args...)
	cmd.Dir = dir
	// Nothing of the server's environment; GDAL loads no plugin drivers.
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir, "CPL_TMPDIR=" + dir, "GDAL_DRIVER_PATH=disable", "LC_ALL=C.UTF-8",
		// GDAL pulls in OpenBLAS, which reserves buffers for every core.
		"OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1"}
	log := &tailWriter{max: 2048}
	cmd.Stdout, cmd.Stderr = log, log
	// Its own process group, killed as a whole on timeout.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()

	fail := func(code string) (string, error) { return "", &Error{Code: code, Log: log.String()} }
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fail(CodeTimeout)
	}
	fi, serr := os.Lstat(out)
	if serr == nil && fi.Size() > c.maxOutput() {
		return fail(CodeOutputTooLarge)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				switch ws.Signal() {
				case syscall.SIGXFSZ:
					return fail(CodeOutputTooLarge)
				case syscall.SIGXCPU:
					return fail(CodeTimeout)
				}
			}
		}
		return fail(CodeFailed)
	}
	if serr != nil || !fi.Mode().IsRegular() || !IsDXF(out) {
		return fail(CodeFailed)
	}
	return out, nil
}

// IsDXF reports whether path looks like a complete ASCII DXF: it opens with a
// SECTION group (after any 999 comments) and ends with EOF.
func IsDXF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	lines := bytes.Split(head[:n], []byte("\n"))
	i := 0
	for i+1 < len(lines) && string(bytes.TrimSpace(lines[i])) == "999" {
		i += 2
	}
	if i+1 >= len(lines) || string(bytes.TrimSpace(lines[i])) != "0" || string(bytes.TrimSpace(lines[i+1])) != "SECTION" {
		return false
	}
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return false
	}
	tail := make([]byte, min(end, 64))
	if _, err := f.ReadAt(tail, end-int64(len(tail))); err != nil {
		return false
	}
	return bytes.HasSuffix(bytes.TrimSpace(tail), []byte("EOF"))
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// tailWriter keeps the last max bytes written to it.
type tailWriter struct {
	max int
	b   []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailWriter) String() string { return string(t.b) }
