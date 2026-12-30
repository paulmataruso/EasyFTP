// SPDX-License-Identifier: AGPL-3.0-only

// pdf.js loads character maps, the 14 standard fonts and its image decoders by
// file name at run time, so they cannot go through the hashed asset pipeline.
// This serves them from node_modules in dev and copies them into the build under
// /pdfjs/. Nothing comes from a CDN.
import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const DIRS = ['cmaps', 'standard_fonts', 'wasm', 'iccs']
const root = new URL('./node_modules/pdfjs-dist/', import.meta.url)
const list = (dir) => readdirSync(fileURLToPath(new URL(`${dir}/`, root)))
const read = (dir, name) => readFileSync(fileURLToPath(new URL(`${dir}/${name}`, root)))

export function pdfjsAssets() {
  return {
    name: 'easyftp-pdfjs-assets',
    configureServer(server) {
      server.middlewares.use('/pdfjs', (req, res, next) => {
        const [dir, name] = (req.url ?? '').split('?')[0].split('/').slice(1)
        if (!DIRS.includes(dir) || !list(dir).includes(name)) return next()
        res.setHeader('Content-Type', name.endsWith('.js') ? 'text/javascript' : 'application/octet-stream')
        res.end(read(dir, name))
      })
    },
    generateBundle() {
      for (const dir of DIRS) for (const name of list(dir)) this.emitFile({ type: 'asset', fileName: `pdfjs/${dir}/${name}`, source: read(dir, name) })
    },
  }
}
