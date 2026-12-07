// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Banner, Button, Select, Skeleton, TextField } from '../../components/ui'
import { errorMessage, fieldErrors, useReauth } from './lib'

type Rule = components['schemas']['IpRule']
type Write = components['schemas']['IpRuleWrite']

const SCOPES: { value: Write['scope']; label: string }[] = [
  { value: 'admin_web', label: 'The admin area' },
  { value: 'protocols', label: 'File transfer apps' },
  { value: 'all', label: 'Both' },
]
const scopeLabel = (s: string) => (s === 'web' ? 'The admin area' : (SCOPES.find((x) => x.value === s)?.label ?? s))
const KEY = ['admin', 'ip-rules']

function reason(e: unknown): string {
  if (e instanceof ApiError && e.code === 'would_lock_out_caller')
    return `This would lock you out of the admin area from your current address, so it was not saved. ${e.message && e.message !== e.code ? e.message : ''}`.trim()
  return errorMessage(e)
}

/** Allow and block rules for the two address-limit switches above. */
export function IpRules() {
  const qc = useQueryClient()
  const reauth = useReauth()
  const rules = useQuery({ queryKey: KEY, queryFn: async () => unwrap(await client.GET('/admin/ip-rules')) })
  const [editing, setEditing] = useState<Rule | null>(null)
  const [cidr, setCidr] = useState('')
  const [action, setAction] = useState<Write['action']>('allow')
  const [scope, setScope] = useState<Write['scope']>('admin_web')
  const [note, setNote] = useState('')

  const reset = () => {
    setEditing(null)
    setCidr('')
    setAction('allow')
    setScope('admin_web')
    setNote('')
  }
  const save = useMutation({
    mutationFn: async () =>
      reauth(async () => {
        const body: Write = { cidr: cidr.trim(), action, scope, note: note.trim() }
        if (editing) return unwrap(await client.PUT('/admin/ip-rules/{ip_rule_id}', { params: { path: { ip_rule_id: editing.id } }, body }))
        return unwrap(await client.POST('/admin/ip-rules', { body }))
      }),
    onSuccess: () => {
      reset()
      void qc.invalidateQueries({ queryKey: KEY })
    },
  })
  const remove = useMutation({
    mutationFn: async (id: string) => reauth(async () => unwrap(await client.DELETE('/admin/ip-rules/{ip_rule_id}', { params: { path: { ip_rule_id: id } } }))),
    onSuccess: () => void qc.invalidateQueries({ queryKey: KEY }),
  })
  const fe = fieldErrors(save.error)
  const items = rules.data?.items ?? []

  return (
    <section className="settings-section" aria-labelledby="iprules-h" style={{ marginTop: 'var(--space-5)' }}>
      <h3 id="iprules-h">Address rules</h3>
      <p>
        Rules apply when the switches above are on. An address can be a single IP, like 203.0.113.7, or a range written with a slash, like 203.0.113.0/24.
        <b> Allow</b> rules list the only addresses that may connect. <b>Block</b> rules always refuse an address. If there are no allow rules, only blocked addresses are refused.
      </p>
      {rules.isPending && <Skeleton height={36} />}
      {rules.isError && <Banner tone="danger">{errorMessage(rules.error)}</Banner>}
      {rules.isSuccess && items.length === 0 && <p className="help">No rules yet.</p>}
      {items.length > 0 && (
        <table className="table table--tight" aria-label="Address rules">
          <thead>
            <tr>
              <th scope="col">Address</th>
              <th scope="col">Rule</th>
              <th scope="col">Applies to</th>
              <th scope="col">Note</th>
              <th scope="col"><span className="visually-hidden">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {items.map((r) => (
              <tr key={r.id}>
                <td>{r.cidr}</td>
                <td>{r.action === 'allow' ? 'Allow' : 'Block'}</td>
                <td>{scopeLabel(r.scope)}</td>
                <td>{r.note ?? ''}</td>
                <td style={{ textAlign: 'right' }}>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={`Edit rule for ${r.cidr}`}
                    onClick={() => {
                      setEditing(r)
                      setCidr(r.cidr)
                      setAction(r.action)
                      setScope(r.scope === 'web' ? 'admin_web' : r.scope)
                      setNote(r.note ?? '')
                    }}
                  >
                    Edit
                  </Button>
                  <Button size="sm" variant="ghost" aria-label={`Remove rule for ${r.cidr}`} disabled={remove.isPending} onClick={() => remove.mutate(r.id)}>
                    Remove
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {remove.isError && <Banner tone="danger">{reason(remove.error)}</Banner>}
      <div className="admin-dialog-grid" style={{ marginTop: 'var(--space-4)', maxWidth: 520 }}>
        <TextField label="Address or range" placeholder="203.0.113.0/24" value={cidr} onChange={(e) => setCidr(e.target.value)} error={fe['cidr']} />
        <Select label="Rule" value={action} onChange={(e) => setAction(e.target.value as Write['action'])}>
          <option value="allow">Allow</option>
          <option value="deny">Block</option>
        </Select>
        <Select label="Applies to" value={scope} onChange={(e) => setScope(e.target.value as Write['scope'])}>
          {SCOPES.map((s) => (
            <option key={s.value} value={s.value}>{s.label}</option>
          ))}
        </Select>
        <TextField label="Note (optional)" value={note} onChange={(e) => setNote(e.target.value)} error={fe['note']} />
        {save.isError && <Banner tone="danger">{reason(save.error)}</Banner>}
        <div style={{ display: 'flex', gap: 'var(--space-2)' }}>
          <Button variant="primary" disabled={!cidr.trim() || save.isPending} onClick={() => save.mutate()}>
            {editing ? 'Save rule' : 'Add rule'}
          </Button>
          {editing && <Button onClick={reset}>Cancel</Button>}
        </div>
      </div>
    </section>
  )
}
