// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { Icon } from '../../components/Icon'
import { getThemePref, setThemePref, type ThemePref } from '../../theme'
import { useToast } from '../../components/ui'
import { useUpdateProfile } from './ProfilePanel'

const OPTIONS: { pref: ThemePref; label: string; icon: string }[] = [
  { pref: 'light', label: 'Light', icon: 'sun' },
  { pref: 'dark', label: 'Dark', icon: 'moon' },
  { pref: 'system', label: 'Match my system', icon: 'monitor' },
]

function Preview({ pref }: { pref: ThemePref }) {
  if (pref === 'system')
    return (
      <span className="theme-pv theme-pv--split" aria-hidden="true">
        <span className="theme-pv theme-pv--light">
          <i />
          <b />
        </span>
        <span className="theme-pv theme-pv--dark">
          <i />
          <b />
        </span>
      </span>
    )
  return (
    <span className={`theme-pv theme-pv--${pref}`} aria-hidden="true">
      <i />
      <b />
      <b />
    </span>
  )
}

export function AppearancePanel() {
  const [pref, setPref] = useState<ThemePref>(getThemePref)
  const update = useUpdateProfile()
  const notify = useToast()

  function choose(next: ThemePref) {
    setPref(next)
    setThemePref(next)
    // The choice applies on this device at once; saving it lets other devices follow.
    update.mutate({ preferences: { theme: next } }, { onError: () => notify.show({ message: "Theme changed here, but couldn't be saved to your account.", icon: 'triangle-alert' }) })
  }

  return (
    <section className="panel" aria-labelledby="a3">
      <div className="panel__head">
        <h2 id="a3">Appearance</h2>
      </div>
      <div className="panel__body">
        <fieldset className="fieldset" style={{ border: 0, padding: 0, margin: 0 }}>
          <legend className="visually-hidden">Theme</legend>
          <div className="theme-grid">
            {OPTIONS.map((o) => (
              <label key={o.pref} className={`radio-card theme-card${pref === o.pref ? ' is-on' : ''}`}>
                <input className="radio" type="radio" name="theme" checked={pref === o.pref} onChange={() => choose(o.pref)} />
                <span className="theme-card__body">
                  <span className="theme-card__label">
                    <Icon name={o.icon} />
                    {o.label}
                  </span>
                  <Preview pref={o.pref} />
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      </div>
    </section>
  )
}
