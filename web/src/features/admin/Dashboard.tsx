// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Icon } from '../../components/Icon'
import { can, useSession, type SessionInfo } from '../../session'
import { Avatar, Badge, Banner, Button, ConfirmDialog, EmptyState, Progress, Skeleton, Status, useToast, type StatusTone } from '../../components/ui'
import { AdminPage, FormError, formatBytes, formatWhen, isStatus, plural, errorMessage } from './lib'
import type { components } from '../../api/schema'

type Dashboard = components['schemas']['Dashboard']
type LiveSession = components['schemas']['LiveSession']

const ANY_ADMIN = [
  'clients.view', 'clients.manage', 'users.manage', 'projects.view_all', 'projects.manage', 'projects.grants.manage',
  'files.access_all', 'shares.manage_all', 'audit.view', 'settings.manage', 'branding.manage', 'staff.manage',
  'security.manage', 'protocols.manage', 'audit.settings',
] as const

export const dashboardQuery = { queryKey: ['admin', 'dashboard'], queryFn: async () => unwrap(await client.GET('/admin/dashboard')), refetchInterval: 30_000 }
const sessionsQuery = {
  queryKey: ['admin', 'live-sessions'],
  queryFn: async () => unwrap(await client.GET('/admin/sessions', { params: { query: { limit: 10 } } })),
  refetchInterval: 30_000,
}

const CHANNEL: Record<string, string> = { web: 'Web', sftp: 'SFTP', ftps: 'FTPS', ftp: 'FTP', webdav: 'WebDAV', share: 'Share link', system: 'System' }
const channelLabel = (c: string) => CHANNEL[c] ?? c

const AUDIT_STATE: Record<string, { tone: StatusTone; label: string }> = {
  verified: { tone: 'ok', label: 'Verified' },
  verifying: { tone: 'neutral', label: 'Verifying' },
  unverified: { tone: 'warn', label: 'Not yet verified' },
  mismatch: { tone: 'bad', label: 'Mismatch found' },
  error: { tone: 'bad', label: 'Check failed' },
}

function servicesSummary(d: Dashboard): { tone: StatusTone; label: string; note: string } {
  const down = d.services.filter((s) => s.state === 'down')
  const degraded = d.services.filter((s) => s.state === 'degraded')
  const names = d.services.filter((s) => s.state !== 'disabled').map((s) => s.name).join(', ')
  if (down.length) return { tone: 'bad', label: `${down.length} down`, note: down.map((s) => s.name).join(', ') }
  if (degraded.length) return { tone: 'warn', label: `${degraded.length} degraded`, note: degraded.map((s) => s.name).join(', ') }
  return { tone: 'ok', label: 'All running', note: names }
}

function StripSkeleton() {
  return (
    <section className="panel status-strip" aria-label="System status" aria-busy="true">
      {[0, 1, 2, 3, 4].map((i) => (
        <div className="status-strip__seg" key={i}>
          <Skeleton width={80} height={12} />
          <Skeleton width={110} height={20} />
          <Skeleton width={140} height={12} />
        </div>
      ))}
    </section>
  )
}

function StatusStrip({ d }: { d: Dashboard }) {
  const s = useSession()
  const svc = servicesSummary(d)
  const emailOff = d.services.some((x) => x.name === 'smtp' && x.state === 'disabled')
  const canEmailSettings = can(s, 'settings.manage')
  const audit = AUDIT_STATE[d.audit.state] ?? { tone: 'neutral' as StatusTone, label: d.audit.state }
  const pct = d.storage.total_bytes > 0 ? (d.storage.used_bytes / d.storage.total_bytes) * 100 : 0
  const channels = Object.entries(d.sessions.by_channel)
    .map(([c, n]) => `${n} ${channelLabel(c)}`)
    .join(' · ')
  const cp = d.audit.last_checkpoint
  return (
    <section className="panel status-strip" aria-label="System status">
      <div className="status-strip__seg">
        <span className="status-strip__label">Services</span>
        <span className="status-strip__value">
          <Status tone={svc.tone}>{svc.label}</Status>
        </span>
        <span className="status-strip__note">{svc.note}</span>
        {emailOff && (
          <span className="status-strip__note">
            <Status tone="warn">Email isn&apos;t set up</Status>{' '}
            {canEmailSettings ? <Link to="/admin/settings/$section" params={{ section: 'email' }}>Set up email</Link> : 'Ask an administrator to set it up.'}
          </span>
        )}
      </div>
      <div className="status-strip__seg">
        <span className="status-strip__label">Audit trail</span>
        <span className="status-strip__value">
          <Status tone={audit.tone}>{audit.label}</Status>
        </span>
        <span className="status-strip__note">
          {d.audit.kill_switch?.active
            ? 'Writes are paused until the audit trail is healthy again'
            : cp?.chain_seq != null && cp.signed_at
              ? `Checkpoint ${cp.chain_seq.toLocaleString('en-US')} signed ${formatWhen(cp.signed_at).toLowerCase()}`
              : d.audit.unsealed_count > 0
                ? `${plural(d.audit.unsealed_count, 'event')} not yet sealed`
                : 'No checkpoint yet'}
        </span>
      </div>
      <div className="status-strip__seg">
        <span className="status-strip__label">Storage</span>
        <span className="status-strip__value">
          {formatBytes(d.storage.used_bytes)} of {formatBytes(d.storage.total_bytes)}
        </span>
        <Progress meter value={pct} tone={d.storage.floor_percent != null && (d.storage.free_percent ?? 100) < d.storage.floor_percent ? 'bad' : 'default'} label={`${pct.toFixed(1)}% of storage used`} />
        <span className="status-strip__note">{pct.toFixed(0)}% used</span>
      </div>
      <div className="status-strip__seg">
        <span className="status-strip__label">Active sessions</span>
        <span className="status-strip__value">{d.sessions.total.toLocaleString('en-US')}</span>
        <span className="status-strip__note">{channels || 'Nobody is signed in'}</span>
      </div>
      <div className="status-strip__seg">
        <span className="status-strip__label">Transfers today</span>
        <span className="status-strip__value">{plural(d.transfers_today.files, 'file')}</span>
        <span className="status-strip__note">
          {formatBytes(d.transfers_today.bytes)} moved{d.transfers_today.failed ? ` · ${d.transfers_today.failed} failed` : ''}
        </span>
      </div>
    </section>
  )
}

function LiveSessions({ s }: { s: SessionInfo }) {
  const allowed = can(s, 'security.manage')
  const qc = useQueryClient()
  const toast = useToast()
  const q = useQuery({ ...sessionsQuery, enabled: allowed })
  const [target, setTarget] = useState<LiveSession | null>(null)
  const end = useMutation({
    mutationFn: async (id: string) => {
      const res = await client.DELETE('/admin/sessions/{session_id}', { params: { path: { session_id: id } } })
      if (!res.response.ok) unwrap(res as never)
    },
    onSuccess: () => {
      toast.show({ message: 'Session ended.' })
      setTarget(null)
      void qc.invalidateQueries({ queryKey: ['admin', 'live-sessions'] })
      void qc.invalidateQueries({ queryKey: dashboardQuery.queryKey })
    },
  })

  return (
    <section className="panel" aria-label="Live sessions">
      <div className="panel__head">
        <h2>Live sessions</h2>
        {q.data && <span className="meta">{`Showing ${q.data.items.length} of ${q.data.total}`}</span>}
      </div>
      {!allowed ? (
        <div className="panel__body">
          <EmptyState icon="lock" title="Not available to your role">Live sessions are shown to people who manage security.</EmptyState>
        </div>
      ) : q.isPending ? (
        <div className="panel__body" aria-busy="true">
          <Skeleton height={16} width="100%" />
          <Skeleton height={16} width="80%" style={{ marginTop: 12 }} />
          <Skeleton height={16} width="90%" style={{ marginTop: 12 }} />
        </div>
      ) : q.isError ? (
        <div className="panel__body">
          <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
            {isStatus(q.error, 404) ? 'Live sessions are not available yet.' : errorMessage(q.error)}
          </Banner>
        </div>
      ) : q.data.items.length === 0 ? (
        <div className="panel__body">
          <EmptyState icon="users" title="Nobody is signed in">Sessions appear here while people use the portal or a file transfer app.</EmptyState>
        </div>
      ) : (
        <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
          <table className="table table--tight table--live">
            <thead>
              <tr>
                <th scope="col">Person</th>
                <th scope="col">Channel</th>
                <th scope="col">IP address</th>
                <th scope="col">Signed in</th>
                <th scope="col">Activity</th>
                <th scope="col">
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((r) => (
                <tr key={r.id}>
                  <td>
                    <div className="person">
                      <Avatar name={r.user.display_name} neutral={r.user.kind !== 'client'} />
                      <div className="person__text">
                        <span className="person__name">{r.user.display_name}</span>
                        <span className="person__sub">{r.user.organisation ?? (r.user.kind === 'client' ? 'Client' : 'Company')}</span>
                      </div>
                    </div>
                  </td>
                  <td>
                    <span className="channel">{channelLabel(r.channel)}</span>
                  </td>
                  <td className="num mono">{r.ip ?? ''}</td>
                  <td className="num">{formatWhen(r.started_at)}</td>
                  <td className="activity" title={r.current_activity ?? undefined}>
                    {r.current_activity ?? ''}
                  </td>
                  <td className="col-actions">
                    <Button size="sm" variant="ghost" onClick={() => setTarget(r)}>
                      End session
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <ConfirmDialog
        open={target != null}
        onClose={() => !end.isPending && setTarget(null)}
        onConfirm={() => target && !end.isPending && end.mutate(target.id)}
        title="End this session?"
        confirmLabel={end.isPending ? 'Ending' : 'End session'}
        destructive
      >
        <p>{target?.user.display_name} will be signed out of {target ? channelLabel(target.channel) : ''} straight away.</p>
        <FormError error={end.error} />
      </ConfirmDialog>
    </section>
  )
}

const SEVERITY_ICON: Record<string, { icon: string; cls: string }> = {
  critical: { icon: 'shield-alert', cls: 'is-bad' },
  warning: { icon: 'triangle-alert', cls: 'is-warn' },
  notice: { icon: 'info', cls: 'is-info' },
  info: { icon: 'info', cls: 'is-info' },
  debug: { icon: 'info', cls: 'is-info' },
}

function Attention({ d }: { d: Dashboard }) {
  const items = d.attention
  return (
    <section className="panel" aria-label="Needs attention">
      <div className="panel__head">
        <h2>Needs attention</h2>
        {items.length > 0 && <Badge variant="warning">{items.length}</Badge>}
      </div>
      {items.length === 0 ? (
        <div className="panel__body">
          <EmptyState icon="circle-check" title="Nothing needs attention">Quarantined files, failed sign-ins and expiring links will show here.</EmptyState>
        </div>
      ) : (
        <ul className="attn">
          {items.map((a) => {
            const sev = SEVERITY_ICON[a.severity] ?? SEVERITY_ICON.info!
            return (
              <li key={a.id}>
                <Icon name={sev.icon} className={sev.cls} />
                <div>
                  <div className="attn__title">{a.title}</div>
                  {a.detail && <div className="attn__body">{a.detail}</div>}
                  {a.link?.route && (
                    <div className="attn__actions">
                      <Link className="btn btn--sm" to={a.link.route} params={a.link.params ?? {}}>
                        Open
                      </Link>
                    </div>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

function StorageByProject({ d }: { d: Dashboard }) {
  const rows = d.storage_by_project
  const max = Math.max(1, ...rows.map((r) => r.percent_of_total))
  // Only the largest projects are listed, each with its share of all project storage; any row gives the total.
  const ref = rows.find((r) => r.percent_of_total > 0)
  const total = ref ? Math.round((ref.bytes * 100) / ref.percent_of_total) : 0
  return (
    <section className="panel" aria-label="Storage by project">
      <div className="panel__head">
        <h2>Storage by project</h2>
        {total > 0 && <span className="meta">{formatBytes(total)} total</span>}
      </div>
      {rows.length === 0 ? (
        <div className="panel__body">
          <EmptyState icon="hard-drive" title="No project storage yet">Usage appears once files are uploaded.</EmptyState>
        </div>
      ) : (
        <ul className="bars">
          {rows.map((r) => {
            const high = r.quota_percent != null && r.quota_percent >= 90
            return (
              <li key={r.project.id}>
                <span className="name">{r.project.name}</span>
                <span className="figs">
                  {formatBytes(r.bytes)} · {r.percent_of_total.toFixed(1)}%
                  <span className="state">
                    {high && (
                      <Badge variant="warning" icon="triangle-alert">
                        {Math.round(r.quota_percent ?? 0)}% of quota
                      </Badge>
                    )}
                  </span>
                </span>
                <Progress tone={high ? 'warn' : 'default'} value={(r.percent_of_total / max) * 100} label={`${r.project.name}: ${r.percent_of_total.toFixed(1)}% of total storage`} />
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

function RecentActivity({ d, canAudit }: { d: Dashboard; canAudit: boolean }) {
  const events = d.recent_activity.slice(0, 8)
  return (
    <section className="panel" aria-label="Recent security events">
      <div className="panel__head">
        <h2>Security events</h2>
        {canAudit && (
          <Link className="btn btn--sm btn--ghost" to="/admin/audit">
            Open audit log
          </Link>
        )}
      </div>
      <div className="panel__body">
        {events.length === 0 ? (
          <EmptyState icon="shield-check" title="No security events">Security changes, failed sign-ins and blocked actions are listed here.</EmptyState>
        ) : (
          <ul className="events">
            {events.map((e) => {
              const who = e.actor.display_name ?? (e.actor.type === 'system' ? 'System' : 'Someone')
              return (
                <li key={e.id}>
                  <Avatar name={who} size="sm" neutral />
                  <div>
                    <div className="what">
                      <b>{who}</b> {e.summary ?? e.event_type}
                      {e.outcome !== 'success' && <> ({e.outcome})</>}
                    </div>
                    <div className="when">
                      {formatWhen(e.occurred_at)}
                      {e.channel && (
                        <>
                          {' · '}
                          <span className="channel">{channelLabel(e.channel)}</span>
                        </>
                      )}
                    </div>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </section>
  )
}

function DashboardBody() {
  const s = useSession()
  const q = useQuery(dashboardQuery)
  const today = new Intl.DateTimeFormat('en-US', { weekday: 'long', month: 'short', day: 'numeric', year: 'numeric' }).format(new Date())

  return (
    <main className="page" aria-label="Dashboard">
      <div className="page-title">
        <div>
          <h1>Dashboard</h1>
          <p>{today}</p>
        </div>
      </div>
      {q.isError ? (
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
          {isStatus(q.error, 404) ? 'The dashboard is not available yet.' : errorMessage(q.error)}
        </Banner>
      ) : q.isPending ? (
        <StripSkeleton />
      ) : (
        <>
          <StatusStrip d={q.data} />
        </>
      )}
      <div className="split">
        <LiveSessions s={s} />
        {q.data ? <Attention d={q.data} /> : <section className="panel" aria-label="Needs attention" aria-busy={q.isPending}><div className="panel__head"><h2>Needs attention</h2></div><div className="panel__body">{q.isPending ? <Skeleton height={16} width="70%" /> : <p className="help">Not available yet.</p>}</div></section>}
      </div>
      <div className="split split--even">
        {q.data ? <StorageByProject d={q.data} /> : <section className="panel" aria-label="Storage by project"><div className="panel__head"><h2>Storage by project</h2></div><div className="panel__body">{q.isPending ? <Skeleton height={16} width="70%" /> : <p className="help">Not available yet.</p>}</div></section>}
        {q.data ? <RecentActivity d={q.data} canAudit={can(s, 'audit.view')} /> : <section className="panel" aria-label="Recent security events"><div className="panel__head"><h2>Security events</h2></div><div className="panel__body">{q.isPending ? <Skeleton height={16} width="70%" /> : <p className="help">Not available yet.</p>}</div></section>}
      </div>
    </main>
  )
}

export function DashboardPage() {
  return (
    <AdminPage caps={[...ANY_ADMIN]}>
      <DashboardBody />
    </AdminPage>
  )
}
