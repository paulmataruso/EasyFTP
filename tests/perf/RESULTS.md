# EasyFTP performance acceptance results

Run 2026-12-07 against a fresh compose stack (images `easyftp:dev`, `easyftp-web:dev`, SFTPGo 2.7.6, PostgreSQL 18), HTTP mode on loopback,
compose project `efacc-perf`. Data root and Postgres on a loop-mounted ext4 image (real fsync). Default container limits (app 512 MiB, web 128 MiB).

Hardware: `nproc` = 16 (Intel Xeon E5-2670 v2 @ 2.5 GHz), `free -g`: 30 GiB total, shared with other acceptance stacks and k6 on the same host
(so absolute numbers are pessimistic for CPU, and loop-on-ext4 fsync of about 7 ms per commit is slower than a typical SSD).

## Summary (as shipped)

| # | Target | Measured | Result |
|---|---|---|---|
| 1a | Hook p99 < 50 ms, serial load (1 call/s/type) | connect 16.6, disconnect 14.0, pre-upload 33.1, upload 34.5, pre-download 37.9, download 26.5 ms; **auth (cached credential) 285 ms** | FAIL (auth only) |
| 1b | Hook p99 < 50 ms, 10 calls/s per type (40/s total, far above 50 users) | connect 45.9, disconnect 33.3, download 47.1 ms; **upload 58.8, pre-upload 70.2, pre-download 70.0, auth-cached 142.8 ms** | FAIL |
| 1c | Cold credential check (argon2id miss) | p50 198 ms, p99 768 ms by design (not a hook-cache path) | informational |
| 1d | SFTP e2e: 20 parallel sessions, login+ls+put 1 MB, login p95 < 1 s, warm (credential cached) | 0 failures, login+ls p95 320 ms, ls+put p95 1061 ms, 20/20 files present | PASS |
| 1e | Same, cold burst (20 simultaneous first logins) | **13/20 logins failed, login p95 2.03 s; app container OOM-killed** | FAIL (finding 1) |
| 2a | API p95 < 300 ms @ 25 VUs, listing (2,000 files, default 100/page) | 161 ms | PASS |
| 2b | listing at the largest page (limit=500) | 305 ms | FAIL (marginal) |
| 2c | search | 142 ms | PASS |
| 2d | GET /auth/session | 49 ms | PASS |
| 2e | admin dashboard | 201 ms on a young DB (13k audit rows: 330-395 ms, grows with audit/transfer size) | PASS (fragile, finding 5) |
|  | Same with 2 s think time | listing 189, listing-500 328, search 110, session 33, dashboard 158 ms | info |
| 3a | 20 concurrent 20 MB tus uploads, one project | 20/20 ok, 0 sha256 mismatches, 0 5xx; usage 419430400 B = 20x20 MiB; 20 `file.upload.completed` + 20 `started`; upload avg 6.0 s | PASS |
| 3b | 20 concurrent 20 MB, 20 separate projects | 20/20 ok, 0 mismatches, 0 5xx; each project usage 20971520 B; 20 audit completions; avg 8.9 s | PASS |
| 4a | 50 concurrent 50 MB downloads, as shipped (web 128 MiB) | **all 50 truncated (unexpected EOF); Caddy OOM-killed twice** | FAIL (finding 2) |
| 4b | same with web limit 512 MiB (scratch override) | 50/50 full body, sha256 ok, 0 5xx, avg 8.3 s, p95 11.4 s | PASS with fix |
|  | App memory during 4b | peak 243 MiB (idle baseline 12 MiB, 160 MiB heap retained after); web peak 145 MiB. Payload in flight was 2.5 GB, so the app **streams** (`http.ServeContent` on an `os.File`), it does not buffer | streaming |

Verified fix for 1e: with `GOMEMLIMIT=380MiB` on the app (scratch compose override), the same 20-session cold burst gave 0 failures, login p95 516 ms, no restart.
Test-environment note: the first attempt put the data directory on tmpfs; tmpfs pages are charged to the container cgroup and caused bogus app OOM kills, and a 96 %-full host disk made every upload fail with 507 (disk-free floor 10 %). Those runs were discarded; the results above are from a loop-mounted ext4 volume.

## Open findings (root cause and proposed fix; no code changed)

1. **App OOM-killed by a burst of cold logins** (P1, reproduced 3 times, 20 simultaneous SFTP logins; also at 5 cold hook calls/s). argon2id uses 64 MiB per verify, concurrency capped at 4 (`internal/authn/password.go:38,66`, `cmd/easyftp/serve.go:90`), but the Go runtime does not know the 512 MiB container limit (no `GOMEMLIMIT`), so garbage 64 MiB blocks accumulate and the cgroup kills the process (anon-rss 521 MB). All in-flight transfers and sessions die. Fixes: set `GOMEMLIMIT` (about 75 % of `mem_limit`) in `deploy/docker-compose.yml` for app and worker (verified), or call `debug.SetMemoryLimit` from the cgroup limit at start of `serve`. Also add single-flight on credential-cache misses in `internal/sftpgo/hooks/auth.go:123` (20 logins of the same user need one argon2, not 20; today the 5th wave of queued verifies waits more than `QueueWait` 2 s and logins fail) and consider `acquire` queue wait > 2 s (`password.go:76`).
2. **Caddy `mem_limit: 128m` is too small** for 50 concurrent 50 MB downloads (OOM-killed; downloads truncated). Socket buffers are charged to the cgroup. Raise to 512m at `deploy/docker-compose.yml:269` (verified).
3. **Cached-credential hook auth is slow** (33-40 ms serial, 60-140 ms under load) and scales with the number of the client's projects. `provision.Builder.projects` (`internal/sftpgo/provision/account.go:~255`) runs `ListSFTPGoCandidateProjects` (all projects of the client, 22 here) and then one `LoadAuthzSnapshot` query per candidate (22 round trips, 0.4 ms each, most return not-found for a member with 2 grants). Fix: filter candidates to the user's grants in SQL, load snapshots in one batched query, and cache the compiled user JSON per (user_id, security_stamp, policy_rev) as docs/architecture/file-transfer.md "Latency budget" describes (not implemented). Also a successful cached login still writes an audit event plus RecordLoginSuccess per call.
4. **pre-upload/pre-download/upload p99 above 50 ms at 10 calls/s per type**: serial cost is about 15-20 ms (2x `LoadAuthzSnapshot`, 3 lookups, then one tx whose `commit` costs about 7 ms fsync on this storage), and it queues under concurrency. Same fix as 3 (authz snapshot cache keyed by `policy_rev`) removes about half; the commit fsync is the floor and depends on the disk. No pg_stat_statements (not preloaded) and no app pprof endpoint exist; profiling used `log_min_duration_statement=0` on the scratch DB.
5. **Listing, dashboard cost grows with data.** `ListChildren` (`internal/store/queries/files.sql:79-90`) uses `parent_id IS NOT DISTINCT FROM` plus a CASE-based ORDER BY and OFFSET paging, so no index is usable: EXPLAIN shows a Seq Scan of every project row plus top-N sort (14-25 ms for 2,000 rows, 1,765 calls over the 15 ms log threshold in one run); `ChildTotals` rescans. Fix: separate `parent_id IS NULL` / `= $2` statements, one ORDER BY per sort mode matching an index `(project_id, parent_id, (kind<>'dir'), name_fold, id)`, keyset pagination. Dashboard: `internal/httpapi/h_dashboard.go:152` (recent security/failed audit events) has no supporting index and seq-scans every audit partition (7.6 ms with 13k rows, linear in audit size); `h_dashboard.go:194` counts `app.transfers` by `started_at` with no index (seq scan, 4.7 ms at 4.4k rows). Add partial index on `audit.events (recorded_at DESC, id DESC) WHERE category='security' OR outcome IN ('failure','denied')` and `app.transfers (started_at)`.
6. **SFTP/WebDAV uploads are not in the web index until the nightly scan.** The hook upload path (`internal/sftpgo/hooks/capture.go` via `Capture.Record`) writes audit and transfers but no `app.file_nodes` row, and the `index_reconcile` worker job (`internal/worker/filejobs.go:62-72`) first runs 24 h after start. After SFTP puts the project listing and `project_usage` stay empty. docs/architecture/storage.md section 4 promises upsert in the hook and lazy per-directory reconcile on listing. Fix: call the files ingest in the upload hook, and run the reconcile once at worker start (`immediate`).
7. Minor: a hook with an out-of-range `timestamp` returns 503 (audit "occurred_at year out of range") instead of a 4xx, which SFTPGo retries (`internal/sftpgo/hooks/capture.go:~104`). Minor: for an all-projects user the client group directory (`/Perf Client`) lists in `/` but `ls /Perf Client` answers "No such file".
