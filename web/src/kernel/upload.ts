import { t as tr } from '@/i18n'

export interface UploadedFile {
  name: string
  path: string
  size: number
  journalFailed?: boolean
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
