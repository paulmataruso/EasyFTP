#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Replaces demo .docx/.xlsx/.pptx files whose bytes are really plain text (the cause of OnlyOffice's "Choose TXT
// options" dialog) with real OOXML, as a new version under the same name. Only demo projects are touched, and only
// files that are small, valid UTF-8 text; real office files are never overwritten, so it is safe to re-run.
//
//   BASE_URL=http://host ADMIN_PASSWORD=... node scripts/fix-office-demo.mjs [--project <id|code|name>]... [--dry-run]

/* global console, TextDecoder */
import { parseArgs } from 'node:util'
import process from 'node:process'
import { DemoApi, DEMO_PROJECTS } from '../web/e2e/demoApi.mjs'
import { makeOffice } from '../web/e2e/ooxml.mjs'

const MAX_FAKE_BYTES = 4096

/** True for UTF-8 text without control characters, which no zip or OLE office file is. */
function isPlainText(data) {
  try {
    const text = new TextDecoder('utf-8', { fatal: true }).decode(data)
    return ![...text].some((c) => c < ' ' && !'\t\r\n'.includes(c))
  } catch {
    return false
  }
}

const { values: args } = parseArgs({ options: { project: { type: 'string', multiple: true }, 'dry-run': { type: 'boolean' } } })
const api = await DemoApi.fromEnv()
const active = (await api.projects()).filter((p) => p.status === undefined || p.status === 'active')
const wanted = args.project ?? []
const targets = active.filter((p) => DEMO_PROJECTS.includes(p.name) || [p.id, p.code, p.name].some((v) => wanted.includes(v)))
if (!targets.length) {
  console.error('No demo project found. Pass --project with one of:')
  for (const p of active) console.error(`  ${p.id}  ${p.code ?? ''}  ${p.name}`)
  process.exit(1)
}

let replaced = 0
let failed = 0
async function walk(project, parentId, dir) {
  for (const n of await api.children(project.id, parentId)) {
    const rel = `${dir}/${n.name}`
    if (n.kind === 'dir') {
      await walk(project, n.id, rel)
      continue
    }
    const data = makeOffice(n.name, project.name)
    if (!data || n.size_bytes > MAX_FAKE_BYTES) continue
    try {
      if (!isPlainText(await api.download(n.id))) {
        console.log(`skip    ${rel} (not plain text)`)
        continue
      }
      console.log(`${args['dry-run'] ? 'would replace' : 'replace'} ${rel} (${n.size_bytes} bytes of text -> ${data.length} bytes of OOXML)`)
      if (!args['dry-run']) await api.upload({ projectId: project.id, parentId, name: n.name, data, conflict: 'replace' })
      replaced++
    } catch (err) {
      failed++
      console.error(`FAILED  ${rel}: ${err.message}`)
    }
  }
}

for (const p of targets) {
  console.log(`Project: ${p.name} (${p.id})`)
  await walk(p, null, '')
}
console.log(`${replaced} file(s) ${args['dry-run'] ? 'to replace' : 'replaced'}, ${failed} failed`)
if (failed) process.exit(1)
