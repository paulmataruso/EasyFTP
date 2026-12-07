// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Button, Dialog, Select, TextField, useToast } from '../../components/ui'
import { can, useSession } from '../../session'
import { fetchAllClients } from './clientsApi'
import { FormError, fieldErrors, parseQuotaGb } from './lib'

type ProjectDetail = components['schemas']['ProjectDetail']

const gbText = (bytes?: number | null) => (bytes == null ? '' : String(Number((bytes / 1e9).toFixed(3))))

/** Change a project's name, code, description, site address, client and storage quota. */
export function EditProjectDialog({ project: p, onClose }: { project: ProjectDetail; onClose: () => void }) {
  const s = useSession()
  const toast = useToast()
  const qc = useQueryClient()
  const canClients = can(s, 'clients.view')
  const [name, setName] = useState(p.name)
  const [code, setCode] = useState(p.code)
  const [description, setDescription] = useState(p.description ?? '')
  const [site, setSite] = useState(p.site_address ?? '')
  const [clientId, setClientId] = useState(p.primary_client?.id ?? '')
  const [quota, setQuota] = useState(gbText(p.quota_bytes))
  const clients = useQuery({ queryKey: ['admin', 'clients', 'picker'], enabled: canClients, queryFn: () => fetchAllClients() })
  const q = parseQuotaGb(quota)
  const save = useMutation({
    mutationFn: async () => {
      const path = { project_id: p.id }
      // Text fields send "" to clear them.
      const body: components['schemas']['UpdateProjectRequest'] = { name: name.trim(), code: code.trim(), description: description.trim(), site_address: site.trim() }
      if (clientId && clientId !== p.primary_client?.id) body.primary_client_id = clientId
      unwrap(await client.PATCH('/admin/projects/{project_id}', { params: { path }, body }))
      if (q.bytes !== (p.quota_bytes ?? null)) unwrap(await client.PUT('/admin/projects/{project_id}/quota', { params: { path }, body: { quota_bytes: q.bytes } }))
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['admin', 'project', p.id] })
      void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
      toast.show({ message: 'Project saved.' })
      onClose()
    },
  })
  const fe = fieldErrors(save.error)
  const valid = name.trim() !== '' && code.trim() !== '' && !q.error
  const clientOptions = clients.data ?? []
  const current = p.primary_client
  return (
    <Dialog
      open
      onClose={onClose}
      title="Edit project"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!valid || save.isPending} onClick={() => save.mutate()}>
            {save.isPending ? 'Saving' : 'Save project'}
          </Button>
        </>
      }
    >
      <form
        className="admin-dialog-grid"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && !save.isPending) save.mutate()
        }}
      >
        <TextField label="Project name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} />
        <TextField label="Project code" help="Short and unique, for example RCX-2026." value={code} onChange={(e) => setCode(e.target.value)} error={fe.code} />
        <TextField label="Description" value={description} onChange={(e) => setDescription(e.target.value)} error={fe.description} />
        <TextField label="Site address" value={site} onChange={(e) => setSite(e.target.value)} error={fe.site_address} />
        {canClients && (
          <Select label="Client" value={clientId} onChange={(e) => setClientId(e.target.value)}>
            {current && !clientOptions.some((c) => c.id === current.id) && <option value={current.id}>{current.name}</option>}
            {clientOptions.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </Select>
        )}
        <TextField label="Storage quota in GB" help="Leave empty for no quota." inputMode="decimal" value={quota} onChange={(e) => setQuota(e.target.value)} error={q.error ?? fe.quota_bytes} />
        {save.isError && <FormError error={save.error} />}
      </form>
    </Dialog>
  )
}
