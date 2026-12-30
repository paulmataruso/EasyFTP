// SPDX-License-Identifier: AGPL-3.0-only

/** True when this browser can create a WebGL 2 context (three.js needs version 2). */
export function hasWebGL(): boolean {
  try {
    const gl = document.createElement('canvas').getContext('webgl2')
    // Browsers cap the number of live contexts, so give this one straight back.
    gl?.getExtension('WEBGL_lose_context')?.loseContext()
    return !!gl
  } catch {
    return false
  }
}
