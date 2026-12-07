// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Badge, Banner, Button, CopyField, EmptyState, Skeleton } from '../../components/ui'
import { useSession } from '../../session'
import { errorMessage } from '../auth/format'
import { useToast } from '../../components/ui'
import { isDesktopApp } from '../../desktop/bridge'
import { portalInstallerName, useInstaller } from '../../desktop/installer'
import { formatBytes } from '../files/format'

type Endpoint = components['schemas']['ConnectionEndpoint']

function ConnRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="conn-row">
      <span className="conn-row__l">{label}</span>
      {children}
    </div>
  )
}

function Panel({ id, title, badge, children }: { id: string; title: string; badge?: string; children: React.ReactNode }) {
  return (
    <section className="panel" aria-labelledby={id}>
      <div className="panel__head">
        <h2 id={id}>{title}</h2>
        {badge && <Badge variant="outline">{badge}</Badge>}
      </div>
      <div className="panel__body">{children}</div>
    </section>
  )
}

/** Browser only: offered when the portal has published a Windows installer. */
function WindowsAppPanel() {
  const installer = useInstaller()
  const notify = useToast()
  if (isDesktopApp() || !installer) return null
  return (
    <Panel id="cwin" title="EasyFTP for Windows" badge={`Version ${installer.version}`}>
      <div className="form-stack">
        <p style={{ margin: 0 }}>
          Open projects in their own window, download big files and folders straight to your PC, and edit drawings and documents in their Windows programs with changes saved back here.
        </p>
        <div style={{ display: 'flex', gap: 'var(--space-3)', alignItems: 'center', flexWrap: 'wrap' }}>
          <a className="btn btn--primary" href={`/downloads/${encodeURIComponent(installer.file)}`} download={portalInstallerName()}>
            <Icon name="download" /> Download for Windows
          </a>
          <span className="help" style={{ margin: 0 }}>
            {installer.size > 0 && `${formatBytes(installer.size)} · `}Windows 10 or 11
          </span>
        </div>
        <p className="help" style={{ margin: 0 }}>Sign in with the same username and password as here.</p>
        {installer.sha256 && (
          <div className="stack" style={{ gap: 4 }}>
            <span className="help" style={{ margin: 0 }}>Checksum (SHA-256), for your IT team to confirm the download</span>
            <CopyField value={installer.sha256} label="installer SHA-256" onCopied={() => notify.show({ message: 'Copied.' })} />
          </div>
        )}
        <div>
          <b>What Windows will show</b>
          <p className="help" style={{ margin: 'var(--space-1) 0' }}>
            This installer isn’t signed yet, so Windows may warn you the first time. It is safe to continue if you downloaded it from this page.
          </p>
          <ol className="steps">
            <li>Open the downloaded file. If Windows says <b>Windows protected your PC</b>, choose <b>More info</b>.</li>
            <li>Choose <b>Run anyway</b>.</li>
            <li>When the app opens, confirm the portal address and sign in.</li>
          </ol>
        </div>
      </div>
    </Panel>
  )
}

export function ConnectPage() {
  const s = useSession()
  const notify = useToast()
  const info = useQuery({
    queryKey: ['account', 'connection-info'],
    queryFn: async () => unwrap(await client.GET('/account/connection-info')),
  })
  const copied = () => notify.show({ message: 'Copied.' })

  const header = (
    <div className="page-title">
      <div>
        <h1>Connect a drive or FTP app</h1>
        <p>Use your portal username and password. You'll see the same projects and permissions as in the browser, and everything you do is recorded in Activity.</p>
      </div>
    </div>
  )

  if (info.isPending)
    return (
      <div className="page">
        {header}
        <WindowsAppPanel />
        <div className="stack" role="status" aria-label="Loading connection details">
          <Skeleton height={96} />
          <Skeleton height={160} />
        </div>
      </div>
    )
  if (info.isError)
    return (
      <div className="page">
        {header}
        <WindowsAppPanel />
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void info.refetch()}>Try again</Button>}>
          {errorMessage(info.error, "Couldn't load the connection details.")}
        </Banner>
      </div>
    )

  const d = info.data
  const mine = new Set<string>(s.user.allowed_protocols)
  const on = (p: 'sftp' | 'ftps' | 'ftp' | 'webdav', e?: Endpoint) => !!e && e.enabled && mine.has(p)
  const sftp = on('sftp', d.sftp) ? d.sftp : null
  const ftps = on('ftps', d.ftps) ? d.ftps : null
  const ftp = on('ftp', d.ftp) ? d.ftp : null
  const webdav = on('webdav', d.webdav) ? d.webdav : null
  const none = !sftp && !ftps && !ftp && !webdav

  return (
    <div className="page">
      {header}
      {none ? (
        <div className="stack">
        <WindowsAppPanel />
        <section className="panel">
          <div className="panel__body">
            <EmptyState icon="hard-drive" title="No drive or FTP access">
              Your account can't connect a network drive or an FTP app. Ask your administrator if you need one.
            </EmptyState>
          </div>
        </section>
        </div>
      ) : (
        <div className="stack">
          <WindowsAppPanel />
          <section className="panel" aria-labelledby="c0">
            <div className="panel__head">
              <h2 id="c0">Your username</h2>
            </div>
            <div className="panel__body">
              <div className="form-stack">
                <CopyField value={d.username} label="username" onCopied={copied} />
                <p className="help" style={{ margin: 0 }}>
                  Your password is the one you use to sign in here. <Link to="/account">Change password</Link>
                </p>
              </div>
            </div>
          </section>

          {webdav?.url && (
            <>
              <Panel id="c1" title="Windows File Explorer" badge="WebDAV">
                {webdav.url.startsWith('http://') && (
                  <Banner tone="warning">
                    This portal isn{'’'}t using HTTPS yet, and Windows only connects a drive over HTTPS. Until your administrator turns on HTTPS, use WinSCP below instead.
                  </Banner>
                )}
                <ol className="steps">
                  <li>
                    Open File Explorer, right-click <b>This PC</b>, and choose <b>Map network drive</b>.
                  </li>
                  <li>
                    Pick a drive letter, for example <b>Z:</b>.
                  </li>
                  <li>
                    In Folder, paste the address below and keep <b>Connect using different credentials</b> ticked.
                  </li>
                  <li>
                    Choose <b>Finish</b>, then enter your username and password.
                  </li>
                </ol>
                <div className="form-stack" style={{ marginTop: 'var(--space-3)' }}>
                  <CopyField value={webdav.url} label="WebDAV address" onCopied={copied} />
                  <p className="help" style={{ margin: 0 }}>
                    Windows copies files up to 50 MB through a mapped drive. For bigger files, use WinSCP.
                  </p>
                </div>
              </Panel>
              <Panel id="c4" title="macOS Finder" badge="WebDAV">
                <ol className="steps">
                  <li>
                    In Finder, choose <b>Go</b>, then <b>Connect to Server</b> (Command-K).
                  </li>
                  <li>
                    Paste the address below and choose <b>Connect</b>.
                  </li>
                  <li>Enter your username and password.</li>
                </ol>
                <div className="form-stack" style={{ marginTop: 'var(--space-3)' }}>
                  <CopyField value={webdav.url} label="WebDAV address for Finder" onCopied={copied} />
                </div>
              </Panel>
            </>
          )}

          {sftp && (
            <Panel id="c2" title="WinSCP or FileZilla" badge="SFTP">
              <div className="conn">
                {sftp.host && (
                  <ConnRow label="Host">
                    <CopyField value={sftp.host} label="SFTP host" onCopied={copied} />
                  </ConnRow>
                )}
                {sftp.port != null && (
                  <ConnRow label="Port">
                    <CopyField value={String(sftp.port)} label="SFTP port" onCopied={copied} />
                  </ConnRow>
                )}
                <ConnRow label="Protocol">
                  <span className="conn-row__v">SFTP</span>
                </ConnRow>
                {sftp.host_key_fingerprint && (
                  <ConnRow label="Host key fingerprint">
                    <CopyField value={sftp.host_key_fingerprint} label="host key fingerprint" onCopied={copied} />
                  </ConnRow>
                )}
              </div>
              {sftp.host_key_fingerprint && (
                <p className="help" style={{ margin: 'var(--space-2) 0 0' }}>
                  <Icon name="shield-check" size="sm" /> Check this matches the first time you connect. If it does not, stop and contact your administrator.
                </p>
              )}
            </Panel>
          )}

          {ftps && (
            <Panel id="c3" title="FTPS" badge="Explicit TLS">
              <div className="conn">
                {ftps.host && (
                  <ConnRow label="Host">
                    <CopyField value={ftps.host} label="FTPS host" onCopied={copied} />
                  </ConnRow>
                )}
                {ftps.port != null && (
                  <ConnRow label="Port">
                    <CopyField value={String(ftps.port)} label="FTPS port" onCopied={copied} />
                  </ConnRow>
                )}
                <ConnRow label="Encryption">
                  <span className="conn-row__v">{ftps.encryption ?? 'Require explicit FTP over TLS'}</span>
                </ConnRow>
              </div>
            </Panel>
          )}

          {ftp && (
            <Panel id="c5" title="FTP" badge="Not encrypted">
              <Banner tone="warning">Plain FTP sends your password and files without encryption. Use SFTP or FTPS if your app supports them.</Banner>
              <div className="conn" style={{ marginTop: 'var(--space-3)' }}>
                {ftp.host && (
                  <ConnRow label="Host">
                    <CopyField value={ftp.host} label="FTP host" onCopied={copied} />
                  </ConnRow>
                )}
                {ftp.port != null && (
                  <ConnRow label="Port">
                    <CopyField value={String(ftp.port)} label="FTP port" onCopied={copied} />
                  </ConnRow>
                )}
              </div>
            </Panel>
          )}

          {(d.support_email || d.support_phone) && (
            <p className="help">
              Need help connecting? {d.support_email && <a href={`mailto:${d.support_email}`}>{d.support_email}</a>}
              {d.support_email && d.support_phone && ' · '}
              {d.support_phone}
            </p>
          )}
        </div>
      )}
    </div>
  )
}
