// SPDX-License-Identifier: AGPL-3.0-only

// Package version holds build metadata injected through -ldflags.
package version

var (
	// Version is the release version; "dev" for local builds.
	Version = "dev"
	// Commit is the VCS commit the binary was built from.
	Commit = "unknown"
)
