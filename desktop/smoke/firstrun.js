// SPDX-License-Identifier: AGPL-3.0-only
// First-run page checks (bundled origin). Reports via document.title, then connects to the portal.
(async () => {
  const inv = (c, a) => window.__TAURI_INTERNALS__.invoke(c, a)
  const out = { page: location.href }
  const t = async (k, f) => { try { out[k] = await f() } catch (e) { out[k + '_err'] = String(e) } }
  await t('state', () => inv('first_run_state'))
  await t('denied_open_in_app', () => inv('open_in_app', { projectId: 'x', path: '/a.pdf' }))
  await t('not_a_portal', () => inv('connect_portal', { address: 'http://127.0.0.1:1' }))
  await t('prefill_visible', async () => document.getElementById('address').value)
  document.title = 'E2E_RESULT:' + JSON.stringify(out)
  await new Promise((r) => setTimeout(r, 500))
  await t('connect', () => inv('connect_portal', { address: window.__E2E_ADDR__ }))
})()
