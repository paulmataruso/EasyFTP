// SPDX-License-Identifier: AGPL-3.0-only

// Package authz is the single source of authorization decisions for EasyFTP.
//
// It implements docs/architecture/permissions.md: company capabilities,
// client-team capabilities (with the I8 scope checks), project grants,
// member access, folder rules and the section 3.4 effective-permission
// algorithm.
//
// Everything here is pure and deterministic. There is no database access and
// no call to time.Now: callers pass a Snapshot (plain structs, filled by the
// SQL layer, or by a Store) and the current time.
//
// Failure policy: anything malformed (unknown profile, unknown permission
// name, unparseable folder-rule path, unset member access mode, missing
// client) fails closed, meaning it removes access rather than adding it.
package authz
