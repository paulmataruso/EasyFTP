// SPDX-License-Identifier: AGPL-3.0-only

import { useMemo, useState } from 'react'
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Avatar, Banner, Button, EmptyState, FilterChip, Skeleton, type MenuEntry } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { canTeam, useSession } from '../../session'
import { dayLabel, errorMessage, formatTime } from '../auth/format'

type Item = components['schemas']['ActivityItem']
type Category = 'file' | 'folder' | 'share' | 'account' | 'auth'

const CATEGORIES: { id: Category; label: string }[] = [
  { id: 'file', label: 'Files' },
  { id: 'folder', label: 'Folders' },
  { id: 'share', label: 'Sharing' },
  { id: 'account', label: 'Team and account' },
  { id: 'auth', label: 'Sign-ins' },
]

const RANGES = [
  { id: 'all', label: 'Any time', days: 0 },
  { id: '1', label: 'Last 24 hours', days: 1 },
  { id: '7', label: 'Last 7 days', days: 7 },
  { id: '30', label: 'Last 30 days', days: 30 },
]

const CHANNEL_LABEL: Record<Item['channel'], string> = { web: 'Web', sftp: 'SFTP', ftps: 'FTPS', ftp: 'FTP', webdav: 'WebDAV', share: 'Shared link', system: 'System' }

export function actionIcon(action: string): string {
  const a = action.toLowerCase()
  if (a.includes('encrypted')) return 'lock'
  // Before the rules below: "signed" and "signing link" are not sign-ins or shares.
  if (a.includes('signature') || a.includes('signing') || a === 'signed' || a.includes('to sign')) return 'pencil'
  if (a.includes('convert')) return 'refresh-cw'
  if (a.includes('editor') || a.includes('saved changes') || a.includes('save changes')) return 'pencil'
  if (a.includes('upload')) return 'upload'
  if (a.includes('download')) return 'download'
  if (a.includes('delet') || a.includes('trash')) return 'trash-2'
  if (a.includes('renam')) return 'pencil'
  if (a.includes('mov')) return 'folder-input'
  if (a.includes('copi') || a.includes('copy')) return 'copy'
  if (a.includes('share') || a.includes('link')) return 'link'
  if (a.includes('invit')) return 'user-plus'
  if (a.includes('suspend')) return 'ban'
  if (a.includes('sign')) return 'log-in'
  return 'history'
}

export function ActivityPage() {
  const s = useSession()
  if (s.user.kind !== 'client') return <NotFoundPage />
  return <Activity />
}

function Activity() {
  const s = useSession()
  const master = canTeam(s, 'team.activity')
  const [person, setPerson] = useState<{ id: string; label: string } | null>(null)
  const [project, setProject] = useState<{ id: string; label: string } | null>(null)
  const [category, setCategory] = useState<Category | null>(null)
  const [range, setRange] = useState(RANGES[0])

  const feed = useInfiniteQuery({
    queryKey: ['activity', { person: person?.id, project: project?.id, category, range: range.id }],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await client.GET('/activity', {
          params: {
            query: {
              limit: 50,
              ...(pageParam ? { cursor: pageParam } : {}),
              ...(person ? { user_id: person.id } : {}),
              ...(project ? { project_id: project.id } : {}),
              ...(category ? { category } : {}),
              ...(range.days ? { from: new Date(Date.now() - range.days * 86_400_000).toISOString() } : {}),
            },
          },
        }),
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  })

  // Filter options. The master can list the team; everyone else filters by what they have seen.
  const members = useQuery({
    queryKey: ['team', 'members', 'filter'],
    enabled: master && (canTeam(s, 'team.manage') || canTeam(s, 'team.access')),
    queryFn: async () => unwrap(await client.GET('/team/members', { params: { query: { limit: 200 } } })).items,
  })
  const teamProjects = useQuery({
    queryKey: ['team', 'projects'],
    enabled: canTeam(s, 'team.invite') || canTeam(s, 'team.access'),
    queryFn: async () => unwrap(await client.GET('/team/projects')).items,
  })

  const items = useMemo(() => feed.data?.pages.flatMap((p) => p.items) ?? [], [feed.data])
  const projectOptions = useMemo(() => {
    if (teamProjects.data) return teamProjects.data.map((p) => ({ id: p.project.id, label: p.project.name }))
    const seen = new Map<string, string>()
    for (const i of items) if (i.project) seen.set(i.project.id, i.project.name)
    return [...seen].map(([id, label]) => ({ id, label }))
  }, [teamProjects.data, items])

  const groups = useMemo(() => {
    const out: { label: string; items: Item[] }[] = []
    for (const i of items) {
      const label = dayLabel(i.occurred_at)
      const last = out[out.length - 1]
      if (last && last.label === label) last.items.push(i)
      else out.push({ label, items: [i] })
    }
    return out
  }, [items])

  const filtered = !!(person || project || category || range.id !== 'all')

  return (
    <div className="page">
      <div className="page-title">
        <div>
          <h1>Activity</h1>
          <p>{master ? `What your team did in ${s.user.client?.name ?? 'your'} projects` : 'What you did in your projects'}</p>
        </div>
      </div>
      <div className="filters" role="group" aria-label="Filters">
        {master && members.data && (
          <FilterChip
            label="Person"
            icon="user"
            value={person?.label}
            options={[
              { id: 'any', label: 'Everyone', onSelect: () => setPerson(null) },
              ...members.data.map((m): MenuEntry => ({ id: m.id, label: m.display_name, onSelect: () => setPerson({ id: m.id, label: m.display_name }) })),
            ]}
          />
        )}
        {projectOptions.length > 0 && (
          <FilterChip
            label="Project"
            icon="building-2"
            value={project?.label}
            options={[{ id: 'any', label: 'All projects', onSelect: () => setProject(null) }, ...projectOptions.map((p): MenuEntry => ({ id: p.id, label: p.label, onSelect: () => setProject(p) }))]}
          />
        )}
        <FilterChip
          label="Action"
          icon="list-filter"
          value={CATEGORIES.find((c) => c.id === category)?.label}
          options={[{ id: 'any', label: 'All actions', onSelect: () => setCategory(null) }, ...CATEGORIES.map((c): MenuEntry => ({ id: c.id, label: c.label, onSelect: () => setCategory(c.id) }))]}
        />
        <FilterChip
          label="Date"
          icon="calendar"
          value={range.id === 'all' ? undefined : range.label}
          options={RANGES.map((r): MenuEntry => ({ id: r.id, label: r.label, onSelect: () => setRange(r) }))}
        />
        {filtered && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setPerson(null)
              setProject(null)
              setCategory(null)
              setRange(RANGES[0])
            }}
          >
            Clear filters
          </Button>
        )}
      </div>

      {feed.isPending ? (
        <div className="feed-wrap" role="status" aria-label="Loading activity">
          <Skeleton height={44} style={{ display: 'block', margin: '12px 0' }} />
          <Skeleton height={44} style={{ display: 'block', margin: '12px 0' }} />
          <Skeleton height={44} style={{ display: 'block', margin: '12px 0' }} />
        </div>
      ) : feed.isError ? (
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void feed.refetch()}>Try again</Button>}>
          {errorMessage(feed.error, "Couldn't load activity.")}
        </Banner>
      ) : items.length === 0 ? (
        <EmptyState icon="history" title={filtered ? 'No activity matches' : 'No activity yet'}>
          {filtered ? 'Try a different person, project or date range.' : 'Uploads, downloads and other changes in your projects will appear here.'}
        </EmptyState>
      ) : (
        <div className="feed-wrap">
          {groups.map((g) => (
            <section key={g.label} aria-label={g.label}>
              <h2 className="feed__day">{g.label}</h2>
              <ul className="feed">
                {g.items.map((i) => (
                  <li className="feed__item" key={i.id}>
                    <Avatar name={i.actor.display_name} size="sm" />
                    <div className="feed__body">
                      <p className="feed__what">
                        <b>{i.actor.display_name}</b> {i.action}
                        {i.object?.name && (
                          <>
                            {' '}
                            <b>{i.object.name}</b>
                          </>
                        )}
                        {!i.object?.name && i.summary && <> {i.summary}</>}
                        {i.outcome !== 'success' && <span className="muted"> ({i.outcome === 'denied' ? 'not allowed' : i.outcome === 'failure' ? 'failed' : i.outcome})</span>}
                      </p>
                      {(i.project || i.location) && (
                        <p className="feed__where">
                          {i.project?.name}
                          {i.project && i.location && ' › '}
                          {i.location}
                        </p>
                      )}
                    </div>
                    <span className="channel">{CHANNEL_LABEL[i.channel]}</span>
                    <span className="feed__ico">
                      <Icon name={actionIcon(i.action)} size="sm" />
                    </span>
                    <time className="feed__time" dateTime={i.occurred_at}>
                      {formatTime(i.occurred_at)}
                    </time>
                  </li>
                ))}
              </ul>
            </section>
          ))}
          {feed.hasNextPage && (
            <div style={{ textAlign: 'center', padding: 'var(--space-4) 0' }}>
              <Button disabled={feed.isFetchingNextPage} onClick={() => void feed.fetchNextPage()}>
                {feed.isFetchingNextPage ? 'Loading…' : 'Load more'}
              </Button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
