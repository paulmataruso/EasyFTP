// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/scan"
	sftpgoclient "github.com/paulmataruso/easyftp/internal/sftpgo/client"
)

// SFTPGoAdmin is the slice of the SFTPGo REST client the API needs.
type SFTPGoAdmin interface {
	ListConnections(ctx context.Context) ([]sftpgoclient.Connection, error)
	CloseConnection(ctx context.Context, id string) error
	CloseUserConnections(ctx context.Context, username string) (int, error)
	Healthz(ctx context.Context) error
}

// KillSwitch reports the audit kill-switch state (killswitch.Monitor implements it).
type KillSwitch = killswitch.Checker

// Extensions holds services that later phases add. Each area adds ONE field
// here, typed with an interface declared in that area's own file
// (h_<area>_deps.go), so parallel work does not collide on Deps.
type Extensions struct {
	// Mail powers sendTestEmail, retryEmail and secret sealing for the email
	// settings (declared in h_settings_deps.go).
	Mail MailService

	// Files is the storage core (index, trash, versions, quarantine, ingest).
	// It does no authorization: handlers authorize first.
	Files *files.Service
	// Office is the OnlyOffice integration (declared in h_office_deps.go).
	Office *OfficeDeps
	// Scan answers whether a file may be downloaded (D9 hold until scanned).
	Scan *scan.Gate
	// UploadStagingDir is where tus uploads are assembled before ingest.
	UploadStagingDir string
}
