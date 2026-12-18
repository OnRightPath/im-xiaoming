import { describe, expect, it } from 'vitest'
import {
  colIndexToLabel,
  detectHighlightLang,
  fileDownloadUrl,
  formatFileBytes,
  groupDocxBlocks,
  parseDelimitedTable,
  type DocxBlock,
} from './fileRenderers'
import { highlightCodeToLinesAsync } from './codeHighlight'

describe('fileRenderers utilities', () => {
  it('parses RFC 4180 CSV with quotes, escaped quotes, embedded newlines, and BOM', () => {
    const csv = '\uFEFFName,Note,Score\r\n"Zhang, San","Line 1\n""Quoted""",99\r\nLi Si,Simple,88\r\n'
    const rows = parseDelimitedTable(csv, ',')
    expect(rows).toEqual([
      ['Name', 'Note', 'Score'],
      ['Zhang, San', 'Line 1\n"Quoted"', '99'],
      ['Li Si', 'Simple', '88'],
    ])
  })

  it('parses TSV delimited tables', () => {
    const rows = parseDelimitedTable('A\tB\n1\t2\n', '\t')
    expect(rows).toEqual([
      ['A', 'B'],
      ['1', '2'],
    ])
  })

  it('converts column indexes to spreadsheet labels', () => {
    expect(colIndexToLabel(0)).toBe('A')
    expect(colIndexToLabel(25)).toBe('Z')
    expect(colIndexToLabel(26)).toBe('AA')
    expect(colIndexToLabel(27)).toBe('AB')
  })

  it('formats byte sizes cleanly', () => {
    expect(formatFileBytes(0)).toBe('0 B')
    expect(formatFileBytes(512)).toBe('512 B')
    expect(formatFileBytes(2048)).toBe('2.0 KB')
    expect(formatFileBytes(2 * 1024 * 1024)).toBe('2.00 MB')
  })

  it('builds authenticated raw download URLs for workspace files', () => {
    expect(fileDownloadUrl('ws-1', 'archives/课程 1.zip')).toBe(
      '/api/query/file/raw?workspaceId=ws-1&path=archives%2F%E8%AF%BE%E7%A8%8B+1.zip&download=1',
    )
  })

  it('detects languages and highlights multi-line source code per line', async () => {
    expect(detectHighlightLang('src/main.ts')).toBe('typescript')
    expect(detectHighlightLang('Dockerfile')).toBe('dockerfile')
    expect(detectHighlightLang('unknown.xyz')).toBe('')

    const code = '/* multi\nline */\nconst x = 42'
    const lines = await highlightCodeToLinesAsync(code, 'demo.ts')
    expect(lines).not.toBeNull()
    expect(lines).toHaveLength(3)
    expect(lines?.[0]).toContain('hljs-comment')
    expect(lines?.[1]).toContain('hljs-comment')
    expect(lines?.[2]).toContain('hljs-keyword')
    expect(lines?.[2]).toContain('hljs-number')
  })

  it('groups consecutive Word table blocks into structured tables while preserving outer paragraphs', () => {
    const blocks: DocxBlock[] = [
      { id: 'p-0', index: 0, style: 'title', text: 'Report' },
      { id: 'p-1', index: 1, style: 'normal', inTable: true, tableIndex: 0, rowIndex: 0, colIndex: 0, text: 'R0C0' },
      { id: 'p-2', index: 2, style: 'normal', inTable: true, tableIndex: 0, rowIndex: 0, colIndex: 1, text: 'R0C1' },
      { id: 'p-3', index: 3, style: 'normal', inTable: true, tableIndex: 0, rowIndex: 1, colIndex: 0, text: 'R1C0' },
      { id: 'p-4', index: 4, style: 'normal', inTable: true, tableIndex: 0, rowIndex: 1, colIndex: 1, text: 'R1C1' },
      { id: 'p-5', index: 5, style: 'normal', text: 'Footer' },
    ]
    const grouped = groupDocxBlocks(blocks)
    expect(grouped).toHaveLength(3)
    expect(grouped[0].kind).toBe('block')
    expect(grouped[1].kind).toBe('table')
    if (grouped[1].kind === 'table') {
      expect(grouped[1].rows).toHaveLength(2)
      expect(grouped[1].rows[0][0][0].text).toBe('R0C0')
      expect(grouped[1].rows[1][1][0].text).toBe('R1C1')
    }
    expect(grouped[2].kind).toBe('block')
  })
})
