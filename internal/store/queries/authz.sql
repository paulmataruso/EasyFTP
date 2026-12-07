-- name: LoadAuthzSnapshot :one
-- Everything authz.Evaluate needs for (user, project) in ONE statement, so the read is
-- trivially snapshot-consistent. Missing user or project yields no row (authz.ErrNotFound).
-- subject / project / client are single JSON objects, grants / member_access / rules arrays.
SELECT
  (SELECT to_jsonb(s) FROM (
     SELECT u.id, u.display_name, u.kind, u.status, u.client_id, u.client_role, u.member_access_mode,
            COALESCE(r.capabilities, '{}') AS capabilities
     FROM app.users u LEFT JOIN app.staff_roles r ON r.id = u.staff_role_id
     WHERE u.id = @user_id) s) AS subject,
  (SELECT to_jsonb(c) FROM (
     SELECT c.id, c.name, c.status FROM app.clients c
     JOIN app.users u ON u.client_id = c.id WHERE u.id = @user_id) c) AS client,
  (SELECT to_jsonb(p) FROM (
     SELECT p.id, p.status, p.archived_mode, p.sharing_enabled FROM app.projects p WHERE p.id = @project_id) p) AS project,
  (COALESCE((SELECT jsonb_agg(to_jsonb(g)) FROM (
     SELECT g.id, g.project_id, g.principal_type, g.principal_id, g.profile, g.permissions, g.can_share,
            g.expires_at, g.created_by, g.revoked_at
     FROM app.project_grants g WHERE g.project_id = @project_id) g), '[]'::jsonb))::jsonb AS grants,
  (COALESCE((SELECT jsonb_agg(to_jsonb(a)) FROM (
     SELECT a.user_id, a.project_id, a.profile, a.permissions, a.created_by, a.revoked_at
     FROM app.client_member_access a WHERE a.user_id = @user_id AND a.project_id = @project_id) a), '[]'::jsonb))::jsonb AS member_access,
  (COALESCE((SELECT jsonb_agg(to_jsonb(f)) FROM (
     SELECT f.id, f.project_id, f.path, f.audience, f.principal_type, f.principal_id, f.allowed
     FROM app.folder_rules f WHERE f.project_id = @project_id) f), '[]'::jsonb))::jsonb AS rules,
  COALESCE((SELECT (value->>'enabled')::boolean FROM app.settings WHERE section = 'sharing'), true)::boolean AS sharing_enabled
WHERE EXISTS (SELECT 1 FROM app.users WHERE id = @user_id)
  AND EXISTS (SELECT 1 FROM app.projects WHERE id = @project_id);

-- name: LoadAuthzSnapshotsBatch :many
-- LoadAuthzSnapshot for one user and many projects in one statement: one row per existing
-- project in @project_ids (a missing user yields no rows). Same JSON shapes as the single form.
SELECT
  pr.id AS project_id,
  (SELECT to_jsonb(s) FROM (
     SELECT u.id, u.display_name, u.kind, u.status, u.client_id, u.client_role, u.member_access_mode,
            COALESCE(r.capabilities, '{}') AS capabilities
     FROM app.users u LEFT JOIN app.staff_roles r ON r.id = u.staff_role_id
     WHERE u.id = @user_id) s) AS subject,
  (SELECT to_jsonb(c) FROM (
     SELECT c.id, c.name, c.status FROM app.clients c
     JOIN app.users u ON u.client_id = c.id WHERE u.id = @user_id) c) AS client,
  (SELECT to_jsonb(p) FROM (
     SELECT p.id, p.status, p.archived_mode, p.sharing_enabled FROM app.projects p WHERE p.id = pr.id) p) AS project,
  (COALESCE((SELECT jsonb_agg(to_jsonb(g)) FROM (
     SELECT g.id, g.project_id, g.principal_type, g.principal_id, g.profile, g.permissions, g.can_share,
            g.expires_at, g.created_by, g.revoked_at
     FROM app.project_grants g WHERE g.project_id = pr.id) g), '[]'::jsonb))::jsonb AS grants,
  (COALESCE((SELECT jsonb_agg(to_jsonb(a)) FROM (
     SELECT a.user_id, a.project_id, a.profile, a.permissions, a.created_by, a.revoked_at
     FROM app.client_member_access a WHERE a.user_id = @user_id AND a.project_id = pr.id) a), '[]'::jsonb))::jsonb AS member_access,
  (COALESCE((SELECT jsonb_agg(to_jsonb(f)) FROM (
     SELECT f.id, f.project_id, f.path, f.audience, f.principal_type, f.principal_id, f.allowed
     FROM app.folder_rules f WHERE f.project_id = pr.id) f), '[]'::jsonb))::jsonb AS rules,
  COALESCE((SELECT (value->>'enabled')::boolean FROM app.settings WHERE section = 'sharing'), true)::boolean AS sharing_enabled
FROM app.projects pr
WHERE pr.id = ANY(@project_ids::uuid[])
  AND EXISTS (SELECT 1 FROM app.users WHERE id = @user_id);
