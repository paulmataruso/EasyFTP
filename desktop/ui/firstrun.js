// SPDX-License-Identifier: AGPL-3.0-only
// First-run page: pick a portal, validate it (in Rust), then the window navigates to it.
(function () {
  'use strict'
  const invoke = (cmd, args) => window.__TAURI_INTERNALS__.invoke(cmd, args)
  const $ = (id) => document.getElementById(id)
  const input = $('address'), status = $('status'), go = $('go'), insecure = $('insecure')

  function showError(msg) { status.textContent = msg; status.hidden = !msg }
  function looksInsecure(v) { return /^http:\/\//i.test(v.trim()) }
  input.addEventListener('input', () => { insecure.hidden = !looksInsecure(input.value); showError('') })

  $('form').addEventListener('submit', async (e) => {
    e.preventDefault()
    const address = input.value.trim()
    if (!address) { showError('Type the portal address first.'); input.focus(); return }
    go.disabled = true; go.textContent = 'Connecting…'; showError('')
    try {
      await invoke('connect_portal', { address })
    } catch (err) {
      showError(typeof err === 'string' ? err : 'Could not connect to that address.')
      go.disabled = false; go.textContent = 'Connect'
    }
  })

  function renderRecent(list) {
    const ul = $('recent'); ul.textContent = ''
    $('recent-wrap').hidden = list.length === 0
    for (const origin of list) {
      const li = document.createElement('li')
      const a = document.createElement('a'); a.href = '#'; a.textContent = origin
      a.addEventListener('click', (ev) => { ev.preventDefault(); input.value = origin; $('form').requestSubmit() })
      const b = document.createElement('button'); b.type = 'button'; b.className = 'forget'; b.textContent = 'Forget'
      b.setAttribute('aria-label', 'Forget ' + origin)
      b.addEventListener('click', async () => { renderRecent(await invoke('forget_portal', { origin })) })
      li.append(a, b); ul.append(li)
    }
  }

  invoke('first_run_state').then((s) => {
    if (s.hint) input.value = s.hint
    else if (location.hash.startsWith('#portal=')) input.value = decodeURIComponent(location.hash.slice(8))
    insecure.hidden = !looksInsecure(input.value)
    renderRecent(s.portals || [])
    input.focus()
  }).catch(() => input.focus())
})()
