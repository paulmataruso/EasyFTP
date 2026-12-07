// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Button, Dialog, TextField, useToast } from '../../components/ui'
import { FormError, fieldErrors } from '../admin/lib'
import { useSession } from '../../session'
import { filesLink } from './format'

/** True for a client master while the company allows clients to create projects. */
export function useCanCreateProject(): boolean {
  const s = useSession()
  return s.features.can_create_projects === true
}

/** Dialog a client master uses to start a project for their own company. */
export function NewProjectDialog({ onClose }: { onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [site, setSite] = useState('')
  const [code, setCode] = useState('')
  const create = useMutation({
    mutationFn: async () =>
      unwrap(
        await client.POST('/team/projects', {
          body: {
            name: name.trim(),
            description: description.trim() || undefined,
            site_address: site.trim() || undefined,
            code: code.trim() || undefined,
          },
        }),
      ),
    onSuccess: (p) => {
      void qc.invalidateQueries({ queryKey: ['projects'] })
      void qc.invalidateQueries({ queryKey: ['team'] })
      toast.show({ message: `${p.name} was created.` })
      onClose()
      void navigate(filesLink(p.id, ''))
    },
  })
  const fe = fieldErrors(create.error)
  const valid = name.trim() !== ''
  return (
    <Dialog
      open
      onClose={onClose}
      title="New project"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!valid || create.isPending} onClick={() => create.mutate()}>
            {create.isPending ? 'Creating' : 'Create project'}
          </Button>
        </>
      }
    >
      <form
        className="admin-dialog-grid"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && !create.isPending) create.mutate()
        }}
      >
        <TextField label="Project name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} autoFocus />
        <TextField label="Description" value={description} onChange={(e) => setDescription(e.target.value)} error={fe.description} />
        <TextField label="Site address" value={site} onChange={(e) => setSite(e.target.value)} error={fe.site_address} />
        <TextField
          label="Project code (optional)"
          help="Leave empty and we will fill it in for you."
          value={code}
          onChange={(e) => setCode(e.target.value)}
          error={fe.code}
        />
        <FormError error={create.error} />
      </form>
    </Dialog>
  )
}
