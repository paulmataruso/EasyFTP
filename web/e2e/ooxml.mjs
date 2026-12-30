// SPDX-License-Identifier: AGPL-3.0-only

// Minimal, valid OOXML (.docx, .xlsx, .pptx) for demo data. Plain Node, no dependencies. Output is deterministic:
// the same name and project always give the same bytes.

import { Buffer } from 'node:buffer'
import zlib from 'node:zlib'

function crc32(buf) {
  let c = ~0
  for (const b of buf) {
    c ^= b
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1))
  }
  return ~c >>> 0
}

/** A deflated zip with fixed timestamps. */
function zip(parts) {
  const local = []
  const central = []
  let offset = 0
  for (const [name, text] of Object.entries(parts)) {
    const raw = Buffer.from(text, 'utf8')
    const data = zlib.deflateRawSync(raw)
    const n = Buffer.from(name, 'utf8')
    // Fields shared by both headers: version, flags, method, time, date, crc, sizes, name length.
    const common = Buffer.alloc(24)
    common.writeUInt16LE(20, 0)
    common.writeUInt16LE(8, 4)
    common.writeUInt16LE(0x5b21, 8) // 2025-09-01
    common.writeUInt32LE(crc32(raw), 10)
    common.writeUInt32LE(data.length, 14)
    common.writeUInt32LE(raw.length, 18)
    common.writeUInt16LE(n.length, 22)
    const lh = Buffer.alloc(30)
    lh.writeUInt32LE(0x04034b50, 0)
    common.copy(lh, 4)
    const ch = Buffer.alloc(46)
    ch.writeUInt32LE(0x02014b50, 0)
    ch.writeUInt16LE(20, 4)
    common.copy(ch, 6)
    ch.writeUInt32LE(offset, 42)
    local.push(lh, n, data)
    central.push(ch, n)
    offset += lh.length + n.length + data.length
  }
  const dir = Buffer.concat(central)
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0)
  end.writeUInt16LE(central.length / 2, 8)
  end.writeUInt16LE(central.length / 2, 10)
  end.writeUInt32LE(dir.length, 12)
  end.writeUInt32LE(offset, 16)
  return Buffer.concat([...local, dir, end])
}

const esc = (t) => String(t).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const XML = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n'
const PKG = 'http://schemas.openxmlformats.org/package/2006'
const REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const CT = 'application/vnd.openxmlformats-officedocument'

const rels = (list) =>
  `${XML}<Relationships xmlns="${PKG}/relationships">${list.map(([type, target], i) => `<Relationship Id="rId${i + 1}" Type="${REL}/${type}" Target="${target}"/>`).join('')}</Relationships>`

function pack(mainPart, overrides, parts) {
  const types = Object.entries(overrides)
    .map(([part, type]) => `<Override PartName="/${part}" ContentType="${CT}.${type}+xml"/>`)
    .join('')
  return zip({
    '[Content_Types].xml': `${XML}<Types xmlns="${PKG}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>${types}</Types>`,
    '_rels/.rels': rels([['officeDocument', mainPart]]),
    ...parts,
  })
}

/** A Word document with a heading and paragraphs. */
export function makeDocx(title, paragraphs) {
  const W = 'http://schemas.openxmlformats.org/wordprocessingml/2006/main'
  const para = (text, style) => `<w:p>${style ? `<w:pPr><w:pStyle w:val="${style}"/></w:pPr>` : ''}<w:r><w:t xml:space="preserve">${esc(text)}</w:t></w:r></w:p>`
  return pack(
    'word/document.xml',
    { 'word/document.xml': 'wordprocessingml.document.main', 'word/styles.xml': 'wordprocessingml.styles' },
    {
      'word/document.xml': `${XML}<w:document xmlns:w="${W}"><w:body>${para(title, 'Heading1')}${paragraphs.map((p) => para(p)).join('')}<w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/></w:sectPr></w:body></w:document>`,
      'word/styles.xml': `${XML}<w:styles xmlns:w="${W}"><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:pPr><w:spacing w:after="160"/></w:pPr><w:rPr><w:sz w:val="22"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style></w:styles>`,
      'word/_rels/document.xml.rels': rels([['styles', 'styles.xml']]),
    },
  )
}

/** A one-sheet workbook. The first row is bold; numbers are stored as numbers. */
export function makeXlsx(sheetName, rows) {
  const S = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
  const cell = (v, r, c) => {
    const ref = `${String.fromCharCode(65 + c)}${r + 1}`
    const s = r === 0 ? ' s="1"' : ''
    return typeof v === 'number' ? `<c r="${ref}"${s}><v>${v}</v></c>` : `<c r="${ref}" t="inlineStr"${s}><is><t>${esc(v)}</t></is></c>`
  }
  const data = rows.map((row, r) => `<row r="${r + 1}">${row.map((v, c) => cell(v, r, c)).join('')}</row>`).join('')
  return pack(
    'xl/workbook.xml',
    { 'xl/workbook.xml': 'spreadsheetml.sheet.main', 'xl/worksheets/sheet1.xml': 'spreadsheetml.worksheet', 'xl/styles.xml': 'spreadsheetml.styles' },
    {
      'xl/workbook.xml': `${XML}<workbook xmlns="${S}" xmlns:r="${REL}"><sheets><sheet name="${esc(sheetName.slice(0, 31))}" sheetId="1" r:id="rId1"/></sheets></workbook>`,
      'xl/_rels/workbook.xml.rels': rels([['worksheet', 'worksheets/sheet1.xml'], ['styles', 'styles.xml']]),
      'xl/worksheets/sheet1.xml': `${XML}<worksheet xmlns="${S}"><cols><col min="1" max="${Math.max(...rows.map((r) => r.length))}" width="28" customWidth="1"/></cols><sheetData>${data}</sheetData></worksheet>`,
      'xl/styles.xml': `${XML}<styleSheet xmlns="${S}"><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`,
    },
  )
}

/** A one-slide presentation with a title and bullet lines (plus the master, layout and theme PowerPoint requires). */
export function makePptx(title, lines) {
  const NS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="${REL}" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
  const tree = (shapes) => `<p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>${shapes}</p:spTree></p:cSld>`
  const box = (id, name, x, y, cx, cy, size, texts) =>
    `<p:sp><p:nvSpPr><p:cNvPr id="${id}" name="${name}"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="${x}" y="${y}"/><a:ext cx="${cx}" cy="${cy}"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square"/><a:lstStyle/>${texts.map((t) => `<a:p><a:r><a:rPr lang="en-US" sz="${size}"/><a:t>${esc(t)}</a:t></a:r></a:p>`).join('')}</p:txBody></p:sp>`
  const clr = (n, v) => `<a:${n}><a:srgbClr val="${v}"/></a:${n}>`
  const colors = [['dk1', '000000'], ['lt1', 'FFFFFF'], ['dk2', '1F2937'], ['lt2', 'F3F4F6'], ['accent1', 'C2410C'], ['accent2', '2563EB'], ['accent3', '16A34A'], ['accent4', 'EAB308'], ['accent5', '7C3AED'], ['accent6', '0891B2'], ['hlink', '2563EB'], ['folHlink', '7C3AED']]
  const font = '<a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/>'
  const three = (s) => s.repeat(3)
  const theme = `${XML}<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Demo"><a:themeElements><a:clrScheme name="Demo">${colors.map(([n, v]) => clr(n, v)).join('')}</a:clrScheme><a:fontScheme name="Demo"><a:majorFont>${font}</a:majorFont><a:minorFont>${font}</a:minorFont></a:fontScheme><a:fmtScheme name="Demo"><a:fillStyleLst>${three('<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>')}</a:fillStyleLst><a:lnStyleLst>${three('<a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln>')}</a:lnStyleLst><a:effectStyleLst>${three('<a:effectStyle><a:effectLst/></a:effectStyle>')}</a:effectStyleLst><a:bgFillStyleLst>${three('<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>')}</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`
  return pack(
    'ppt/presentation.xml',
    {
      'ppt/presentation.xml': 'presentationml.presentation.main',
      'ppt/slides/slide1.xml': 'presentationml.slide',
      'ppt/slideLayouts/slideLayout1.xml': 'presentationml.slideLayout',
      'ppt/slideMasters/slideMaster1.xml': 'presentationml.slideMaster',
      'ppt/theme/theme1.xml': 'theme',
    },
    {
      'ppt/presentation.xml': `${XML}<p:presentation ${NS}><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst><p:sldId id="256" r:id="rId2"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`,
      'ppt/_rels/presentation.xml.rels': rels([['slideMaster', 'slideMasters/slideMaster1.xml'], ['slide', 'slides/slide1.xml'], ['theme', 'theme/theme1.xml']]),
      'ppt/slides/slide1.xml': `${XML}<p:sld ${NS}>${tree(box(2, 'Title', 838200, 685800, 10515600, 1200000, 4000, [title]) + box(3, 'Body', 838200, 2200000, 10515600, 3600000, 2400, lines))}</p:sld>`,
      'ppt/slides/_rels/slide1.xml.rels': rels([['slideLayout', '../slideLayouts/slideLayout1.xml']]),
      'ppt/slideLayouts/slideLayout1.xml': `${XML}<p:sldLayout ${NS} type="blank">${tree('')}</p:sldLayout>`,
      'ppt/slideLayouts/_rels/slideLayout1.xml.rels': rels([['slideMaster', '../slideMasters/slideMaster1.xml']]),
      'ppt/slideMasters/slideMaster1.xml': `${XML}<p:sldMaster ${NS}>${tree('')}<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`,
      'ppt/slideMasters/_rels/slideMaster1.xml.rels': rels([['slideLayout', '../slideLayouts/slideLayout1.xml'], ['theme', '../theme/theme1.xml']]),
      'ppt/theme/theme1.xml': theme,
    },
  )
}

/** Demo content for an office file name, or null when the name is not .docx, .xlsx or .pptx. */
export function makeOffice(fileName, project) {
  const m = /^(.*)\.(docx|xlsx|pptx)$/i.exec(fileName)
  if (!m) return null
  const [, title, ext] = m
  const lines = [`Project: ${project}`, 'Prepared by Northgate Construction', 'Status: In progress, review due 2026-12-11', 'This is demonstration data.']
  switch (ext.toLowerCase()) {
    case 'docx':
      return makeDocx(title, lines)
    case 'pptx':
      return makePptx(title, lines)
    default:
      return makeXlsx(title, [
        ['Item', 'Description', 'Status', 'Qty'],
        ['001', 'Structural steel shop drawings', 'Approved', 4],
        ['002', 'Concrete mix designs', 'Under review', 2],
        ['003', 'Door hardware schedule', 'Open', 1],
        ['Project', project, '', ''],
      ])
  }
}
