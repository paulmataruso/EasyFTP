// SPDX-License-Identifier: AGPL-3.0-only

export function makeDocx(title: string, paragraphs: string[]): Buffer
export function makeXlsx(sheetName: string, rows: (string | number)[][]): Buffer
export function makePptx(title: string, lines: string[]): Buffer
export function makeOffice(fileName: string, project: string): Buffer | null
