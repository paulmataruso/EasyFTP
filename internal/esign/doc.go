// SPDX-License-Identifier: AGPL-3.0-only

// Package esign is the single-signer PDF signing module: link tokens, the
// signature box, stamping the executed PDF and saving it through the ordinary
// ingest pipeline. Authorization and HTTP live in package httpapi.
//
// The legal weight is deliberately modest: a name, an e-mail address, a time and
// an IP address, recorded in the audit log and printed on the page. No
// cryptographic (PAdES) signature is applied.
package esign
