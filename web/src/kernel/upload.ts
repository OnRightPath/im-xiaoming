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

export function uploadError(status: number, data: any): Error {
  const message = data?.error || `HTTP ${status}`
  if (data?.partial === true && Array.isArray(data.uploaded)) {
    const files: UploadedFile[] = data.uploaded.filter((f: UploadedFile) =>
      f && typeof f.name === 'string' && typeof f.path === 'string' && f.path && Number.isFinite(f.size))
    if (files.length) {
      return new PartialUploadError(message, files, data.journalFailed === true || files.some(f => f.journalFailed))
    }
  }
  return new Error(message)
}
