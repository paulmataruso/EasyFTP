// SPDX-License-Identifier: AGPL-3.0-only
(function () {
  'use strict'
  const invoke = (cmd, args) => window.__TAURI_INTERNALS__.invoke(cmd, args)
  const portal = decodeURIComponent((location.hash.match(/portal=([^&]*)/) || [])[1] || '')
  document.getElementById('portal').textContent = portal || 'your portal'
  const status = document.getElementById('status')
  document.getElementById('retry').addEventListener('click', async () => {
    status.hidden = true
    try { await invoke('reload_portal') } catch (e) { status.textContent = typeof e === 'string' ? e : 'Still cannot connect.'; status.hidden = false }
  })
  document.getElementById('change').addEventListener('click', () => invoke('change_portal'))
})()
