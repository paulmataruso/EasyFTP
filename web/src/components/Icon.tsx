// SPDX-License-Identifier: AGPL-3.0-only

import type { SVGProps } from 'react'

export interface IconProps extends Omit<SVGProps<SVGSVGElement>, 'name'> {
  /** Lucide icon id in /icons.svg, e.g. "house". */
  name: string
  size?: 'sm' | 'lg'
}

/** Decorative by default (aria-hidden). Pass aria-label to expose it. */
export function Icon({ name, size, className, ...rest }: IconProps) {
  const cls = ['icon', size ? `icon--${size}` : '', className ?? ''].filter(Boolean).join(' ')
  const labelled = rest['aria-label'] != null
  return (
    <svg className={cls} aria-hidden={labelled ? undefined : true} role={labelled ? 'img' : undefined} {...rest}>
      <use href={`${import.meta.env.BASE_URL}icons.svg#${name}`} />
    </svg>
  )
}
