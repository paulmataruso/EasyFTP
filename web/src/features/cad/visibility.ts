// SPDX-License-Identifier: AGPL-3.0-only

import type { Discipline } from './disciplines'
import type { IfcGroup } from './mergeIfc'

export interface Visibility {
  offDisciplines: ReadonlySet<Discipline>
  offStoreys: ReadonlySet<number>
  /** Express IDs hidden one by one. */
  hidden: ReadonlySet<number>
}

export const ALL_VISIBLE: Visibility = { offDisciplines: new Set(), offStoreys: new Set(), hidden: new Set() }

export type VisibilityAction =
  | { type: 'discipline'; discipline: Discipline; on: boolean }
  | { type: 'storey'; storey: number; on: boolean }
  | { type: 'onlyDiscipline'; discipline: Discipline; all: readonly Discipline[] }
  | { type: 'onlyStorey'; storey: number; count: number }
  | { type: 'hide'; ids: readonly number[] }
  | { type: 'isolate'; ids: readonly number[]; all: Iterable<number> }
  | { type: 'unhideAll' }
  | { type: 'showAll' }

const toggled = <T>(set: ReadonlySet<T>, value: T, on: boolean) => {
  const next = new Set(set)
  if (on) next.delete(value)
  else next.add(value)
  return next
}

export function visibilityReducer(state: Visibility, action: VisibilityAction): Visibility {
  switch (action.type) {
    case 'discipline':
      return { ...state, offDisciplines: toggled(state.offDisciplines, action.discipline, action.on) }
    case 'storey':
      return { ...state, offStoreys: toggled(state.offStoreys, action.storey, action.on) }
    case 'onlyDiscipline':
      return { ...state, offDisciplines: new Set(action.all.filter((d) => d !== action.discipline)) }
    case 'onlyStorey':
      return { ...state, offStoreys: new Set(Array.from({ length: action.count }, (_, i) => i).filter((i) => i !== action.storey)) }
    case 'hide':
      return { ...state, hidden: new Set([...state.hidden, ...action.ids]) }
    case 'isolate': {
      const keep = new Set(action.ids)
      const hidden = new Set<number>()
      for (const id of action.all) if (!keep.has(id)) hidden.add(id)
      return { ...state, hidden }
    }
    case 'unhideAll':
      return { ...state, hidden: new Set() }
    case 'showAll':
      return ALL_VISIBLE
  }
}

export const layerOn = (v: Visibility, discipline: Discipline, storey: number) => !v.offDisciplines.has(discipline) && !v.offStoreys.has(storey)

/** Writes the indices of the group's elements that are not hidden into `target`; returns how many. */
export function keptIndices(group: IfcGroup, hidden: ReadonlySet<number>, target: Uint32Array): number {
  let at = 0
  for (const e of group.elements) {
    if (hidden.has(e.id)) continue
    target.set(group.indices.subarray(e.indexStart, e.indexStart + e.indexCount), at)
    at += e.indexCount
  }
  return at
}
