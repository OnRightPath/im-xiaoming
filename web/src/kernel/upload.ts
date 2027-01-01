import { t as tr } from '@/i18n'

export interface UploadedFile {
  name: string
  path: string
  size: number
  journalFailed?: boolean
}

export interface ParsedUploadAttachment {
  path: string
  name: string
  isImage: boolean
}

export interface ParsedUserMessage {
  attachments: ParsedUploadAttachment[]
  body: string
}

// Raster formats served inline by /api/query/file/raw (mirrors backend isImageExt).
const PREVIEWABLE_IMAGE_EXTS = new Set([
  '.png',
  '.jpg',
  '.jpeg',
  '.gif',
  '.webp',
  '.bmp',
  '.ico',
  '.avif',
])

const UPLOAD_IMAGE_EXTS = new Set([
  ...PREVIEWABLE_IMAGE_EXTS,
  '.svg',
  '.heic',
  '.heif',
  '.tif',
  '.tiff',
])

const MIME_TO_IMAGE_EXT: Record<string, string> = {
  'image/png': '.png',
  'image/jpeg': '.jpg',
  'image/jpg': '.jpg',
  'image/webp': '.webp',
  'image/gif': '.gif',
  'image/avif': '.avif',
  'image/bmp': '.bmp',
  'image/x-icon': '.ico',
  'image/vnd.microsoft.icon': '.ico',
  'image/svg+xml': '.svg',
  'image/heic': '.heic',
  'image/heif': '.heif',
  'image/tiff': '.tiff',
}

const UPLOAD_HEADERS = new Set([
  '[已上传文件]',
  '请查看我刚上传的文件',
  '[uploaded files]',
  'please review the files i just uploaded',
  'please check the files i just uploaded',
])

function extractLowerExt(filePath: string): string {
  const leaf = filePath.replace(/\\/g, '/').split('/').pop() || ''
  const dot = leaf.lastIndexOf('.')
  if (dot <= 0) return ''
  return leaf.slice(dot).toLowerCase()
}

export function isPreviewableImagePath(filePath: string): boolean {
  return PREVIEWABLE_IMAGE_EXTS.has(extractLowerExt(filePath))
}

export function isImageUploadFile(file: Pick<File, 'name' | 'type'>): boolean {
  const ext = extractLowerExt(file.name || '')
  if (UPLOAD_IMAGE_EXTS.has(ext)) return true
  const mime = (file.type || '').split(';')[0].trim().toLowerCase()
  return mime.startsWith('image/')
}

export function randomHex(byteLen = 4): string {
  const bytes = new Uint8Array(byteLen)
  if (typeof globalThis.crypto?.getRandomValues === 'function') {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < byteLen; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

export function buildComposerUploadFilename(
  file: Pick<File, 'name' | 'type'>,
  makeRandomHex: (byteLen?: number) => string = randomHex,
): string {
  if (!isImageUploadFile(file)) return file.name
  const ext = extractLowerExt(file.name || '')
  const mime = (file.type || '').split(';')[0].trim().toLowerCase()
  const resolvedExt = UPLOAD_IMAGE_EXTS.has(ext) ? ext : (MIME_TO_IMAGE_EXT[mime] || '.png')
  return `img-${makeRandomHex(4)}${resolvedExt}`
}

function isUploadHeaderLine(line: string): boolean {
  const normalized = line.trim().replace(/[:：]+$/, '').toLowerCase()
  return UPLOAD_HEADERS.has(normalized)
}

function parseAttachmentBulletPath(line: string): string | null {
  const trimmed = line.trim()
  if (!trimmed.startsWith('- ') && !trimmed.startsWith('* ')) return null
  const inner = trimmed.slice(2).trim().replace(/^[`"' ]+|[`"' ]+$/g, '')
  if (!inner || inner.includes('\0')) return null
  const normalized = inner.replace(/\\/g, '/').replace(/^\.\//, '')
  if (!normalized || normalized.startsWith('/')) return null
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(normalized)) return null
  const parts = normalized.split('/').filter(Boolean)
  if (!parts.length || parts.some((seg) => seg === '..')) return null
  return parts.join('/')
}

export function parseUserUploadedMessage(raw: string): ParsedUserMessage {
  if (!raw) return { attachments: [], body: '' }
  const lines = raw.replace(/\r\n/g, '\n').split('\n')
  const attachments: ParsedUploadAttachment[] = []
  const seen = new Set<string>()
  const kept: string[] = []

  let i = 0
  while (i < lines.length) {
    if (isUploadHeaderLine(lines[i])) {
      let j = i + 1
      const blockPaths: string[] = []
      while (j < lines.length) {
        const parsed = parseAttachmentBulletPath(lines[j])
        if (!parsed) break
        blockPaths.push(parsed)
        j++
      }
      if (blockPaths.length > 0) {
        for (const p of blockPaths) {
          if (seen.has(p)) continue
          seen.add(p)
          const name = p.split('/').pop() || p
          attachments.push({
            path: p,
            name,
            isImage: isPreviewableImagePath(p),
          })
        }
        // Skip blank separator lines immediately following the upload block.
        while (j < lines.length && lines[j].trim() === '') j++
        i = j
        continue
      }
    }
    kept.push(lines[i])
    i++
  }

  if (attachments.length === 0) {
    return { attachments: [], body: raw }
  }
  while (kept.length > 0 && kept[kept.length - 1].trim() === '') kept.pop()
  while (kept.length > 0 && kept[0].trim() === '') kept.shift()
  return {
    attachments,
    body: kept.join('\n'),
  }
}

// A non-2xx response may still contain a committed prefix of a multipart upload.
export class PartialUploadError extends Error {
  constructor(message: string, readonly uploaded: UploadedFile[], readonly journalFailed: boolean) {
    super(message)
  }

  describe(total: number) {
    const reason = this.journalFailed
      ? tr("事件日志写入失败，请刷新核对工作区状态")
      : this.message
    return tr("已保存 {0}/{1} 个文件。{2}", [this.uploaded.length, total, reason])
  }
}

function isUploadedFile(value: unknown): value is UploadedFile {
  if (!value || typeof value !== 'object') return false
  const f = value as Record<string, unknown>
  return (
    typeof f.name === 'string' &&
    typeof f.path === 'string' &&
    Boolean(f.path) &&
    typeof f.size === 'number' &&
    Number.isFinite(f.size)
  )
}

export function uploadError(status: number, data: unknown): Error {
  const rec = data && typeof data === 'object' ? (data as Record<string, unknown>) : null
  const message =
    rec && typeof rec.error === 'string' && rec.error ? rec.error : `HTTP ${status}`
  if (rec?.partial === true && Array.isArray(rec.uploaded)) {
    const files: UploadedFile[] = rec.uploaded.filter(isUploadedFile)
    if (files.length) {
      return new PartialUploadError(
        message,
        files,
        rec.journalFailed === true || files.some((f) => f.journalFailed),
      )
    }
  }
  return new Error(message)
}
