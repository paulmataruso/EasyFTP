// SPDX-License-Identifier: AGPL-3.0-only

import type { components } from '../../api/schema'

export type Profile = components['schemas']['Profile']
export type Permission = components['schemas']['Permission']
export type TeamProject = components['schemas']['TeamProject']
export type TeamMember = components['schemas']['TeamMember']
export type MemberAccessMode = components['schemas']['MemberAccessMode']
export type MemberAccessWrite = components['schemas']['MemberAccessWrite']

export const PROFILE_LABEL: Record<Profile, string> = {
  full: 'Full access',
  contributor: 'Contributor',
  read_only: 'Read only',
  upload_only: 'Upload only',
  custom: 'Custom',
}

const FILE_PERMS: Permission[] = ['list', 'download', 'upload', 'overwrite', 'create_dirs', 'rename', 'delete', 'copy']

/** What each fixed profile allows (docs/architecture/permissions.md; share is derived, never part of a profile). */
const PROFILE_PERMS: Record<Exclude<Profile, 'custom'>, Permission[]> = {
  full: FILE_PERMS,
  contributor: FILE_PERMS.filter((p) => p !== 'delete'),
  read_only: ['list', 'download'],
  upload_only: ['upload', 'create_dirs'],
}

export const PROFILE_ORDER: Exclude<Profile, 'custom'>[] = ['full', 'contributor', 'read_only', 'upload_only']

/** Fixed profiles a member may be given on a project: those within the client's grant ceiling. The server enforces it too. */
export function profilesWithin(project: TeamProject): Exclude<Profile, 'custom'>[] {
  const ceiling = new Set<Permission>(project.ceiling_permissions)
  return PROFILE_ORDER.filter((p) => PROFILE_PERMS[p].every((perm) => ceiling.has(perm)))
}

export interface AccessValue {
  mode: MemberAccessMode
  /** project id to profile, for the projects ticked in "selected" mode. */
  picks: Record<string, Profile>
}

export const emptyAccess: AccessValue = { mode: 'all_client_projects', picks: {} }

export function accessFromMember(m: TeamMember): AccessValue {
  const picks: Record<string, Profile> = {}
  if (m.access?.mode === 'selected') for (const p of m.access.projects) picks[p.project.id] = p.profile
  return { mode: m.access?.mode ?? 'all_client_projects', picks }
}

export function accessToWrite(v: AccessValue): MemberAccessWrite {
  if (v.mode === 'all_client_projects') return { mode: v.mode }
  return { mode: v.mode, projects: Object.entries(v.picks).map(([project_id, profile]) => ({ project_id, profile })) }
}

export function accessSummary(m: TeamMember): string {
  if (m.client_role === 'master') return 'All projects'
  const a = m.access
  if (!a) return m.project_access_summary ?? ''
  if (a.mode === 'all_client_projects') return 'All projects'
  if (a.projects.length === 0) return 'No projects'
  if (a.projects.length === 1) return `${a.projects[0].project.name} · ${PROFILE_LABEL[a.projects[0].profile]}`
  return `${a.projects.length} projects`
}
