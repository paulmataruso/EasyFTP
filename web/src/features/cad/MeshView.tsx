// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback } from 'react'
import * as THREE from 'three'
import { MTLLoader } from 'three/examples/jsm/loaders/MTLLoader.js'
import { OBJLoader } from 'three/examples/jsm/loaders/OBJLoader.js'
import { STLLoader } from 'three/examples/jsm/loaders/STLLoader.js'
import { fetchNodeByPath } from '../files/api'
import { canDownload, parentPath } from '../files/format'
import { buildGroup, DEFAULT_COLOR, defaultMaterial } from './build'
import { runMeshWorker } from './runWorker'
import { extensionOf, fetchBytes, sourceUrl, type ViewerProps } from './source'
import { ThreeCanvas } from './ThreeCanvas'

const MAX_MTL = 5_000_000

/** STL, STEP and IGES are conventionally Z-up; the scene is Y-up. */
function zUp(object: THREE.Object3D) {
  object.rotation.x = -Math.PI / 2
  object.updateMatrixWorld()
  return object
}

function parseStl(buffer: ArrayBuffer) {
  const geometry = new STLLoader().parse(buffer)
  const material = defaultMaterial()
  // Some binary STL files carry per-face colours.
  if (geometry.hasAttribute('color')) {
    material.vertexColors = true
    material.color.set(0xffffff)
  } else material.color.set(DEFAULT_COLOR)
  return zUp(new THREE.Mesh(geometry, material))
}

/** The .mtl beside an .obj (the one it names, else the same base name). Missing or unreadable means default material. */
async function siblingMaterials(text: string, node: ViewerProps['node'], projectId: string, signal: AbortSignal) {
  const named = /^mtllib[ \t]+(.+?)[ \t\r]*$/m.exec(text)?.[1]
  const name = named?.split(/[\\/]/).pop() ?? node.name.replace(/\.obj$/i, '.mtl')
  try {
    const mtl = await fetchNodeByPath(projectId, `${parentPath(node.path)}/${name}`)
    if (mtl.kind !== 'file' || !canDownload(mtl) || (mtl.size_bytes ?? 0) > MAX_MTL) return null
    const source = new TextDecoder().decode(await fetchBytes(sourceUrl(mtl.id, mtl.modified_at), signal))
    // Texture maps would be requested by relative URL, which does not exist here; keep colours only.
    const materials = new MTLLoader().parse(source.replace(/^[ \t]*(map_\S+|norm|bump|disp|decal|refl)\b.*$/gim, ''), '')
    materials.preload()
    return materials
  } catch {
    return null
  }
}

async function parseObj(buffer: ArrayBuffer, node: ViewerProps['node'], projectId: string, signal: AbortSignal) {
  const text = new TextDecoder().decode(buffer)
  const loader = new OBJLoader()
  const materials = await siblingMaterials(text, node, projectId, signal)
  if (materials) loader.setMaterials(materials)
  const object = loader.parse(text)
  let meshes = 0
  object.traverse((o) => {
    const mesh = o as THREE.Mesh
    if (!mesh.isMesh) return
    meshes++
    if (!materials) mesh.material = defaultMaterial()
    else for (const m of [mesh.material].flat()) m.side = THREE.DoubleSide
  })
  if (!meshes) throw new Error('The file contains no displayable geometry.')
  return object
}

export default function MeshView({ node, projectId, url }: ViewerProps) {
  const ext = extensionOf(node.name)
  const load = useCallback(
    async (signal: AbortSignal): Promise<THREE.Object3D> => {
      const buffer = await fetchBytes(url, signal)
      if (ext === 'stl') return parseStl(buffer)
      if (ext === 'obj') return parseObj(buffer, node, projectId, signal)
      const format = ext === 'iges' || ext === 'igs' ? 'iges' : 'step'
      // A dedicated same-origin worker under /assets/cad-wasm/, the one path allowed to compile WebAssembly.
      const worker = new Worker(new URL('./occt.worker.ts', import.meta.url), { type: 'module' })
      return zUp(buildGroup(await runMeshWorker(worker, { buffer, format }, signal)))
    },
    // The node object changes on refetch without the content changing; `url` tracks the content.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [url, ext, node.id, projectId],
  )
  const slow = ext !== 'stl' && ext !== 'obj'
  return <ThreeCanvas label={`3D model ${node.name}`} loadingText={slow ? 'Converting model… this can take a while.' : 'Loading model…'} load={load} />
}
