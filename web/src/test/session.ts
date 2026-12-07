// SPDX-License-Identifier: AGPL-3.0-only

import type { SessionInfo } from '../session'

/** A signed-in session for tests. Override any part: fakeSession({ user: { kind: 'admin' } }). */
export function fakeSession(over: { user?: Partial<SessionInfo['user']> } & Partial<Omit<SessionInfo, 'user'>> = {}): SessionInfo {
  const { user, ...rest } = over
  return {
    user: {
      id: '0190a000-0000-7000-8000-000000000001',
      kind: 'client',
      username: 'dana',
      email: 'dana@example.test',
      display_name: 'Dana Whitfield',
      status: 'active',
      client: { id: '0190a000-0000-7000-8000-0000000000c1', name: 'Harbor Mechanical' },
      client_role: 'master',
      staff_role: null,
      allowed_protocols: ['sftp', 'ftps', 'webdav'],
      must_change_password: false,
      ...user,
    } as SessionInfo['user'],
    csrf_token: 'test-csrf',
    session: {
      id: '0190a000-0000-7000-8000-0000000000s1',
      created_at: '2026-12-01T09:00:00Z',
      idle_expires_at: '2026-12-01T17:00:00Z',
      absolute_expires_at: '2026-12-08T09:00:00Z',
    },
    capabilities: [],
    client_capabilities: ['team.invite', 'team.manage', 'team.access', 'team.activity', 'team.transfer_master', 'team.projects.create'],
    features: {
      can_create_projects: (user?.kind ?? 'client') === 'client' && (user?.client_role ?? 'master') === 'master',
      sharing_enabled: true,
      upload_requests_enabled: true,
      protocols_available: ['sftp', 'ftps', 'webdav'],
      clamav_enabled: true,
      insecure_transport: false,
      email_configured: true,
      trash_retention_days: 30,
      protocols_enabled: ['sftp', 'ftps', 'webdav'],
    },
    ...rest,
  } as SessionInfo
}
