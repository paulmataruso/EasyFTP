// SPDX-License-Identifier: AGPL-3.0-only

import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'

export type OfficeStatus = components['schemas']['OfficeStatus']
export type OfficeSession = components['schemas']['OfficeSession']
export type OfficeSessionSummary = components['schemas']['OfficeSessionSummary']
export type ConversionJob = components['schemas']['ConversionJob']

export const officeKeys = {
  status: (nodeId: string) => ['office-status', nodeId] as const,
  sessions: (projectId: string) => ['office-sessions', projectId] as const,
  open: (nodeId: string, attempt: number) => ['office-open', nodeId, attempt] as const,
}

export const fetchOfficeStatus = async (nodeId: string) => unwrap(await client.GET('/files/{node_id}/office-session', { params: { path: { node_id: nodeId } } }))

export const openOfficeSession = async (nodeId: string, mode: 'edit' | 'view', lang: string) =>
  unwrap(await client.POST('/files/{node_id}/office-session', { params: { path: { node_id: nodeId } }, body: { mode, lang } }))

export const fetchOfficeSessions = async (projectId: string) => unwrap(await client.GET('/projects/{project_id}/office-sessions', { params: { path: { project_id: projectId } } }))

export const startConvert = async (nodeId: string, target: string) =>
  unwrap(await client.POST('/files/{node_id}/convert', { params: { path: { node_id: nodeId } }, body: { target } }))

export const fetchConversion = async (jobId: string) => unwrap(await client.GET('/conversions/{job_id}', { params: { path: { job_id: jobId } } }))

export const editorNames = (users: readonly { display_name: string }[]) => users.map((u) => u.display_name).join(', ') || 'someone'
