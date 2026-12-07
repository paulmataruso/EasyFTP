// SPDX-License-Identifier: AGPL-3.0-only

import zlib from 'node:zlib'

function crc32(buf: Buffer): number {
  let c = ~0
  for (const b of buf) {
    c ^= b
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1))
  }
  return ~c >>> 0
}

function chunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4)
  len.writeUInt32BE(data.length)
  const td = Buffer.concat([Buffer.from(type), data])
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(td))
  return Buffer.concat([len, td, crc])
}

/** A 64x48 PNG with a horizontal colour gradient. */
export function makePng(): Buffer {
  const w = 64
  const h = 48
  const raw = Buffer.alloc((w * 3 + 1) * h)
  for (let y = 0; y < h; y++) {
    const row = y * (w * 3 + 1)
    for (let x = 0; x < w; x++) {
      raw[row + 1 + x * 3] = (x * 4) & 255
      raw[row + 2 + x * 3] = (y * 5) & 255
      raw[row + 3 + x * 3] = 160
    }
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w, 0)
  ihdr.writeUInt32BE(h, 4)
  ihdr[8] = 8
  ihdr[9] = 2
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', zlib.deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

/** A one-page PDF with visible text. */
export function makePdf(text = 'EasyFTP acceptance PDF'): Buffer {
  const objs = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    '',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ]
  const stream = `BT /F1 18 Tf 20 100 Td (${text}) Tj ET`
  objs[3] = `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`
  let out = '%PDF-1.4\n'
  const offsets: number[] = []
  objs.forEach((o, i) => {
    offsets.push(out.length)
    out += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = out.length
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`
  for (const o of offsets) out += `${String(o).padStart(10, '0')} 00000 n \n`
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

/** A multi-page, drawing-like PDF: sheet border, title block, grid bubbles, walls and room labels. Vector only, so it stays small. */
export function makeDrawingPdf(opts: { sheet: string; title: string; project: string; pages?: number }): Buffer {
  const W = 1224
  const H = 792
  const pages = opts.pages ?? 2
  const esc = (t: string) => t.replace(/[()\\]/g, '\\$&')
  const text = (x: number, y: number, size: number, t: string, bold = false) =>
    `BT /${bold ? 'F2' : 'F1'} ${size} Tf ${x} ${y} Td (${esc(t)}) Tj ET\n`
  const rect = (x: number, y: number, w: number, h: number, lw = 1) => `${lw} w ${x} ${y} ${w} ${h} re S\n`
  const line = (x1: number, y1: number, x2: number, y2: number, lw = 0.5) => `${lw} w ${x1} ${y1} m ${x2} ${y2} l S\n`
  const streams: string[] = []
  for (let p = 0; p < pages; p++) {
    let s = '0 G 0 g\n'
    s += rect(24, 24, W - 48, H - 48, 2)
    // Title block on the right.
    s += rect(W - 224, 24, 200, H - 48, 1.5)
    s += line(W - 224, 640, W - 24, 640, 1) + line(W - 224, 120, W - 24, 120, 1) + line(W - 224, 70, W - 24, 70, 1)
    s += text(W - 214, 740, 11, 'NORTHGATE CONSTRUCTION', true)
    s += text(W - 214, 724, 8, '1200 Industrial Parkway, Suite 400')
    s += text(W - 214, 700, 9, 'PROJECT')
    s += text(W - 214, 686, 10, opts.project, true)
    s += text(W - 214, 620, 9, 'SHEET TITLE')
    s += text(W - 214, 600, 12, opts.title, true)
    s += text(W - 214, 100, 9, 'SHEET NO.')
    s += text(W - 214, 78, 24, opts.sheet + (pages > 1 ? `.${p + 1}` : ''), true)
    s += text(W - 214, 42, 8, 'ISSUED FOR CONSTRUCTION  2026-11-18')
    // Structural grid.
    const x0 = 80
    const y0 = 90
    const gw = 130
    const gh = 120
    for (let i = 0; i < 7; i++) {
      s += line(x0 + i * gw, y0 - 20, x0 + i * gw, y0 + 5 * gh + 20, 0.4)
      s += rect(x0 + i * gw - 12, y0 + 5 * gh + 22, 24, 24, 0.8)
      s += text(x0 + i * gw - 4, y0 + 5 * gh + 30, 10, String.fromCharCode(65 + i), true)
    }
    for (let j = 0; j < 6; j++) {
      s += line(x0 - 20, y0 + j * gh, x0 + 6 * gw + 20, y0 + j * gh, 0.4)
      s += rect(x0 - 46, y0 + j * gh - 12, 24, 24, 0.8)
      s += text(x0 - 40, y0 + j * gh - 4, 10, String(j + 1), true)
    }
    // Walls: double lines forming rooms.
    s += rect(x0 + 10, y0 + 10, 6 * gw - 20, 5 * gh - 20, 4)
    s += rect(x0 + 14, y0 + 14, 6 * gw - 28, 5 * gh - 28, 1)
    for (let i = 1; i < 6; i += 2) s += line(x0 + i * gw, y0 + 12, x0 + i * gw, y0 + 5 * gh - 12, 3)
    s += line(x0 + 12, y0 + 2 * gh, x0 + 6 * gw - 12, y0 + 2 * gh, 3)
    s += line(x0 + 12, y0 + 4 * gh, x0 + 3 * gw, y0 + 4 * gh, 3)
    // Door swings and room tags.
    const rooms = ['EXAM 201', 'EXAM 202', 'CORRIDOR', 'NURSE STATION', 'SOILED UTILITY', 'IMAGING 210', 'STAFF LOUNGE', 'STORAGE']
    rooms.forEach((r, k) => (s += text(x0 + 30 + (k % 3) * 2 * gw, y0 + 50 + Math.floor(k / 3) * (1.7 * gh), 10, r + (p ? ` (${p + 1})` : ''), true)))
    // Dimension string along the bottom.
    s += line(x0, y0 - 40, x0 + 6 * gw, y0 - 40, 0.6)
    for (let i = 0; i <= 6; i++) s += line(x0 + i * gw, y0 - 46, x0 + i * gw, y0 - 34, 0.6)
    s += text(x0 + 2.6 * gw, y0 - 58, 9, "78'-0\" OVERALL")
    s += text(40, H - 46, 9, `${opts.title.toUpperCase()}   SCALE 1/8" = 1'-0"`)
    streams.push(s)
  }
  const objs: string[] = []
  const kids = streams.map((_, i) => `${3 + i * 2} 0 R`).join(' ')
  objs.push('<< /Type /Catalog /Pages 2 0 R >>')
  objs.push(`<< /Type /Pages /Kids [${kids}] /Count ${pages} >>`)
  const fontBase = 3 + pages * 2
  streams.forEach((s, i) => {
    objs.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${W} ${H}] /Contents ${4 + i * 2} 0 R /Resources << /Font << /F1 ${fontBase} 0 R /F2 ${fontBase + 1} 0 R >> >> >>`)
    objs.push(`<< /Length ${s.length} >>\nstream\n${s}endstream`)
  })
  objs.push('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>')
  objs.push('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>')
  // Document title, shown by PDF viewers instead of the URL's last segment.
  objs.push(`<< /Title (${pdfText(`${opts.sheet} ${opts.title}`)}) /Producer (EasyFTP demo data) >>`)
  const info = objs.length
  let out = '%PDF-1.4\n'
  const offsets: number[] = []
  objs.forEach((o, i) => {
    offsets.push(out.length)
    out += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = out.length
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`
  for (const o of offsets) out += `${String(o).padStart(10, '0')} 00000 n \n`
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R /Info ${info} 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

/** A text-only submittal-style PDF, one or more pages. */
export function makeDocPdf(title: string, lines: string[], pages = 1): Buffer {
  const esc = (t: string) => t.replace(/[()\\]/g, '\\$&')
  const streams: string[] = []
  for (let p = 0; p < pages; p++) {
    let s = `BT /F2 18 Tf 56 730 Td (${esc(title)}) Tj ET\n`
    lines.forEach((l, i) => (s += `BT /F1 11 Tf 56 ${700 - i * 18} Td (${esc(l)}) Tj ET\n`))
    s += `BT /F1 9 Tf 56 36 Td (Northgate Construction - Page ${p + 1} of ${pages}) Tj ET\n`
    streams.push(s)
  }
  const objs: string[] = ['<< /Type /Catalog /Pages 2 0 R >>', `<< /Type /Pages /Kids [${streams.map((_, i) => `${3 + i * 2} 0 R`).join(' ')}] /Count ${pages} >>`]
  const fb = 3 + pages * 2
  streams.forEach((s, i) => {
    objs.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents ${4 + i * 2} 0 R /Resources << /Font << /F1 ${fb} 0 R /F2 ${fb + 1} 0 R >> >> >>`)
    objs.push(`<< /Length ${s.length} >>\nstream\n${s}endstream`)
  })
  objs.push('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>', '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>')
  // Document title, shown by PDF viewers instead of the URL's last segment.
  objs.push(`<< /Title (${pdfText(title)}) /Producer (EasyFTP demo data) >>`)
  const info = objs.length
  let out = '%PDF-1.4\n'
  const offsets: number[] = []
  objs.forEach((o, i) => {
    offsets.push(out.length)
    out += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = out.length
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`
  for (const o of offsets) out += `${String(o).padStart(10, '0')} 00000 n \n`
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R /Info ${info} 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

/** Escapes a string for a PDF literal string. */
function pdfText(t: string): string {
  return t.replace(/[\\()]/g, (c) => '\\' + c)
}
