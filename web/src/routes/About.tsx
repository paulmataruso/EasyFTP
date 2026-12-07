// SPDX-License-Identifier: AGPL-3.0-only

import { useAbout, type AboutInfo } from '../api/endpoints'
import { useBranding } from '../branding'
import { Icon } from '../components/Icon'

const REPO = 'https://github.com/paulmataruso/EasyFTP'

// Shown until GET /about answers (or if it cannot), so the licence notice,
// source offer and SFTPGo attribution are never missing from this page.
const FALLBACK: AboutInfo = {
  product_name: 'EasyFTP',
  version: '',
  license: { spdx: 'AGPL-3.0-only', source_url: REPO },
  sftpgo: { version: '2.7.6', source_url: 'https://github.com/drakkan/sftpgo/tree/v2.7.6' },
  components: [],
}

export function AboutPage() {
  const brand = useBranding()
  const about = useAbout().data ?? FALLBACK
  const sftpgo = about.sftpgo
  const build = [about.version, about.build_commit?.slice(0, 12)].filter(Boolean).join(' · ')
  return (
    <main className="page">
      <div className="page-title">
        <div>
          <h1>About and source code</h1>
          <p>Licence, source code and credits for this portal.</p>
        </div>
      </div>
      <div className="stack">
        <section className="panel" aria-labelledby="p1">
          <div className="panel__head">
            <h2 id="p1">EasyFTP</h2>
          </div>
          <div className="panel__body">
            <dl className="kv kv--wide">
              <dt>Product</dt>
              <dd>EasyFTP, branded for {brand.companyName}</dd>
              {build && (
                <>
                  <dt>Version</dt>
                  <dd>{build}</dd>
                </>
              )}
              <dt>Licence</dt>
              <dd>GNU Affero General Public License v3.0 only (AGPL-3.0-only)</dd>
            </dl>
            <p className="prose">
              This software is free software. You may use, study, share and change it under the terms of the
              AGPL-3.0-only. In plain language: if you use this portal over a network, you are entitled to the complete
              source code of the exact version that is running, including any changes the operator made. This notice is
              that offer.
            </p>
            <p style={{ margin: 0 }}>
              <a className="btn btn--primary" href={about.license.source_url} rel="noreferrer">
                <Icon name="download" />
                Download the source code for this version
              </a>{' '}
              <a className="btn btn--ghost" href="https://www.gnu.org/licenses/agpl-3.0.html" rel="noreferrer">
                <Icon name="external-link" />
                View the AGPL-3.0 text
              </a>
            </p>
          </div>
        </section>
        <section className="panel" aria-labelledby="p2">
          <div className="panel__head">
            <h2 id="p2">File transfer engine</h2>
            <span className="badge badge--outline">SFTPGo {sftpgo.version}</span>
          </div>
          <div className="panel__body">
            <p className="prose">
              File transfer powered by SFTPGo {sftpgo.version}. SFTP, FTPS and WebDAV access in this portal is provided by SFTPGo,
              by Nicola Murino and contributors, used here unmodified. SFTPGo is licensed under the AGPL-3.0-only with
              additional terms that require this attribution and a link to its source code.
            </p>
            <p className="prose">
              SFTPGo is a trademark of Nicola Murino. EasyFTP and {brand.companyName} are independent of the SFTPGo
              project and are not affiliated with, endorsed by or sponsored by it.
            </p>
            <p style={{ margin: 0 }}>
              <a className="btn" href={sftpgo.source_url} rel="noreferrer">
                <Icon name="external-link" />
                Source code for SFTPGo {sftpgo.version}
              </a>
            </p>
          </div>
        </section>
        <section className="panel" aria-labelledby="p3">
          <div className="panel__head">
            <h2 id="p3">Third-party components</h2>
            <a className="btn btn--sm btn--ghost" href={`${REPO}/blob/main/THIRD_PARTY_NOTICES.md`} rel="noreferrer">
              <Icon name="file-text" />
              Full licence texts and notices
            </a>
          </div>
          <div className="panel__body panel__body--flush">
            <table className="table table--plain" aria-label="Third-party components">
              <thead>
                <tr>
                  <th>Component</th>
                  <th>Used for</th>
                  <th style={{ width: 240 }}>Licence</th>
                </tr>
              </thead>
              <tbody>
                {about.components.map((c) => (
                  <tr key={c.name}>
                    <td>{c.name}</td>
                    <td>{c.used_for}</td>
                    <td>{c.license}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      </div>
    </main>
  )
}
