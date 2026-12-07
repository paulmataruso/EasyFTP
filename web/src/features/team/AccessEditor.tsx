// SPDX-License-Identifier: AGPL-3.0-only

import { useId } from 'react'
import { Icon } from '../../components/Icon'
import { Banner, Skeleton } from '../../components/ui'
import { PROFILE_LABEL, profilesWithin, type AccessValue, type Profile, type TeamProject } from './access'

/** All-projects versus selected-projects choice, with a profile per project capped by the client's grant ceiling. */
export function AccessEditor({
  value,
  onChange,
  projects,
  loading,
  error,
  clientName,
}: {
  value: AccessValue
  onChange: (v: AccessValue) => void
  projects: TeamProject[] | undefined
  loading?: boolean
  error?: string | null
  clientName: string
}) {
  const name = useId()
  const selected = value.mode === 'selected'

  function toggle(p: TeamProject, on: boolean) {
    const picks = { ...value.picks }
    if (on) picks[p.project.id] = profilesWithin(p).includes('read_only') ? 'read_only' : (profilesWithin(p)[0] ?? 'read_only')
    else delete picks[p.project.id]
    onChange({ ...value, picks })
  }

  return (
    <fieldset className="fieldset">
      <legend>Access</legend>
      <label className={`radio-card${!selected ? ' is-on' : ''}`}>
        <input className="radio" type="radio" name={name} checked={!selected} onChange={() => onChange({ ...value, mode: 'all_client_projects' })} />
        <span>
          <b>All of {clientName}'s projects</b>
          <span className="help" style={{ display: 'block' }}>
            They get the same access you have on every project, now and later.
          </span>
        </span>
      </label>
      <div className={`radio-card${selected ? ' is-on' : ''}`} style={{ flexDirection: 'column', gap: 'var(--space-3)' }}>
        <label style={{ display: 'flex', gap: 'var(--space-3)', cursor: 'pointer' }}>
          <input className="radio" type="radio" name={name} checked={selected} onChange={() => onChange({ ...value, mode: 'selected' })} />
          <span>
            <b>Selected projects</b>
            <span className="help" style={{ display: 'block' }}>
              Choose each project and what they can do in it.
            </span>
          </span>
        </label>
        {selected && (
          <div className="proj-list">
            {loading && <Skeleton height={32} />}
            {error && <Banner tone="danger">{error}</Banner>}
            {projects?.length === 0 && <p className="help">No projects have been shared with {clientName} yet.</p>}
            {projects?.map((p) => {
              const id = `${name}-${p.project.id}`
              const pick = value.picks[p.project.id]
              const allowed = profilesWithin(p)
              const options: Profile[] = pick && !allowed.includes(pick as never) ? [...allowed, pick] : allowed
              return (
                <div className="proj-pick" key={p.project.id}>
                  <input type="checkbox" className="check" id={id} checked={!!pick} onChange={(e) => toggle(p, e.target.checked)} />
                  <label htmlFor={id} className="proj-pick__name">
                    <Icon name="building-2" />
                    {p.project.name}
                  </label>
                  <select
                    className="select select--sm"
                    aria-label={`Permission for ${p.project.name}`}
                    style={{ width: 150 }}
                    disabled={!pick}
                    value={pick ?? options[0] ?? ''}
                    onChange={(e) => onChange({ ...value, picks: { ...value.picks, [p.project.id]: e.target.value as Profile } })}
                  >
                    {options.map((o) => (
                      <option key={o} value={o} disabled={!allowed.includes(o as never)}>
                        {PROFILE_LABEL[o]}
                      </option>
                    ))}
                  </select>
                </div>
              )
            })}
          </div>
        )}
      </div>
    </fieldset>
  )
}
