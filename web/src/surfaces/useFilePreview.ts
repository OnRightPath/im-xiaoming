import { computed, shallowReactive, shallowRef, toRefs, watch } from 'vue'
import { apiGet } from '@/kernel/protocol'
import { highlightCodeToLinesAsync } from '@/utils/codeHighlight'
import type { DocxBlock } from '@/utils/fileRenderers'

interface ArchiveEntry {
  name: string
  size: number
  isDir: boolean
  modTime?: string
}

export interface ArchiveListing {
  format: string
  total: number
  truncated?: boolean
  entries: ArchiveEntry[]
}

interface FileResponse {
  path?: string
  kind: 'text' | 'dir' | 'spreadsheet' | 'docx' | 'archive' | 'office' | 'image' | 'pdf' | 'audio' | 'video' | 'binary'
  version?: string
  size?: number
  format?: string
  rawUrl?: string
  previewUrl?: string
  content?: string
  readOnly?: boolean
  archive?: ArchiveListing
  document?: { version: string; blocks: DocxBlock[]; revisions?: { count: number } }
}

export interface QueryFileScope {
  ownerUserId?: number
  threadId?: string
}

export function queryFile(workspaceId: string, path: string, signal?: AbortSignal, scope?: QueryFileScope) {
  const params = new URLSearchParams({ workspaceId, path })
  if (scope?.ownerUserId) params.set('ownerUserId', String(scope.ownerUserId))
  if (scope?.threadId) params.set('threadId', scope.threadId)
  return apiGet<FileResponse>(
    `/api/query/file?${params.toString()}`,
    signal ? { signal } : undefined,
  )
}

function previewFields(file: FileResponse) {
  const kind = file.kind || 'text'
  const content = kind === 'text' || kind === 'spreadsheet' ? file.content : undefined
  return {
    kind,
    fileSize: Number(file.size || 0),
    fileFormat: file.format || '',
    rawUrl: file.rawUrl || '',
    previewUrl: file.previewUrl || '',
    hasInlineContent: typeof content === 'string',
    content: typeof content === 'string' ? content : '',
    baseVersion: file.version,
    serverReadOnly: Boolean(file.readOnly),
    docxDoc: file.document ?? null,
    archiveListing: file.archive ?? null,
  }
}

export function useFilePreview(path: () => string) {
  const file = shallowReactive(previewFields({ kind: 'text' }))
  const isTextSpreadsheet = computed(() =>
    file.kind === 'spreadsheet' && file.hasInlineContent && /\.(csv|tsv)$/i.test(path()),
  )
  return {
    ...toRefs(file),
    isTextSpreadsheet,
    isWebArtifact: computed(() => /\.(html|htm|svg)$/i.test(path())),
    isReadOnlyExternal: computed(() => path().startsWith('/')),
    showFile(response: FileResponse) {
      Object.assign(file, previewFields(response))
    },
  }
}

export function chunkLines<T>(lines: T[]) {
  const chunks: { start: number; items: T[] }[] = []
  const size = 50
  for (let start = 0; start < lines.length; start += size) {
    chunks.push({ start, items: lines.slice(start, start + size) })
  }
  return chunks
}

export function useCodeLines(content: () => string, path: () => string, skip: () => boolean) {
  const lines = computed(() => content().split('\n'))
  const lineChunks = computed(() => chunkLines(lines.value))
  const highlightedLines = shallowRef<string[] | null>(null)
  watch([content, path, skip], ([source, filePath, hidden], _, onCleanup) => {
    highlightedLines.value = null
    if (hidden || !source) return
    let current = true
    onCleanup(() => { current = false })
    void highlightCodeToLinesAsync(source, filePath).then(result => {
      if (current) highlightedLines.value = result
    })
  }, { immediate: true })
  return { lines, lineChunks, highlightedLines }
}
