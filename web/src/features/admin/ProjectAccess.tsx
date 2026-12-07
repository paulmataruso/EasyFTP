// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { fetchAllClients } from './clientsApi'
import { EditProjectDialog } from './EditProject'
import { filesLink } from '../files/format'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Avatar, Badge, Banner, Button, Checkbox, ConfirmDialog, Dialog, EmptyState, Select, Skeleton, Switch, TextField, useToast } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { can, useSession } from '../../session'
import {
  AdminPage,
  FormError,
  PERMISSION_LABEL,
  PROFILE_LABEL,
  StatusBadge,
  errorMessage,
  formatDate,
  isStatus,
  plural,
  useDebounced,
  useReauth,
} from './lib'

type Grant = components['schemas']['ProjectGrant']
type Rule = components['schemas']['FolderRule']
type Permission = components['schemas']['Permission']
type Profile = components['schemas']['Profile']
type Audience = components['schemas']['FolderRuleAudience']

const PERMISSIONS = Object.keys(PERMISSION_LABEL) as Permission[]
const PROFILES: Profile[] = ['full', 'contributor', 'read_only', 'upload_only', 'custom']

export function ProjectAccessPage() {
  return (
    <AdminPage caps={['projects.view_all', 'projects.grants.manage']}>
      <ProjectAccess />
    </AdminPage>
  )
}

const AUDIENCE_TEXT: Record<Audience, string> = {
  clients: 'Everyone at a client',
  client_members: 'Client members, not the master',
  non_admins: 'Everyone except company staff with full access',
  principal: 'One person or client',
}
const audienceText = (r: Rule) => (r.audience === 'principal' && r.principal ? r.principal.name : AUDIENCE_TEXT[r.audience])

const toISO = (d: string) => (d ? new Date(`${d}T23:59:59`).toISOString() : null)
const toDay = (iso: string | null | undefined) => (iso ? iso.slice(0, 10) : '')

function ProjectAccess() {
  const { projectId } = useParams({ strict: false }) as { projectId: string }
  const s = useSession()
  const manageGrants = can(s, 'projects.grants.manage')
  const manageProject = can(s, 'projects.manage')
  const toast = useToast()
  const qc = useQueryClient()
  const reauth = useReauth()
  const [grantDialog, setGrantDialog] = useState<null | 'new' | Grant>(null)
  const [editing, setEditing] = useState(false)
  const [revoking, setRevoking] = useState<Grant | null>(null)
  const [ruleDialog, setRuleDialog] = useState<null | 'new' | Rule>(null)
  const [deletingRule, setDeletingRule] = useState<Rule | null>(null)

  const project = useQuery({
    queryKey: ['admin', 'project', projectId],
    queryFn: async () => unwrap(await client.GET('/admin/projects/{project_id}', { params: { path: { project_id: projectId } } })),
    retry: false,
  })
  const grants = useQuery({
    queryKey: ['admin', 'project', projectId, 'grants'],
    queryFn: async () => unwrap(await client.GET('/admin/projects/{project_id}/grants', { params: { path: { project_id: projectId } } })),
  })
  const rules = useQuery({
    queryKey: ['admin', 'project', projectId, 'rules'],
    queryFn: async () => unwrap(await client.GET('/admin/projects/{project_id}/folder-rules', { params: { path: { project_id: projectId } } })),
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['admin', 'project', projectId] })
    void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
  }

  const sharing = useMutation({
    mutationFn: async (enabled: boolean) =>
      unwrap(await client.PUT('/admin/projects/{project_id}/sharing', { params: { path: { project_id: projectId } }, body: { enabled } })),
    onSuccess: (p) => {
      refresh()
      toast.show({ message: p.sharing_enabled ? 'Share links are on for this project.' : 'Share links are off for this project.' })
    },
    onError: (e) => toast.show({ message: errorMessage(e) }),
  })
  const revoke = useMutation({
    mutationFn: async (g: Grant) =>
      reauth(async () => {
        unwrap(await client.DELETE('/admin/projects/{project_id}/grants/{grant_id}', { params: { path: { project_id: projectId, grant_id: g.id } } }))
      }),
    onSuccess: () => {
      refresh()
      toast.show({ message: 'Access was revoked.' })
      setRevoking(null)
    },
  })
  const delRule = useMutation({
    mutationFn: async (r: Rule) => {
      unwrap(await client.DELETE('/admin/projects/{project_id}/folder-rules/{rule_id}', { params: { path: { project_id: projectId, rule_id: r.id } } }))
    },
    onSuccess: () => {
      refresh()
      toast.show({ message: 'The folder rule was removed.' })
      setDeletingRule(null)
    },
  })

  if (project.isPending)
    return (
      <main className="page" aria-busy="true" aria-label="Loading project">
        <Skeleton height={28} width={280} style={{ display: 'block', marginBottom: 16 }} />
        <Skeleton height={160} style={{ display: 'block' }} />
      </main>
    )
  if (project.isError) {
    if (isStatus(project.error, 404)) return <NotFoundPage />
    return (
      <main className="page">
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void project.refetch()}>Try again</Button>}>
          {errorMessage(project.error)}
        </Banner>
      </main>
    )
  }
  const p = project.data
  const all = grants.data?.items ?? []
  const clientGrants = all.filter((g) => g.holder.principal_type === 'client')
  const userGrants = all.filter((g) => g.holder.principal_type === 'user')

  function grantRow(g: Grant) {
    const isClient = g.holder.principal_type === 'client'
    const bits = [
      isClient && g.affected_users != null ? `Applies to ${plural(g.affected_users, 'person', 'people')}.` : null,
      !isClient && g.holder.client_name ? g.holder.client_name : null,
      g.expires_at ? `Expires ${formatDate(g.expires_at)}.` : 'No expiry.',
      g.can_share ? 'Can share links.' : null,
      g.created_by ? `Granted ${formatDate(g.created_at)} by ${g.created_by.display_name}.` : null,
    ].filter(Boolean)
    return (
      <div className="setting" key={g.id}>
        <Avatar name={g.holder.name} neutral />
        <div className="setting__text">
          <span className="label">
            {isClient ? <Link to="/admin/clients/$clientId" params={{ clientId: g.holder.principal_id }}>{g.holder.name}</Link> : g.holder.name} ·{' '}
            <Badge variant={g.profile === 'full' ? 'accent' : 'outline'}>{PROFILE_LABEL[g.profile]}</Badge>
          </span>
          <span className="help">{bits.join(' ')}</span>
        </div>
        {manageGrants && (
          <>
            <Button size="sm" variant="ghost" onClick={() => setGrantDialog(g)} aria-label={`Change access for ${g.holder.name}`}>
              Change
            </Button>
            <Button size="sm" variant="ghost" className="btn--danger-quiet" onClick={() => setRevoking(g)} aria-label={`Revoke access for ${g.holder.name}`}>
              Revoke
            </Button>
          </>
        )}
      </div>
    )
  }

  return (
    <main className="page" aria-label={p.name}>
      {editing && <EditProjectDialog project={p} onClose={() => setEditing(false)} />}
      <div className="detail-head">
        <nav className="crumb-trail" aria-label="Breadcrumb">
          <Link to="/admin/projects">Projects</Link> › <span aria-current="page">{p.name}</span>
        </nav>
        <h1>{p.name}</h1>
        <StatusBadge status={p.status} />
        <div className="page-title__actions">
          <Link className="btn" {...filesLink(p.id, '')}>
            Open files
          </Link>
          {manageProject && (
            <Button icon="pencil" onClick={() => setEditing(true)}>
              Edit project
            </Button>
          )}
          {manageGrants && (
            <Button variant="primary" icon="user-plus" onClick={() => setGrantDialog('new')}>
              Grant access
            </Button>
          )}
        </div>
      </div>

      <section className="panel" aria-label="Sharing" style={{ marginBottom: 'var(--space-4)' }}>
        <div className="panel__body panel__body--flush">
          <div className="setting">
            <div className="setting__text">
              <label className="label" htmlFor="proj-sharing">
                Share links in this project
              </label>
              <span className="help">People with the right access can send links to files and folders. Turning this off disables existing links here.</span>
            </div>
            <span className="setting__state">{p.sharing_enabled ? 'On' : 'Off'}</span>
            <Switch
              id="proj-sharing"
              checked={p.sharing_enabled}
              disabled={!manageProject || sharing.isPending}
              onChange={(e) => sharing.mutate(e.target.checked)}
            />
          </div>
        </div>
      </section>

      <div className="split split--even">
        <div className="stack">
          <section className="panel" aria-label="Client access">
            <div className="panel__head">
              <h2>Client access</h2>
            </div>
            {grants.isPending ? (
              <div className="panel__body" aria-busy="true">
                <Skeleton height={16} style={{ display: 'block' }} />
              </div>
            ) : grants.isError ? (
              <div className="panel__body">
                <Banner tone="danger" actions={<Button size="sm" onClick={() => void grants.refetch()}>Try again</Button>}>
                  {errorMessage(grants.error)}
                </Banner>
              </div>
            ) : clientGrants.length === 0 ? (
              <div className="panel__body">
                <EmptyState icon="building-2" title="No client has access">
                  Grant access to a client so its people can open this project.
                </EmptyState>
              </div>
            ) : (
              <div className="panel__body panel__body--flush">{clientGrants.map(grantRow)}</div>
            )}
            <p className="panel__intro" style={{ paddingBottom: 'var(--space-3)' }}>
              This is the ceiling for everyone at the client. The client master can narrow it for each team member, never widen it.
            </p>
          </section>

          <section className="panel" aria-label="Individual access">
            <div className="panel__head">
              <h2>Individual access</h2>
              <span className="meta">Added on top of any client access</span>
            </div>
            {grants.isSuccess && userGrants.length === 0 ? (
              <div className="panel__body">
                <p className="help">No one has individual access.</p>
              </div>
            ) : (
              <div className="panel__body panel__body--flush">{userGrants.map(grantRow)}</div>
            )}
          </section>

          <section className="panel" aria-label="Folder rules">
            <div className="panel__head">
              <h2>Folder rules</h2>
              {manageGrants && (
                <Button size="sm" icon="plus" onClick={() => setRuleDialog('new')}>
                  Add rule
                </Button>
              )}
            </div>
            <p className="panel__intro">Rules only narrow access below a folder. They can never give anyone more than their grant.</p>
            {rules.isPending ? (
              <div className="panel__body" aria-busy="true">
                <Skeleton height={16} style={{ display: 'block' }} />
              </div>
            ) : rules.isError ? (
              <div className="panel__body">
                <Banner tone="danger" actions={<Button size="sm" onClick={() => void rules.refetch()}>Try again</Button>}>
                  {errorMessage(rules.error)}
                </Banner>
              </div>
            ) : (rules.data?.items ?? []).length === 0 ? (
              <div className="panel__body">
                <EmptyState icon="folder-lock" title="No folder rules">
                  Everyone keeps the access their grant gives them in every folder.
                </EmptyState>
              </div>
            ) : (
              <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
                <table className="table table--tight">
                  <thead>
                    <tr>
                      <th scope="col">Folder</th>
                      <th scope="col">Who</th>
                      <th scope="col">Effect</th>
                      {manageGrants && (
                        <th scope="col">
                          <span className="visually-hidden">Actions</span>
                        </th>
                      )}
                    </tr>
                  </thead>
                  <tbody>
                    {(rules.data?.items ?? []).map((r) => (
                      <tr key={r.id}>
                        <td>
                          <div className="cell-name">
                            <Icon name={r.effect === 'hidden' ? 'folder-lock' : 'folder'} className={r.effect === 'hidden' ? undefined : 'icon--folder'} />
                            <span className="name">{r.path}</span>
                          </div>
                        </td>
                        <td>{audienceText(r)}</td>
                        <td>
                          {r.effect === 'hidden' ? (
                            <Badge variant="warning" icon="lock">
                              Hidden
                            </Badge>
                          ) : r.effect === 'read_only' ? (
                            <Badge variant="info" icon="eye">
                              Read only
                            </Badge>
                          ) : (
                            <Badge variant="outline">Custom: {r.allowed.map((x) => PERMISSION_LABEL[x]).join(', ')}</Badge>
                          )}
                        </td>
                        {manageGrants && (
                          <td className="col-actions">
                            <Button size="sm" variant="ghost" onClick={() => setRuleDialog(r)} aria-label={`Change rule for ${r.path}`}>
                              Change
                            </Button>
                            <Button size="sm" variant="ghost" className="btn--danger-quiet" onClick={() => setDeletingRule(r)} aria-label={`Remove rule for ${r.path}`}>
                              Remove
                            </Button>
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>

        <AccessChecker projectId={projectId} />
      </div>

      {grantDialog && (
        <GrantDialog
          projectId={projectId}
          grant={grantDialog === 'new' ? null : grantDialog}
          onClose={() => setGrantDialog(null)}
          onDone={(msg) => {
            refresh()
            toast.show({ message: msg })
            setGrantDialog(null)
          }}
        />
      )}
      {ruleDialog && (
        <RuleDialog
          projectId={projectId}
          rule={ruleDialog === 'new' ? null : ruleDialog}
          onClose={() => setRuleDialog(null)}
          onDone={(msg) => {
            refresh()
            toast.show({ message: msg })
            setRuleDialog(null)
          }}
        />
      )}
      <Dialog
        open={!!revoking}
        onClose={() => {
          setRevoking(null)
          revoke.reset()
        }}
        title="Revoke access"
        footer={
          <>
            <Button onClick={() => setRevoking(null)}>Cancel</Button>
            <Button variant="danger" disabled={revoke.isPending} onClick={() => revoking && revoke.mutate(revoking)}>
              {revoke.isPending ? 'Revoking' : 'Revoke access'}
            </Button>
          </>
        }
      >
        <p>{revoking?.holder.name} loses access to {p.name} straight away.</p>
        <FormError error={revoke.error} />
      </Dialog>
      <ConfirmDialog
        open={!!deletingRule}
        onClose={() => setDeletingRule(null)}
        onConfirm={() => deletingRule && delRule.mutate(deletingRule)}
        title="Remove folder rule"
        confirmLabel={delRule.isPending ? 'Removing' : 'Remove rule'}
        destructive
      >
        <p>Access below {deletingRule?.path} goes back to what each grant allows.</p>
        <FormError error={delRule.error} />
      </ConfirmDialog>
    </main>
  )
}

/** Pick one person: search by name, then choose from the results. */
function PersonSelect({ label, value, onChange }: { label: string; value: string; onChange: (id: string) => void }) {
  const [q, setQ] = useState('')
  const dq = useDebounced(q)
  const users = useQuery({
    queryKey: ['admin', 'users', 'picker', dq],
    queryFn: async () => unwrap(await client.GET('/admin/users', { params: { query: { q: dq || undefined, limit: 50 } } })),
  })
  const items = users.data?.items ?? []
  return (
    <div className="admin-dialog-grid">
      <TextField label={`Search ${label.toLowerCase()}`} type="search" value={q} onChange={(e) => setQ(e.target.value)} />
      <Select label={label} value={value} onChange={(e) => onChange(e.target.value)} error={users.isError ? errorMessage(users.error) : undefined}>
        <option value="">{users.isPending ? 'Loading' : items.length ? 'Choose a person' : 'No one found'}</option>
        {items.map((u) => (
          <option key={u.id} value={u.id}>
            {u.display_name}
            {u.client ? ` · ${u.client.name}` : ''}
          </option>
        ))}
      </Select>
    </div>
  )
}

function ClientSelect({ value, onChange }: { value: string; onChange: (id: string) => void }) {
  const clients = useQuery({
    queryKey: ['admin', 'clients', 'picker'],
    queryFn: () => fetchAllClients(),
  })
  return (
    <Select label="Client" value={value} onChange={(e) => onChange(e.target.value)} error={clients.isError ? errorMessage(clients.error) : undefined}>
      <option value="">{clients.isPending ? 'Loading' : 'Choose a client'}</option>
      {(clients.data ?? []).map((c) => (
        <option key={c.id} value={c.id}>
          {c.name}
        </option>
      ))}
    </Select>
  )
}

function PermissionBoxes({ value, onChange }: { value: Permission[]; onChange: (v: Permission[]) => void }) {
  return (
    <fieldset className="field" style={{ border: 0, padding: 0, margin: 0 }}>
      <legend className="label">Permissions</legend>
      {PERMISSIONS.map((x) => (
        <Checkbox
          key={x}
          label={PERMISSION_LABEL[x]}
          checked={value.includes(x)}
          onChange={(e) => onChange(e.target.checked ? [...value, x] : value.filter((v) => v !== x))}
        />
      ))}
    </fieldset>
  )
}

function GrantDialog({ projectId, grant, onClose, onDone }: { projectId: string; grant: Grant | null; onClose: () => void; onDone: (msg: string) => void }) {
  const reauth = useReauth()
  const [type, setType] = useState<'client' | 'user'>('client')
  const [principal, setPrincipal] = useState('')
  const [profile, setProfile] = useState<Profile>(grant?.profile ?? 'full')
  const [perms, setPerms] = useState<Permission[]>(grant?.permissions ?? ['list', 'download'])
  const [canShare, setCanShare] = useState(grant?.can_share ?? false)
  const [expires, setExpires] = useState(toDay(grant?.expires_at))
  const m = useMutation({
    mutationFn: async () =>
      reauth(async () => {
        const common = {
          profile,
          permissions: profile === 'custom' ? perms : undefined,
          can_share: canShare,
          expires_at: toISO(expires),
        }
        if (grant) {
          unwrap(
            await client.PATCH('/admin/projects/{project_id}/grants/{grant_id}', {
              params: { path: { project_id: projectId, grant_id: grant.id } },
              body: common,
            }),
          )
        } else {
          unwrap(
            await client.POST('/admin/projects/{project_id}/grants', {
              params: { path: { project_id: projectId } },
              body: { principal_type: type, principal_id: principal, ...common },
            }),
          )
        }
      }),
    onSuccess: () => onDone(grant ? 'Access was updated.' : 'Access was granted.'),
  })
  const valid = (grant || principal !== '') && (profile !== 'custom' || perms.length > 0)
  return (
    <Dialog
      open
      onClose={onClose}
      title={grant ? `Change access for ${grant.holder.name}` : 'Grant access'}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!valid || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : grant ? 'Save changes' : 'Grant access'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        {!grant && (
          <>
            <Select
              label="Give access to"
              value={type}
              onChange={(e) => {
                setType(e.target.value as 'client' | 'user')
                setPrincipal('')
              }}
            >
              <option value="client">A client</option>
              <option value="user">One person</option>
            </Select>
            {type === 'client' ? <ClientSelect value={principal} onChange={setPrincipal} /> : <PersonSelect label="Person" value={principal} onChange={setPrincipal} />}
          </>
        )}
        <Select label="Access profile" value={profile} onChange={(e) => setProfile(e.target.value as Profile)}>
          {PROFILES.map((x) => (
            <option key={x} value={x}>
              {PROFILE_LABEL[x]}
            </option>
          ))}
        </Select>
        {profile === 'custom' && <PermissionBoxes value={perms} onChange={setPerms} />}
        <TextField label="Expires" type="date" help="Leave empty for no expiry." value={expires} onChange={(e) => setExpires(e.target.value)} />
        <Switch label="Can share links" checked={canShare} onChange={(e) => setCanShare(e.target.checked)} />
        <FormError error={m.error} />
      </div>
    </Dialog>
  )
}

function RuleDialog({ projectId, rule, onClose, onDone }: { projectId: string; rule: Rule | null; onClose: () => void; onDone: (msg: string) => void }) {
  const [path, setPath] = useState(rule?.path ?? '')
  const [audience, setAudience] = useState<Audience>(rule?.audience ?? 'clients')
  const [pType, setPType] = useState<'client' | 'user'>(rule?.principal?.principal_type ?? 'client')
  const [principal, setPrincipal] = useState(rule?.principal?.principal_id ?? '')
  const [effect, setEffect] = useState<'hidden' | 'read_only' | 'custom'>(rule?.effect ?? 'read_only')
  const [perms, setPerms] = useState<Permission[]>(rule?.allowed ?? ['list', 'download'])
  const m = useMutation({
    mutationFn: async () => {
      const allowed: Permission[] = effect === 'hidden' ? [] : effect === 'read_only' ? ['list', 'download'] : perms
      const body = {
        path: path.trim().startsWith('/') ? path.trim() : `/${path.trim()}`,
        audience,
        principal_type: audience === 'principal' ? pType : undefined,
        principal_id: audience === 'principal' ? principal : undefined,
        allowed,
      }
      if (rule) unwrap(await client.PUT('/admin/projects/{project_id}/folder-rules/{rule_id}', { params: { path: { project_id: projectId, rule_id: rule.id } }, body }))
      else unwrap(await client.POST('/admin/projects/{project_id}/folder-rules', { params: { path: { project_id: projectId } }, body }))
    },
    onSuccess: () => onDone(rule ? 'The folder rule was updated.' : 'The folder rule was added.'),
  })
  const valid = path.trim() !== '' && (audience !== 'principal' || principal !== '')
  return (
    <Dialog
      open
      onClose={onClose}
      title={rule ? 'Change folder rule' : 'Add folder rule'}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!valid || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : 'Save rule'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        <TextField label="Folder path" help="For example 02 Drawings/Superseded." value={path} onChange={(e) => setPath(e.target.value)} />
        <Select label="Who it applies to" value={audience} onChange={(e) => setAudience(e.target.value as Audience)}>
          {(Object.keys(AUDIENCE_TEXT) as Audience[]).map((a) => (
            <option key={a} value={a}>
              {AUDIENCE_TEXT[a]}
            </option>
          ))}
        </Select>
        {audience === 'principal' && (
          <>
            <Select
              label="Person or client"
              value={pType}
              onChange={(e) => {
                setPType(e.target.value as 'client' | 'user')
                setPrincipal('')
              }}
            >
              <option value="client">A client</option>
              <option value="user">One person</option>
            </Select>
            {pType === 'client' ? <ClientSelect value={principal} onChange={setPrincipal} /> : <PersonSelect label="Person" value={principal} onChange={setPrincipal} />}
          </>
        )}
        <Select label="Effect" value={effect} onChange={(e) => setEffect(e.target.value as typeof effect)}>
          <option value="hidden">Hidden</option>
          <option value="read_only">Read only</option>
          <option value="custom">Custom permissions</option>
        </Select>
        {effect === 'custom' && <PermissionBoxes value={perms} onChange={setPerms} />}
        <FormError error={m.error} />
      </div>
    </Dialog>
  )
}

/** "What can this person do here?" Renders the explain result in plain language. */
function AccessChecker({ projectId }: { projectId: string }) {
  const [who, setWho] = useState('')
  const [path, setPath] = useState('')
  const [asked, setAsked] = useState<{ who: string; path: string } | null>(null)
  const result = useQuery({
    queryKey: ['admin', 'project', projectId, 'effective', asked],
    enabled: !!asked,
    retry: false,
    queryFn: async () =>
      unwrap(
        await client.GET('/admin/projects/{project_id}/effective-access', {
          params: { path: { project_id: projectId }, query: { user_id: asked!.who, path: asked!.path || undefined } },
        }),
      ),
  })
  const r = result.data
  const can_ = r?.results.filter((x) => x.allowed) ?? []
  const cannot = r?.results.filter((x) => !x.allowed) ?? []
  return (
    <section className="panel" aria-label="Check someone's access">
      <div className="panel__head">
        <h2>Check someone's access</h2>
      </div>
      <p className="panel__intro">See what a person can do in this project right now, with the reason for each result.</p>
      <form
        className="check-who"
        style={{ flexWrap: 'wrap' }}
        onSubmit={(e) => {
          e.preventDefault()
          if (who) setAsked({ who, path: path.trim() })
        }}
      >
        <PersonSelect label="Person" value={who} onChange={setWho} />
        <TextField label="Folder (optional)" placeholder="/ for the whole project" value={path} onChange={(e) => setPath(e.target.value)} />
        <Button type="submit" disabled={!who || result.isFetching}>
          {result.isFetching ? 'Checking' : 'Check access'}
        </Button>
      </form>
      {result.isError && (
        <div className="panel__body">
          <Banner tone="danger">{errorMessage(result.error)}</Banner>
        </div>
      )}
      {r && (
        <div aria-live="polite">
          <p className="panel__intro">
            {r.user.display_name} at {r.path || '/'}
            {r.profile ? `: ${PROFILE_LABEL[r.profile]}` : ''}
          </p>
          <div className="check-group">Can</div>
          {can_.length === 0 ? (
            <p className="help" style={{ padding: '0 var(--space-4)' }}>Nothing.</p>
          ) : (
            <ul className="check-list">
              {can_.map((x) => (
                <li key={x.permission} className="can">
                  <Icon name="circle-check" />
                  <span className="what">{PERMISSION_LABEL[x.permission]}</span>
                  <span className="why">{x.reason}</span>
                </li>
              ))}
            </ul>
          )}
          <div className="check-group check-group--sep">Cannot</div>
          {cannot.length === 0 ? (
            <p className="help" style={{ padding: '0 var(--space-4)' }}>Nothing is blocked.</p>
          ) : (
            <ul className="check-list">
              {cannot.map((x) => (
                <li key={x.permission} className="cannot">
                  <Icon name="circle-alert" />
                  <span className="what">{PERMISSION_LABEL[x.permission]}</span>
                  <span className="why">{x.reason}</span>
                </li>
              ))}
            </ul>
          )}
          {r.sources.length > 0 && (
            <>
              <div className="check-group check-group--sep">Where this comes from</div>
              <ul className="check-list">
                {r.sources.map((x, i) => (
                  <li key={i}>
                    <Icon name="info" />
                    <span className="what" />
                    <span className="why">{x.description}</span>
                  </li>
                ))}
              </ul>
            </>
          )}
          {(r.hidden_paths ?? []).length > 0 && (
            <>
              <div className="check-group check-group--sep">Hidden folders</div>
              <ul className="check-list">
                {(r.hidden_paths ?? []).map((h) => (
                  <li key={h} className="cannot">
                    <Icon name="lock" />
                    <span className="what">{h}</span>
                    <span className="why">Hidden by a folder rule.</span>
                  </li>
                ))}
              </ul>
            </>
          )}
        </div>
      )}
    </section>
  )
}
