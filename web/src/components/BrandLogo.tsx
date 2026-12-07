// SPDX-License-Identifier: AGPL-3.0-only

import { useBranding } from '../branding'

/** The company logo for the current theme. Both images render; CSS shows the one matching data-theme. */
export function BrandLogo({ compact = false, alt }: { compact?: boolean; alt?: string }) {
  const b = useBranding()
  const name = alt ?? b.companyName
  const light = compact ? b.markUrl : b.logoUrl
  const dark = compact ? b.markUrl : b.logoDarkUrl
  if (light === dark) return <img className="logo" src={light} alt={name} />
  return (
    <>
      <img className="logo logo--light" src={light} alt={name} />
      <img className="logo logo--dark" src={dark} alt={name} />
    </>
  )
}
