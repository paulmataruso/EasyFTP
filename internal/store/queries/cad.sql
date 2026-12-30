-- SPDX-License-Identifier: AGPL-3.0-only

-- name: GetCADJob :one
SELECT * FROM app.cad_jobs WHERE node_id = @node_id AND content_key = @content_key AND converter_version = @converter_version;

-- name: InsertCADJob :execrows
INSERT INTO app.cad_jobs (id, project_id, node_id, content_key, converter_version, requested_by)
VALUES (@id, @project_id, @node_id, @content_key, @converter_version, @requested_by)
ON CONFLICT (node_id, content_key, converter_version) DO NOTHING;

-- name: RestartCADJob :execrows
-- Queue a finished job again (a passing failure, or its cached file was pruned).
UPDATE app.cad_jobs
SET status = 'pending', error_code = NULL, attempts = 0, requested_by = @requested_by,
    next_attempt_at = now(), lease_until = NULL, created_at = now(), finished_at = NULL
WHERE id = @id AND status = @from_status;

-- name: CountPendingCADJobs :one
SELECT count(*) FROM app.cad_jobs WHERE requested_by = $1 AND status IN ('pending','running');

-- name: ClaimCADJob :one
UPDATE app.cad_jobs
SET status = 'running', attempts = attempts + 1, lease_until = now() + make_interval(secs => @lease_secs::int)
WHERE id = (
  SELECT c.id FROM app.cad_jobs c
  WHERE (c.status = 'pending' AND c.next_attempt_at <= now()) OR (c.status = 'running' AND c.lease_until < now())
  ORDER BY c.next_attempt_at, c.created_at
  FOR UPDATE SKIP LOCKED
  LIMIT 1)
RETURNING *;

-- name: RequeueCADJob :exec
UPDATE app.cad_jobs
SET status = 'pending', attempts = @attempts, lease_until = NULL, next_attempt_at = now() + make_interval(secs => @delay_secs::int)
WHERE id = @id AND status = 'running';

-- name: SucceedCADJob :exec
UPDATE app.cad_jobs SET status = 'ready', error_code = NULL, lease_until = NULL, finished_at = now() WHERE id = @id AND status = 'running';

-- name: FailCADJob :exec
UPDATE app.cad_jobs SET status = 'failed', error_code = @error_code, lease_until = NULL, finished_at = now() WHERE id = @id AND status = 'running';

-- name: PurgeCADJobs :exec
DELETE FROM app.cad_jobs WHERE status IN ('ready','failed') AND finished_at < now() - interval '30 days';
