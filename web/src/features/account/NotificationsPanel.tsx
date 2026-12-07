// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Banner, Button, FormRow, Skeleton, Switch } from '../../components/ui'
import { errorMessage } from '../auth/format'
import { useToast } from '../../components/ui'

type Prefs = components['schemas']['NotificationPreferences']
type Key = keyof Prefs

const key = ['account', 'notification-preferences'] as const

const ROWS: { key: Key; label: string; help: string; locked?: string }[] = [
  { key: 'email_on_share_download', label: 'Shared file downloaded', help: 'Email me when someone downloads a file I shared.' },
  { key: 'email_on_upload_request_received', label: 'Upload request received', help: 'Email me when someone sends files through an upload request.' },
  { key: 'email_on_new_ip_login', label: 'Sign-in from a new location', help: 'Email me when my account is used from an address I have not used before.', locked: 'Your administrator decides whether these are sent.' },
  { key: 'email_on_quota_warning', label: 'Storage nearly full', help: 'Email me when a project is close to its storage limit.' },
  { key: 'email_on_malware_detected', label: 'File quarantined', help: 'Email me when the virus scan quarantines an upload.' },
  { key: 'email_on_audit_mismatch', label: 'Audit log check failed', help: 'Email me when the audit log integrity check finds a mismatch.', locked: 'Always on for administrators.' },
]

export function NotificationsPanel() {
  const qc = useQueryClient()
  const notify = useToast()
  const prefs = useQuery({
    queryKey: key,
    queryFn: async () => unwrap(await client.GET('/account/notification-preferences')),
  })
  const save = useMutation({
    mutationFn: async (body: Prefs) => unwrap(await client.PUT('/account/notification-preferences', { body })),
    onSuccess: (data) => {
      qc.setQueryData(key, data)
      notify.show({ message: 'Notification preferences saved.' })
    },
  })

  // The API returns only the preferences that apply to this person.
  const rows = ROWS.filter((r) => prefs.data && prefs.data[r.key] !== undefined)

  return (
    <section className="panel" aria-labelledby="a5">
      <div className="panel__head">
        <h2 id="a5">Email notifications</h2>
      </div>
      <div className="panel__body">
        {prefs.isPending ? (
          <div role="status" aria-label="Loading notification preferences">
            <Skeleton height={20} width="50%" />
          </div>
        ) : prefs.isError ? (
          <Banner tone="danger" actions={<Button size="sm" onClick={() => void prefs.refetch()}>Try again</Button>}>
            {errorMessage(prefs.error, "Couldn't load your notification preferences.")}
          </Banner>
        ) : (
          <>
            {save.isError && <Banner tone="danger">{errorMessage(save.error, "Couldn't save that change.")}</Banner>}
            {rows.map((r) => (
              <FormRow key={r.key} label={r.label} htmlFor={`np-${r.key}`} locked={!!r.locked} help={r.locked ? `${r.help} ${r.locked}` : r.help}>
                <Switch
                  id={`np-${r.key}`}
                  checked={!!prefs.data[r.key]}
                  disabled={!!r.locked || save.isPending}
                  onChange={(e) => save.mutate({ ...prefs.data, [r.key]: e.target.checked })}
                />
              </FormRow>
            ))}
          </>
        )}
      </div>
    </section>
  )
}
