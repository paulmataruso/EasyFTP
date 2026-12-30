// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import "github.com/paulmataruso/easyftp/internal/office"

// OfficeDeps wires the OnlyOffice integration. Nil: the office operations
// answer 503 `unavailable`.
type OfficeDeps struct {
	Secret []byte // shared JWT secret with the Document Server
	// LinkKey signs content and callback links: an app-only secret, so that the
	// Document Server cannot make links itself.
	LinkKey []byte
	AppURL  string // this app as the Document Server reaches it
	Saver   *office.Saver
}
