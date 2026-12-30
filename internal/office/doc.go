// SPDX-License-Identifier: AGPL-3.0-only

// Package office integrates the OnlyOffice Document Server: editor configs and
// their signed links, the save-back callback, document conversion and the
// conversion job runner (including image to PDF, which OnlyOffice does not do).
//
// Trust: the app and the Document Server share one HS256 secret. Every request
// the app sends is signed, and every request the Document Server sends is
// verified. Links handed to the Document Server are additionally short lived
// HMAC tokens of the app's own (a key derived from that secret), bound to one
// node or edit session.
//
// Like internal/files, this package does not decide who may call it: the API
// authorizes first. The save-back and the conversion runner act later, on
// behalf of a user, so they re-check that user's permissions through Perms.
package office
