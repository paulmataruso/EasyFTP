# API guide

EasyFTP exposes the same HTTP API to its web app and to integrators. This page covers what you need to call it from a script or another system. The OpenAPI 3.1 specification, [api/openapi.yaml](../api/openapi.yaml), is the reference for every operation, parameter and schema; this guide only explains the conventions around it.

Contents:

- [Basics](#basics)
- [Authentication](#authentication)
- [Errors](#errors)
- [Pagination, versioning and limits](#pagination-versioning-and-limits)
- [Uploads with tus](#uploads-with-tus)
- [Downloads](#downloads)
- [Worked examples](#worked-examples)

## Basics

| Item | Value |
|---|---|
| Base path | `/api/v1` on the portal's own address, for example `https://files.example.com/api/v1` |
| Format | JSON (`application/json`), `snake_case` properties, UUID identifiers, RFC 3339 UTC timestamps, sizes in bytes |
| Outside the base path | `/uploads/` (tus uploads) and `/dav` (WebDAV, see [user-guide.md](user-guide.md)). `/healthz` and `/readyz` are internal and not routed |
| Public probe | `GET /api/v1/meta` returns `version`, `tls_mode` and `insecure_transport` without signing in |
| Request ID | Every response has an `X-Request-Id`. You may send your own (up to 64 characters of letters, digits, `-`, `_`, `.`); it is echoed in errors and recorded in the audit log |
| Content type | Requests with a body must be `application/json` (multipart only for branding assets); otherwise 415 `unsupported_media_type` |

Files and folders are addressed by node ID, not by path. There is no CORS support: the API is meant to be called from the portal's own origin or from non-browser clients.

## Authentication

The API has **one credential: the session cookie.** There are no API tokens, personal access tokens, bearer tokens or API keys in 1.0.0. A script signs in as an ordinary user (ideally a dedicated client or staff user with the minimum grants) and then behaves like a browser. It has the same permissions, the same lockout rules and the same audit trail as that user, and all of its actions are recorded under that user's name.

The flow:

1. `POST /api/v1/auth/login` with `{"username": "...", "password": "..."}`. The username field also accepts the email address. A 200 response sets the session cookie and returns the session document including `csrf_token`. This request needs the `Origin` header but no CSRF token.
2. Keep the cookie. It is named `__Host-ef_session` over HTTPS and `ef_session` in `http` mode; it is `HttpOnly`, `SameSite=Lax`.
3. On every request that changes state (anything other than GET, HEAD or OPTIONS) send:
   - `X-CSRF-Token: <csrf_token>`, from the login response or from `GET /api/v1/auth/session` (the token is stable for the life of the session);
   - `Origin: <public origin>`, exactly `scheme://host[:port]` of the portal's public URL (for example `https://files.example.com`). A missing or different `Origin` is refused with 403 `origin_invalid`, and a missing or wrong token with 403 `csrf_invalid`.
4. Idle time is extended by each authenticated request. Defaults: portal admin and company staff 30 minutes idle and 12 hours absolute, client users 8 hours idle and 14 days absolute (adjustable in **Settings**, **Security and sessions**). When a session ends the API answers 401 `unauthenticated`; sign in again.
5. `POST /api/v1/auth/logout` revokes the session.

Other behaviours to handle:

- While a user's `must_change_password` is true, only `GET /auth/session`, `POST /auth/logout` and `POST /auth/password/change` work; everything else answers 403 `password_change_required`.
- Sensitive operations return 403 `reauth_required` unless you called `POST /api/v1/auth/reauth` with the password in the last 5 minutes.
- Repeated failed logins lock the account for 15 minutes (429 `account_locked` with `Retry-After`).
- A user who can only use client-side functions cannot call `/admin/*`; those routes answer 404.

## Errors

Every non-2xx response is `application/problem+json` (RFC 9457):

```json
{
  "type": "https://easyftp.invalid/problems/name_conflict",
  "title": "Conflict",
  "status": 409,
  "code": "name_conflict",
  "detail": "A file with that name already exists.",
  "instance": "/api/v1/projects/.../folders",
  "request_id": "01J..."
}
```

| Field | Meaning |
|---|---|
| `code` | Stable machine-readable error code. Branch on this |
| `title`, `detail` | Human text, may change. `detail` is omitted when there is nothing to add |
| `status` | The HTTP status |
| `type` | A URI of the form `https://easyftp.invalid/problems/<code>`; not a resolvable page |
| `instance` | The request path |
| `request_id` | The `X-Request-Id` of the call; quote it when asking for help |
| `errors` | On `validation_failed`: list of `{field, code, message}` |
| `metadata` | Code-specific extras, for example `{"rule": "windows_reserved"}` for `name_invalid`, `{"limit": 1073741824}` for `file_too_large` |
| `retry_after_seconds` | On 429 and 503; mirrors the `Retry-After` header |

Status usage:

| Status | Typical codes |
|---|---|
| 400 | `validation_failed`, `name_invalid`, `invalid_cursor` |
| 401 | `unauthenticated`, `invalid_credentials` (identical for unknown user, wrong password, suspended account) |
| 403 | Request-level refusals only: `csrf_invalid`, `origin_invalid`, `reauth_required`, `password_change_required` |
| 404 | `not_found`: the object does not exist **or you may not see it**. Permission denials never use 403 |
| 409 | `name_conflict`, `quota_exceeded`, `scan_pending`, `scan_error`, `quarantined`, `skipped`, `sharing_disabled` and other state conflicts |
| 413 | `payload_too_large`, `file_too_large` |
| 415 | `unsupported_media_type` |
| 429 | `rate_limited`, `account_locked`, `share_locked`; with `Retry-After` |
| 503 | `audit_unavailable` (changes are paused because the audit log is unavailable; see [security.md](security.md#audit-log)), `service_unavailable`; with `Retry-After` |
| 507 | `insufficient_storage` on upload creation: the server is below its free-disk floor |

## Pagination, versioning and limits

**Pagination** is cursor based. List endpoints take `cursor` and `limit` (default 50, maximum 200) and return `{"items": [...], "next_cursor": "..."}`; `next_cursor` is `null` on the last page. Cursors are opaque; pass them back unchanged. Small fixed lists (roles, grants) return `{"items": [...]}` without a cursor. File listings take `sort` and `order`; folders always come first.

**Versioning.** The version is in the path (`/api/v1`). Within `v1`, additions (new optional fields, new operations, new values in response enums) are not breaking, so clients must ignore unknown fields. Breaking changes would need `/api/v2`. The spec's `info.version` is the product version.

**Rate limits.** There is no global per-client rate limit. Protections that can answer 429:

- login, step-up and protocol logins: progressive delays and a 15-minute lock after repeated failures (default 10 failures per username and IP);
- public and sensitive endpoints (password reset requests, share unlock and email codes, audit export at 5 per minute per user, test email, team invitations) have per-process limits.

Always honour `Retry-After`.

**Other limits.** API request bodies through Caddy are capped at 10 MB; file content goes through tus (no body limit). Long operations (large copies, moves, restores, project purge) return 202 with a job; poll `GET /api/v1/jobs/{job_id}`. Bulk operations (`/node-operations/{move,copy,delete}`, `/trash/restore`) return one result per input item.

## Uploads with tus

Files are uploaded with the [tus 1.0.0](https://tus.io/protocols/resumable-upload) resumable protocol at `/uploads/` (not under `/api/v1`). The web app uses `tus-js-client`; any tus client works.

Supported tus extensions: `creation`, `creation-with-upload`, `termination`, `expiration`, `checksum` (algorithm `sha256`). Deferred length (`Upload-Defer-Length`) is not supported, so `Upload-Length` is required. All requests except `HEAD` need `Tus-Resumable: 1.0.0`.

**Authentication** is the same as for the API: the session cookie, `X-CSRF-Token` and `Origin` on every non-GET request (`POST`, `PATCH`, `DELETE`). An upload is bound to the user who created it; only that user can continue it.

**Create** with `POST /uploads/`, `Upload-Length: <bytes>` and an `Upload-Metadata` header of `key base64value` pairs separated by commas. The server runs all checks (permission to upload, extension rules, size limits, free-disk floor, project quota, name conflicts) at this point and answers `201` with a `Location` header, or an error problem document.

| Metadata key | Meaning |
|---|---|
| `project_id` | Target project UUID (required, unless `share_token` is used) |
| `filename` | File name (required unless `path` is given) |
| `parent_node_id` | UUID of the destination folder; empty for the project root |
| `relative_path` | Sub-folders under the destination to create, for example `Site photos/May` (no leading `/`, no `..`); needs permission to create folders |
| `path` | Alternative to `filename`, `parent_node_id` and `relative_path`: the full project path of the file, for example `/Drawings/A-101.pdf` |
| `conflict` | When the name exists: `keep_both` (default if omitted), `replace` (needs the overwrite permission; stores a new version), `fail`, or `skip` |
| `client_mtime` | RFC 3339 modification time of the source file |
| `share_token`, `uploader_name`, `uploader_email` | For anonymous uploads through an upload-request share link (no session) |

**Send data** with `PATCH <Location>`, `Content-Type: application/offset+octet-stream`, `Upload-Offset: <current offset>` and the bytes. The response is `204` with the new `Upload-Offset`. A wrong offset gives 409 `offset_mismatch`. You may include `Upload-Checksum: sha256 <base64>` for the chunk (mismatch gives status 460). `creation-with-upload` lets you put the first chunk in the creation request.

**Chunking.** The server accepts a file in any number of chunks. `GET /api/v1/uploads/config` returns the recommended `chunk_size_bytes` (default 32 MiB, administrator-adjustable), `max_upload_bytes` (null means no per-file limit), `max_concurrent_uploads`, `abandon_after_hours` (default 24) and allowed or denied extensions. Upload concurrently across files, sequentially within a file.

**Resume** after a dropped connection with `HEAD <Location>`; the `Upload-Offset` in the response is where to continue. Unfinished uploads expire after the abandon period (`Upload-Expires` header). `DELETE <Location>` cancels one.

**Completion.** When the last byte arrives, the server finalises the file (new file or new version) and records the audit events. With ClamAV on, the file stays held as "being checked for viruses" until the scan finishes ([security.md](security.md#malware-scanning)). The tus response does not return the node ID; find the file with `GET /api/v1/projects/{project_id}/nodes` or `.../nodes/by-path`.

## Downloads

| Operation | Endpoint |
|---|---|
| One file | `GET /api/v1/files/{node_id}/content`. Sends `Content-Disposition: attachment`, `ETag`, `Accept-Ranges: bytes`; supports `Range` (206) and `If-None-Match`. Files still pending a scan, errored or quarantined answer 409 `scan_pending`, `scan_error` or `quarantined` |
| Several items or a folder as a zip | `POST /api/v1/projects/{project_id}/downloads` with a list of node IDs; streams a zip (Zip64). Items you cannot read are left out |
| Earlier version | `GET /api/v1/files/{node_id}/versions/{version_id}/content` |
| Preview and thumbnail | `GET /api/v1/files/{node_id}/preview`, `.../thumbnail` |
| Share link (no session) | `/api/v1/public/shares/{token}/...` (unlock, list, file content, zip) |

Downloads are audited with a start event before the first byte and a terminal event afterwards.

## Worked examples

The examples use `https://files.example.com`. Replace it with your portal address, and use `http://192.168.1.50` with `-H "Origin: http://192.168.1.50"` in `http` mode (the cookie is then `ef_session`). `jq` is used to read JSON.

### 1. Sign in

```sh
BASE=https://files.example.com
JAR=cookies.txt

curl -sS -c "$JAR" "$BASE/api/v1/auth/login" \
  -H "Origin: $BASE" -H "Content-Type: application/json" \
  -d '{"username":"api-user","password":"correct horse battery staple"}' \
  -o session.json

CSRF=$(jq -r .csrf_token session.json)
```

On failure you get `401 invalid_credentials` or `429 account_locked`. If `user.must_change_password` is true in the response, change the password first with `POST /api/v1/auth/password/change`.

### 2. List projects

```sh
curl -sS -b "$JAR" "$BASE/api/v1/projects?limit=50" | jq '.items[] | {id, name}'
PROJECT=<an id from the output>
```

Follow `next_cursor` with `&cursor=...` until it is `null`. List a project's root folder with `GET /api/v1/projects/$PROJECT/nodes`; add `?parent_id=<folder id>` for a sub-folder.

### 3. Upload a file with tus

Metadata values are base64-encoded. This uploads `A-101.pdf` to the project root in one request (`creation-with-upload`), for files small enough to send at once:

```sh
FILE=A-101.pdf
SIZE=$(stat -c %s "$FILE")
META="project_id $(printf %s "$PROJECT" | base64 -w0),filename $(printf %s "$FILE" | base64 -w0),conflict $(printf %s keep_both | base64 -w0)"

curl -sS -i -b "$JAR" -X POST "$BASE/uploads/" \
  -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" \
  -H "Tus-Resumable: 1.0.0" \
  -H "Upload-Length: $SIZE" -H "Upload-Metadata: $META" \
  -H "Content-Type: application/offset+octet-stream" \
  --data-binary @"$FILE"
```

A `201` with `Upload-Offset` equal to the file size means it is complete. For large files create first, then send chunks, resuming from `HEAD` after a failure:

```sh
LOC=$(curl -sS -i -b "$JAR" -X POST "$BASE/uploads/" \
  -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H "Tus-Resumable: 1.0.0" \
  -H "Upload-Length: $SIZE" -H "Upload-Metadata: $META" \
  | awk 'tolower($1)=="location:"{print $2}' | tr -d '\r')

curl -sS -b "$JAR" -I "$BASE$LOC" -H "Tus-Resumable: 1.0.0"     # Upload-Offset: where to continue

OFFSET=0; CHUNK=$((32*1024*1024))
while [ "$OFFSET" -lt "$SIZE" ]; do
  tail -c +$((OFFSET+1)) "$FILE" | head -c "$CHUNK" | \
    curl -sS -i -b "$JAR" -X PATCH "$BASE$LOC" \
      -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H "Tus-Resumable: 1.0.0" \
      -H "Upload-Offset: $OFFSET" -H "Content-Type: application/offset+octet-stream" \
      --data-binary @- -o /dev/null -D chunk.hdr
  OFFSET=$(awk 'tolower($1)=="upload-offset:"{print $2}' chunk.hdr | tr -d '\r')
done
```

If `$LOC` is relative (it is: `/uploads/<id>`), prefixing it with `$BASE` is correct. Errors arrive as problem documents (for example 413 `file_too_large`, 409 `name_conflict`, 507 `insufficient_storage`).

### 4. Download a file

```sh
NODE=$(curl -sS -b "$JAR" "$BASE/api/v1/projects/$PROJECT/nodes" \
  | jq -r '.items[] | select(.name=="A-101.pdf") | .id')

curl -sS -b "$JAR" -OJ "$BASE/api/v1/files/$NODE/content"
```

`GET` needs no CSRF token or `Origin`. Resume a partial download with `-C -` (the server honours `Range`). A 409 `scan_pending` means the virus check has not finished; retry later.
