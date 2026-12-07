// SPDX-License-Identifier: AGPL-3.0-only
// Runs inside the portal page (via the e2e hook). Reports through document.title as E2E_RESULT:<json>.
(async () => { try {
  const inv = (c, a) => window.__TAURI_INTERNALS__.invoke(c, a)
  const out = {}
  const t = async (k, f) => { try { out[k] = await f() } catch (e) { out[k + '_err'] = String(e) }; document.title = 'E2E_PART:' + k + ':' + JSON.stringify(out[k] ?? out[k + '_err']) }
  const cfg = window.__E2E__ || {}
  await t('info', () => inv('desktop_info'))
  await t('denied_first_run_state', () => inv('first_run_state'))     // must reject: not granted to the portal origin
  await t('denied_connect_portal', () => inv('connect_portal', { address: 'http://evil.example' }))
  await t('download_folder', () => inv('download_folder'))
  await t('login', async () => (await fetch('/api/v1/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'admin', password: 'admin' }) })).status)
  await t('open', () => inv('open_in_app', { projectId: cfg.projectId, path: '/spike.pdf' }))
  await t('open_bad_path', () => inv('open_in_app', { projectId: cfg.projectId, path: '/../x' }))
  // a plain browser-style download goes through on_download
  await t('download', async () => { const a = document.createElement('a'); a.href = '/api/v1/files/' + cfg.nodeId + '/content'; a.download = 'spike.pdf'; document.body.appendChild(a); a.click(); return 'clicked' })
  // the harness appends bytes to the edit-cache file; wait for the save-back
  const t0 = Date.now()
  while (Date.now() - t0 < 60000) {
    const s = await inv('edit_sessions')
    out.sessions = s
    if (s[0] && s[0].state === 'saved') break
    await new Promise((r) => setTimeout(r, 1500))
  }
  document.title = 'E2E_RESULT:' + JSON.stringify(out)
} catch (e) { document.title = 'E2E_RESULT:' + JSON.stringify({ fatal: String(e) }) } })()
