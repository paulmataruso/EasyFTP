// SPDX-License-Identifier: AGPL-3.0-only

import { useBranding } from '../branding'

/**
 * The company logo for the current theme; `header` picks the app header wordmark instead of the sign-in logo.
 * Both images render; CSS shows the one matching data-theme.
 */
export function BrandLogo({ header = false, alt }: { header?: boolean; alt?: string }) {
  const b = useBranding()
  const name = alt ?? b.companyName
  const light = header ? b.wordmarkUrl : b.logoUrl
  const dark = header ? b.wordmarkDarkUrl : b.logoDarkUrl
  if (light === dark) return <img className="logo" src={light} alt={name} />
  return (
    <>
      <img className="logo logo--light" src={light} alt={name} />
      <img className="logo logo--dark" src={dark} alt={name} />
    </>
  )
}
