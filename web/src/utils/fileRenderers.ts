export { formatFileBytes } from './formatters'

export function appendDownloadParam(rawUrl: string): string {
  if (!rawUrl) return ''
  return `${rawUrl}${rawUrl.includes('?') ? '&' : '?'}download=1`
}

export function fileRawUrl(
  workspaceId: string,
  path: string,
  ownerUserId?: number,
  threadId?: string,
): string {
  const params = new URLSearchParams({ workspaceId, path })
  if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
  if (threadId) params.set('threadId', threadId)
  return `/api/query/file/raw?${params.toString()}`
}

export function fileDownloadUrl(
  workspaceId: string,
  path: string,
  ownerUserId?: number,
  threadId?: string,
): string {
  const params = new URLSearchParams({ workspaceId, path, download: '1' })
  if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
  if (threadId) params.set('threadId', threadId)
  return `/api/query/file/raw?${params.toString()}`
}

export function colIndexToLabel(idx: number): string {
  let n = idx + 1
  let label = ''
  while (n > 0) {
    const rem = (n - 1) % 26
    label = String.fromCharCode(65 + rem) + label
    n = Math.floor((n - 1) / 26)
  }
  return label
}

/**
 * RFC 4180 compliant CSV/TSV parser supporting quoted fields, escaped quotes,
 * embedded newlines, and leading UTF-8 BOM.
 */
export function parseDelimitedTable(raw: string, delimiter: ',' | '\t' = ','): string[][] {
  if (!raw) return []
  const text = raw.charCodeAt(0) === 0xfeff ? raw.slice(1) : raw
  const rows: string[][] = []
  let row: string[] = []
  let cell = ''
  let inQuotes = false

  for (let i = 0; i < text.length; i++) {
    const ch = text[i]
    if (inQuotes) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          cell += '"'
          i++
        } else {
          inQuotes = false
        }
      } else {
        cell += ch
      }
      continue
    }

    if (ch === '"' && cell === '') {
      inQuotes = true
    } else if (ch === delimiter) {
      row.push(cell)
      cell = ''
    } else if (ch === '\r') {
      if (text[i + 1] === '\n') i++
      row.push(cell)
      rows.push(row)
      row = []
      cell = ''
    } else if (ch === '\n') {
      row.push(cell)
      rows.push(row)
      row = []
      cell = ''
    } else {
      cell += ch
    }
  }

  if (cell !== '' || row.length > 0) {
    row.push(cell)
    rows.push(row)
  }

  // Drop trailing single empty row caused by final newline.
  if (rows.length > 1) {
    const last = rows[rows.length - 1]
    if (last.length === 1 && last[0] === '') {
      rows.pop()
    }
  }
  return rows
}

const EXT_TO_HLJS_LANG: Record<string, string> = {
  go: 'go',
  ts: 'typescript',
  tsx: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  js: 'javascript',
  jsx: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  py: 'python',
  rs: 'rust',
  java: 'java',
  kt: 'kotlin',
  kts: 'kotlin',
  c: 'c',
  h: 'c',
  cc: 'cpp',
  cpp: 'cpp',
  cxx: 'cpp',
  hpp: 'cpp',
  swift: 'swift',
  php: 'php',
  css: 'css',
  scss: 'scss',
  less: 'scss',
  html: 'xml',
  htm: 'xml',
  xml: 'xml',
  svg: 'xml',
  vue: 'xml',
  json: 'json',
  jsonc: 'json',
  yaml: 'yaml',
  yml: 'yaml',
  toml: 'ini',
  ini: 'ini',
  conf: 'ini',
  cfg: 'ini',
  service: 'ini',
  sh: 'bash',
  bash: 'bash',
  zsh: 'bash',
  sql: 'sql',
  md: 'markdown',
  markdown: 'markdown',
  diff: 'diff',
  patch: 'diff',
  dockerfile: 'dockerfile',
}

export function detectHighlightLang(filePath: string): string {
  const base = (filePath || '').split('/').pop()?.toLowerCase() || ''
  if (base === 'dockerfile') return 'dockerfile'
  const dot = base.lastIndexOf('.')
  if (dot < 0) return ''
  const ext = base.slice(dot + 1)
  return EXT_TO_HLJS_LANG[ext] || ''
}

export interface DocxSegment {
  kind: 'text' | 'ins' | 'del'
  text: string
  revId?: string
  author?: string
  date?: string
  bold?: boolean
  italic?: boolean
}

export interface DocxBlock {
  id: string
  index: number
  style: string
  align?: string
  inTable?: boolean
  tableIndex?: number
  rowIndex?: number
  colIndex?: number
  hasMedia?: boolean
  text: string
  segments?: DocxSegment[]
}

export type DocxRenderItem =
  | { kind: 'block'; block: DocxBlock }
  | { kind: 'table'; tableIndex: number; rows: DocxBlock[][][] }

/**
 * Groups consecutive `inTable` blocks sharing the same `tableIndex` into 2D table matrices
 * so structured Word editing/redline mode displays tables faithfully instead of flat lines.
 */
export function groupDocxBlocks(blocks: DocxBlock[]): DocxRenderItem[] {
  const items: DocxRenderItem[] = []
  let i = 0
  while (i < blocks.length) {
    const blk = blocks[i]
    if (!blk.inTable) {
      items.push({ kind: 'block', block: blk })
      i++
      continue
    }
    const tblIdx = blk.tableIndex ?? 0
    const rowMap = new Map<number, Map<number, DocxBlock[]>>()
    let maxRow = 0
    let maxCol = 0
    while (i < blocks.length && blocks[i].inTable && (blocks[i].tableIndex ?? 0) === tblIdx) {
      const cur = blocks[i]
      const r = cur.rowIndex ?? 0
      const c = cur.colIndex ?? 0
      if (r > maxRow) maxRow = r
      if (c > maxCol) maxCol = c
      let cols = rowMap.get(r)
      if (!cols) {
        cols = new Map<number, DocxBlock[]>()
        rowMap.set(r, cols)
      }
      const list = cols.get(c) || []
      list.push(cur)
      cols.set(c, list)
      i++
    }
    const rows: DocxBlock[][][] = []
    for (let r = 0; r <= maxRow; r++) {
      const cols = rowMap.get(r)
      const rowCells: DocxBlock[][] = []
      for (let c = 0; c <= maxCol; c++) {
        rowCells.push(cols?.get(c) || [])
      }
      rows.push(rowCells)
    }
    items.push({ kind: 'table', tableIndex: tblIdx, rows })
  }
  return items
}
