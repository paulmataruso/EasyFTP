// SPDX-License-Identifier: AGPL-3.0-only

import { Banner } from '../../components/ui'
import { useSession } from '../../session'
import { useBranding } from '../../branding'
import { ChangePasswordForm } from '../auth/ChangePasswordForm'
import { AppearancePanel } from './AppearancePanel'
import { NotificationsPanel } from './NotificationsPanel'
import { ProfilePanel } from './ProfilePanel'
import { SessionsPanel } from './SessionsPanel'

export function AccountPage() {
  const s = useSession()
  const brand = useBranding()
  return (
    <div className="page">
      <div className="page-title">
        <div>
          <h1>Profile and settings</h1>
          <p>Your account at {brand.companyName}'s file portal</p>
        </div>
      </div>
      <div className="stack">
        <ProfilePanel />
        <section className="panel" aria-labelledby="a2">
          <div className="panel__head">
            <h2 id="a2">Password</h2>
          </div>
          <div className="panel__body">
            <ChangePasswordForm
              username={s.user.username}
              notice={<Banner tone="warning">This password is also used for SFTP, FTPS and WebDAV. Changing it signs you out everywhere else, including connected apps.</Banner>}
            />
          </div>
        </section>
        <AppearancePanel />
        <SessionsPanel />
        <NotificationsPanel />
      </div>
    </div>
  )
}
