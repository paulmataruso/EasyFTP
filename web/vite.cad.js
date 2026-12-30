// SPDX-License-Identifier: AGPL-3.0-only

// Build support for the CAD viewers (src/features/cad).
//
// Caddy lets only /assets/cad-wasm/* compile WebAssembly, so every bundled worker and its .wasm is
// emitted there (cadWorker below; pdf.js is loaded by ?url and is not affected).
//
// That policy is 'wasm-unsafe-eval', which does not allow `new Function`. occt-import-js was built
// with Emscripten's dynamic code generation, so its two generators are replaced here with ordinary
// closures of the same behaviour. This modifies an LGPL-2.1 library: this file is the modification.
// Modified: 2026-12-30 (LGPL-2.1 section 2(b)).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const DIR = 'assets/cad-wasm'

const INVOKER = `var invokerFn=function(...args){
var destructors=needsDestructorStack?[]:null;
var thisWired=isClassMethodFunc?argTypes[1].toWireType(destructors,this):undefined;
var wired=[];for(var i=0;i<argCount-2;++i){wired.push(argTypes[i+2].toWireType(destructors,args[i]))}
var rv=isClassMethodFunc?cppInvokerFunc(cppTargetFunc,thisWired,...wired):cppInvokerFunc(cppTargetFunc,...wired);
if(needsDestructorStack){runDestructors(destructors)}else{for(var i=isClassMethodFunc?1:2;i<argTypes.length;++i){if(argTypes[i].destructorFunction!==null){argTypes[i].destructorFunction(i===1?thisWired:wired[i-2])}}}
if(returns){return argTypes[0].fromWireType(rv)}
};`

const METHOD_CALLER = `var invokerFunction=function(obj,func,destructorsRef,args){
var offset=0;var values=kind===0?[obj]:[];
for(var i=0;i<argCount;++i){values.push(types[i].readValueFromPointer(args+offset));offset+=types[i].argPackAdvance}
var rv=kind===1?new func(...values):func.call(...values);
if(!retType.isVoid){return emval_returnValue(retType,destructorsRef,rv)}
};`

/** Replaces the source between two markers (both included unless `keepEnd`), failing the build if they moved. */
function splice(source, start, end, replacement) {
  const from = source.indexOf(start)
  const to = source.indexOf(end, from)
  if (from < 0 || to < 0 || source.indexOf(start, from + 1) >= 0) throw new Error(`cad: occt-import-js changed, cannot find "${start}"`)
  return source.slice(0, from) + replacement + source.slice(to + end.length)
}

export function removeDynamicCode(source) {
  let out = splice(source, 'let[args,invokerFnBody]=createJsInvoker(', 'var invokerFn=newFunc(Function,args)(...closureArgs);', INVOKER)
  out = splice(out, 'var functionBody=`return function (obj, func, destructorsRef, args)', 'var invokerFunction=newFunc(Function,params)(...args);', METHOD_CALLER)
  if (out.includes('newFunc(Function')) throw new Error('cad: occt-import-js still generates code at run time')
  return out
}

// Set by the transform (which runs in the worker builds) and checked by the main build: a moved
// module path would otherwise skip it silently.
let occtPatched = false

function occtWithoutEval() {
  return {
    name: 'easyftp-occt-no-eval',
    transform(code, id) {
      if (!id.split('?')[0].endsWith('/occt-import-js/dist/occt-import-js.js')) return null
      const patched = removeDynamicCode(code)
      occtPatched = true
      return { code: patched, map: null }
    },
  }
}

const output = {
  entryFileNames: `${DIR}/[name]-[hash].js`,
  chunkFileNames: `${DIR}/[name]-[hash].js`,
  assetFileNames: `${DIR}/[name]-[hash][extname]`,
}

export const cadWorker = { format: 'es', plugins: () => [occtWithoutEval()], rolldownOptions: { output } }

// Licence texts served with the app, under /licenses/.
const LICENSES = {
  'occt-import-js': ['LICENSE.md', 'dist/license.occt-import-js.txt', 'dist/license.occt.txt'],
  'web-ifc': ['LICENSE.md'],
  'dxf-viewer': ['LICENSE'],
  'dwf-viewer': ['LICENSE', 'NOTICE'],
  three: ['LICENSE'],
  // Bundled with dxf-viewer: its dependencies, and theirs.
  earcut: ['LICENSE'],
  loglevel: ['LICENSE-MIT'],
  'opentype.js': ['LICENSE'],
  'tiny-inflate': ['LICENSE'],
  'string.prototype.codepointat': ['LICENSE-MIT.txt'],
}

const OCCT_NOTE = `occt-import-js 0.0.23 (LGPL-2.1) and Open CASCADE Technology are shipped in /assets/cad-wasm/.
The .wasm is the unmodified upstream binary and can be replaced on its own. The JavaScript loader is
modified at build time to avoid run-time code generation (new Function); the modification is
web/vite.cad.js (modified 2026-12-30) in the EasyFTP source: https://github.com/paulmataruso/EasyFTP
Upstream source: https://github.com/kovacsv/occt-import-js/tree/0.0.23
`

export function cadLicenses() {
  return {
    name: 'easyftp-cad-licenses',
    apply: 'build',
    buildStart() {
      occtPatched = false
    },
    buildEnd(error) {
      if (!error && !occtPatched) this.error('cad: occt-import-js was bundled without removing its run-time code generation')
    },
    generateBundle() {
      for (const [pkg, files] of Object.entries(LICENSES))
        for (const file of files) {
          const source = readFileSync(fileURLToPath(new URL(`./node_modules/${pkg}/${file}`, import.meta.url)))
          this.emitFile({ type: 'asset', fileName: `licenses/${pkg}/${file.split('/').pop()}`, source })
        }
      this.emitFile({ type: 'asset', fileName: 'licenses/occt-import-js/MODIFICATIONS.txt', source: OCCT_NOTE })
      const font = readFileSync(fileURLToPath(new URL('./src/assets/fonts/OFL-LiberationSans.txt', import.meta.url)))
      this.emitFile({ type: 'asset', fileName: 'licenses/liberation-sans/OFL.txt', source: font })
    },
  }
}
