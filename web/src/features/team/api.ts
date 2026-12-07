// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'

export const membersKey = ['team', 'members'] as const
export const projectsKey = ['team', 'projects'] as const

export function useMembers() {
  return useInfiniteQuery({
    queryKey: membersKey,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => unwrap(await client.GET('/team/members', { params: { query: { limit: 100, ...(pageParam ? { cursor: pageParam } : {}) } } })),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  })
}

export function useTeamProjects(enabled = true) {
  return useQuery({
    queryKey: projectsKey,
    enabled,
    queryFn: async () => unwrap(await client.GET('/team/projects')).items,
  })
}

export function useRefreshTeam() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: ['team'] })
}
