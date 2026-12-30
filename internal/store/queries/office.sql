-- SPDX-License-Identifier: AGPL-3.0-only

-- name: GetOfficeSession :one
SELECT * FROM app.office_edit_sessions WHERE id = $1;

-- name: GetActiveOfficeSession :one
SELECT * FROM app.office_edit_sessions WHERE node_id = $1 AND status = 'active';

-- name: GetLastOfficeSession :one
SELECT * FROM app.office_edit_sessions WHERE node_id = $1 ORDER BY opened_at DESC LIMIT 1;

-- name: ListActiveOfficeSessionsByProject :many
SELECT * FROM app.office_edit_sessions WHERE project_id = $1 AND status = 'active' ORDER BY opened_at;

-- name: InsertOfficeSession :execrows
INSERT INTO app.office_edit_sessions (id, project_id, node_id, doc_key, version_no, content_sha256, opened_by, participants)
VALUES (@id, @project_id, @node_id, @doc_key, @version_no, @content_sha256, @opened_by, ARRAY[@opened_by::uuid])
ON CONFLICT (node_id) WHERE status = 'active' DO NOTHING;

-- name: JoinOfficeSession :exec
UPDATE app.office_edit_sessions
SET participants = CASE WHEN @user_id::uuid = ANY(participants) THEN participants ELSE array_append(participants, @user_id::uuid) END
WHERE id = @id;

-- name: SupersedeOfficeSession :exec
UPDATE app.office_edit_sessions SET status = 'superseded', connected = '{}', closed_at = now() WHERE id = $1 AND status = 'active';

-- name: TouchOfficeSession :exec
-- An expired session that turns out to be alive becomes active again, unless a newer one exists.
UPDATE app.office_edit_sessions s
SET connected = @connected::uuid[], last_callback_at = now(),
    status = CASE WHEN s.status = 'expired' AND NOT EXISTS
               (SELECT 1 FROM app.office_edit_sessions o WHERE o.node_id = s.node_id AND o.status = 'active')
             THEN 'active' ELSE s.status END
WHERE s.id = @id;

-- name: EndOfficeSession :exec
UPDATE app.office_edit_sessions SET status = @status, connected = '{}', last_callback_at = now(), closed_at = now() WHERE id = @id;

-- name: SetOfficeSessionContent :exec
UPDATE app.office_edit_sessions
SET content_sha256 = @content_sha256, output_node_id = @output_node_id, last_callback_at = now() WHERE id = @id;

-- name: ListIdleOfficeSessions :many
SELECT * FROM app.office_edit_sessions
WHERE status = 'active' AND COALESCE(last_callback_at, opened_at) < @idle_before::timestamptz
  AND (checked_at IS NULL OR checked_at < @idle_before::timestamptz)
ORDER BY opened_at LIMIT 50;

-- name: MarkOfficeSessionChecked :exec
UPDATE app.office_edit_sessions SET checked_at = now() WHERE id = $1;

-- name: ExpireOfficeSession :exec
UPDATE app.office_edit_sessions SET status = 'expired', connected = '{}', closed_at = now() WHERE id = $1 AND status = 'active';

-- name: PurgeOfficeSessions :exec
DELETE FROM app.office_edit_sessions WHERE status <> 'active' AND opened_at < now() - interval '30 days';

-- name: InsertConversionJob :one
INSERT INTO app.conversion_jobs (id, project_id, source_node_id, source_name, target, requested_by)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: GetConversionJob :one
SELECT * FROM app.conversion_jobs WHERE id = $1;

-- name: FindPendingConversionJob :one
SELECT * FROM app.conversion_jobs
WHERE source_node_id = $1 AND target = $2 AND requested_by = $3 AND status IN ('queued','running')
ORDER BY created_at LIMIT 1;

-- name: CountPendingConversionJobs :one
SELECT count(*) FROM app.conversion_jobs WHERE requested_by = $1 AND status IN ('queued','running');

-- name: ListConversionJobsByNode :many
SELECT * FROM app.conversion_jobs WHERE source_node_id = $1 ORDER BY created_at DESC LIMIT 20;

-- name: ClaimConversionJob :one
UPDATE app.conversion_jobs
SET status = 'running', attempts = attempts + 1, lease_until = now() + make_interval(secs => @lease_secs::int)
WHERE id = (
  SELECT j.id FROM app.conversion_jobs j
  WHERE (j.status = 'queued' AND j.next_attempt_at <= now()) OR (j.status = 'running' AND j.lease_until < now())
  ORDER BY j.created_at LIMIT 1 FOR UPDATE SKIP LOCKED
) RETURNING *;

-- name: RequeueConversionJob :exec
UPDATE app.conversion_jobs
SET status = 'queued', lease_until = NULL, attempts = @attempts,
    next_attempt_at = now() + make_interval(secs => @delay_secs::int)
WHERE id = @id AND status = 'running';

-- name: SucceedConversionJob :execrows
-- Only the runner holding the job (same attempt) may complete it.
UPDATE app.conversion_jobs
SET status = 'succeeded', result_node_id = @result_node_id, error_code = NULL, lease_until = NULL, finished_at = now()
WHERE id = @id AND status = 'running' AND attempts = @attempts;

-- name: FailConversionJob :exec
UPDATE app.conversion_jobs SET status = 'failed', error_code = @error_code, lease_until = NULL, finished_at = now()
WHERE id = @id AND status <> 'succeeded';

-- name: PurgeConversionJobs :exec
DELETE FROM app.conversion_jobs WHERE status IN ('succeeded','failed') AND created_at < now() - interval '30 days';
