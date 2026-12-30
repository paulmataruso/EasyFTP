// SPDX-License-Identifier: AGPL-3.0-only

import type { PluginOption, UserConfig } from 'vite'

export const cadWorker: NonNullable<UserConfig['worker']>
export function cadLicenses(): PluginOption
export function removeDynamicCode(source: string): string
