-- Clients, client membership and the master.

-- name: CreateClient :one
INSERT INTO app.clients (id, name, code, status, contact_name, contact_email, contact_phone, address, notes,
  allowed_protocols, sharing_enabled, upload_requests_enabled, created_by, is_demo)
VALUES (@id, @name, @code, 'active', sqlc.narg('contact_name'), sqlc.narg('contact_email'), sqlc.narg('contact_phone'),
  sqlc.narg('address'), sqlc.narg('notes'), @allowed_protocols, @sharing_enabled, @upload_requests_enabled, sqlc.narg('created_by'), @is_demo)
RETURNING *;

-- name: GetClient :one
SELECT * FROM app.clients WHERE id = @id;

-- name: GetClientByCode :one
SELECT * FROM app.clients WHERE code = @code;

-- name: ListClients :many
-- Admin client list with the counts the list shows. master_* is the active master (if any);
-- invitation_pending is true while the master has not accepted yet.
SELECT c.*,
  m.id AS master_id, m.display_name AS master_name, m.email AS master_email,
  COALESCE(m.status = 'invited', false)::boolean AS invitation_pending,
  (SELECT count(*) FROM app.users u WHERE u.client_id = c.id AND u.status <> 'deactivated')::bigint AS people_count,
  (SELECT count(*) FROM app.projects p WHERE p.primary_client_id = c.id AND p.status <> 'deleted')::bigint AS project_count,
  COALESCE((SELECT sum(pu.live_bytes) FROM app.project_usage pu JOIN app.projects p ON p.id = pu.project_id
            WHERE p.primary_client_id = c.id AND p.status <> 'deleted'), 0)::bigint AS storage_bytes
FROM app.clients c
LEFT JOIN app.users m ON m.client_id = c.id AND m.client_role = 'master' AND m.status <> 'deactivated'
WHERE (sqlc.narg('after')::uuid IS NULL OR c.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('status')::text IS NULL OR c.status = sqlc.narg('status')::text)
  AND (sqlc.narg('q')::text IS NULL
       OR c.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR c.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY c.id
LIMIT sqlc.arg('lim');

-- name: GetClientSummary :one
SELECT c.*,
  m.id AS master_id, m.display_name AS master_name, m.email AS master_email,
  COALESCE(m.status = 'invited', false)::boolean AS invitation_pending,
  (SELECT count(*) FROM app.users u WHERE u.client_id = c.id AND u.status <> 'deactivated')::bigint AS people_count,
  (SELECT count(*) FROM app.projects p WHERE p.primary_client_id = c.id AND p.status <> 'deleted')::bigint AS project_count,
  COALESCE((SELECT sum(pu.live_bytes) FROM app.project_usage pu JOIN app.projects p ON p.id = pu.project_id
            WHERE p.primary_client_id = c.id AND p.status <> 'deleted'), 0)::bigint AS storage_bytes
FROM app.clients c
LEFT JOIN app.users m ON m.client_id = c.id AND m.client_role = 'master' AND m.status <> 'deactivated'
WHERE c.id = @id;

-- name: CountClients :one
SELECT count(*) FROM app.clients WHERE (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text);

-- name: UpdateClient :one
UPDATE app.clients SET
  name = COALESCE(sqlc.narg('name'), name),
  code = COALESCE(sqlc.narg('code'), code),
  contact_name = CASE WHEN @set_contact_name::boolean THEN sqlc.narg('contact_name') ELSE contact_name END,
  contact_email = CASE WHEN @set_contact_email::boolean THEN sqlc.narg('contact_email') ELSE contact_email END,
  contact_phone = CASE WHEN @set_contact_phone::boolean THEN sqlc.narg('contact_phone') ELSE contact_phone END,
  address = CASE WHEN @set_address::boolean THEN sqlc.narg('address') ELSE address END,
  notes = CASE WHEN @set_notes::boolean THEN sqlc.narg('notes') ELSE notes END,
  allowed_protocols = COALESCE(sqlc.narg('allowed_protocols')::text[], allowed_protocols),
  sharing_enabled = COALESCE(sqlc.narg('sharing_enabled'), sharing_enabled),
  upload_requests_enabled = COALESCE(sqlc.narg('upload_requests_enabled'), upload_requests_enabled),
  updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetClientStatus :one
UPDATE app.clients SET status = @status, updated_at = now() WHERE id = @id RETURNING *;

-- name: DeleteClient :execrows
-- Only a client with no users and no projects can be deleted (FKs enforce it).
DELETE FROM app.clients c WHERE c.id = @id
  AND NOT EXISTS (SELECT 1 FROM app.users u WHERE u.client_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM app.projects p WHERE p.primary_client_id = c.id);

-- name: SetClientUsersProtocols :exec
-- Propagates a narrowed client protocol set to its users (bounded intersection).
UPDATE app.users SET allowed_protocols = ARRAY(SELECT unnest(allowed_protocols) INTERSECT SELECT unnest(@allowed::text[])),
  updated_at = now()
WHERE client_id = @client_id;

-- name: ListClientProjectGrants :many
-- Grants held by the client itself (principal_type = 'client'), with the project.
SELECT g.*, p.code AS project_code, p.name AS project_name, p.status AS project_status
FROM app.project_grants g JOIN app.projects p ON p.id = g.project_id
WHERE g.principal_type = 'client' AND g.principal_id = @client_id
  AND (@include_revoked::boolean OR g.revoked_at IS NULL)
ORDER BY g.id;
