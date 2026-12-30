// SPDX-License-Identifier: AGPL-3.0-only

// Package cadpreview is the app and worker side of the DWG and DGN previews: the
// job and cache keys, the client of the converter sidecar (internal/cadconvert)
// and the worker that fills DATA_ROOT/previews/<node>/<key>.dxf.
//
// The converted DXF is derived data: never backed up, evicted by the preview
// cache pruning and rebuilt on demand. It is also untrusted: a converter taken
// over by a malicious drawing could answer anything, so it is only size checked,
// cached, and served as an opaque download to the sandboxed viewer.
package cadpreview

import (
	"fmt"
	"path"
	"strings"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
	"github.com/paulmataruso/easyftp/internal/files"
)

// ConverterVersion is part of the job key: bump it when the sidecar image
// changes what it produces (deploy/cadconvert/Dockerfile).
const ConverterVersion = "libredwg-0.15.1"

// Job statuses (app.cad_jobs.status).
const (
	Pending = "pending"
	Running = "running"
	Ready   = "ready"
	Failed  = "failed"
)

// Failure codes of the app and worker side (the sidecar's are in cadconvert).
const (
	CodeUnavailable   = "converter_unavailable"
	CodeDiskFull      = "disk_full"
	CodeSourceChanged = "source_changed"
	CodeSourceMissing = "source_missing"
	CodeInternal      = "internal_error"
)

// Transient reports whether a failure may not happen again, so that a later
// request queues the job once more.
func Transient(code string) bool {
	switch code {
	case CodeUnavailable, CodeDiskFull, CodeSourceChanged, CodeSourceMissing, CodeInternal, "scan_pending", "scan_error", "quarantined":
		return true
	}
	return false
}

// Format is the converter's source format for a file name, or "".
func Format(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".dwg":
		return cadconvert.DWG
	case ".dgn":
		return cadconvert.DGN
	}
	return ""
}

// ContentKey identifies the content of a node.
func ContentKey(n files.Node) string {
	if len(n.Sha256) > 0 {
		return fmt.Sprintf("%x", n.Sha256)
	}
	return fmt.Sprintf("m%d-%d", n.SizeBytes.Int64, n.ModifiedAt.Time.UnixNano())
}

// CacheDir and CachePath locate a converted drawing under DATA_ROOT.
func CacheDir(nodeID string) string { return "previews/" + nodeID }

// CachePath is the DXF of one content of a node.
func CachePath(nodeID, key string) string { return CacheDir(nodeID) + "/" + key + ".dxf" }
