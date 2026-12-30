// SPDX-License-Identifier: AGPL-3.0-only

import * as THREE from 'three'
import type { MeshPart } from './parts'

export const DEFAULT_COLOR = 0x9aa4b2

export const defaultMaterial = () => new THREE.MeshStandardMaterial({ color: DEFAULT_COLOR, metalness: 0.1, roughness: 0.7, side: THREE.DoubleSide })

export function buildGroup(parts: MeshPart[]): THREE.Group {
  const group = new THREE.Group()
  for (const part of parts) {
    const geometry = new THREE.BufferGeometry()
    geometry.setAttribute('position', new THREE.BufferAttribute(part.positions, 3))
    if (part.indices) geometry.setIndex(new THREE.BufferAttribute(part.indices, 1))
    if (part.normals) geometry.setAttribute('normal', new THREE.BufferAttribute(part.normals, 3))
    else geometry.computeVertexNormals()
    const material = defaultMaterial()
    if (part.color) material.color.setRGB(...part.color, THREE.SRGBColorSpace)
    if (part.opacity !== undefined && part.opacity < 1) {
      material.transparent = true
      material.opacity = part.opacity
      material.depthWrite = false
    }
    group.add(new THREE.Mesh(geometry, material))
  }
  return group
}
