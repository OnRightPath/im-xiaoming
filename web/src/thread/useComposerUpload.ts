import { t as tr } from '@/i18n'
import { onScopeDispose, ref, watch } from 'vue'
import { apiPostForm, isAbortError, type UploadProgress } from '@/kernel/protocol'
import {
  buildComposerUploadFilename,
  isImageUploadFile,
  PartialUploadError,
  type UploadedFile,
} from '@/kernel/upload'
export { formatFileBytes as formatFileSize } from '@/utils/formatters'

export type UploadedFileChip = UploadedFile

function extractClipboardFiles(data: DataTransfer | null | undefined): File[] {
  if (!data) return []
  if (data.files && data.files.length > 0) return Array.from(data.files)
  if (!data.items) return []
  const files: File[] = []
  for (const item of Array.from(data.items)) {
    if (item.kind === 'file') {
      const f = item.getAsFile()
      if (f) files.push(f)
    }
  }
  return files
}

export function useComposerUpload(opts: {
  managed?: boolean
  getWorkspaceId: () => string | undefined
  getOwnerUserId?: () => number | undefined
  canUpload?: () => boolean
  onError: (msg: string) => void
  beforeOpenPicker?: () => void
}) {
  const uploading = ref(false)
  const uploadProgress = ref<UploadProgress | null>(null)
  const uploadingMeta = ref<{ count: number; firstName: string }>({ count: 0, firstName: '' })
  const uploadedFiles = ref<UploadedFileChip[]>([])
  const uploadInputEl = ref<HTMLInputElement | null>(null)
  let uploadAbortCtrl: AbortController | null = null

  function resetUpload() {
    cancelUpload()
    uploadAbortCtrl = null
    uploadedFiles.value = []
    uploading.value = false
    uploadProgress.value = null
    if (uploadInputEl.value) uploadInputEl.value.value = ''
  }

  if (!opts.managed) {
    watch(() => [opts.getWorkspaceId(), opts.getOwnerUserId?.()] as const, resetUpload, { flush: 'sync' })
  }
  onScopeDispose(resetUpload)

  function triggerUploadPicker() {
    if (uploading.value || (opts.canUpload && !opts.canUpload())) return
    opts.beforeOpenPicker?.()
    uploadInputEl.value?.click()
  }

  function cancelUpload() {
    uploadAbortCtrl?.abort()
  }

  function mergeFiles(files: UploadedFile[]) {
    for (const item of files) {
      const index = uploadedFiles.value.findIndex(f => f.path === item.path)
      if (index === -1) uploadedFiles.value.push(item)
      else uploadedFiles.value[index] = item
    }
  }

  async function handleUploadFiles(fileList: FileList | File[] | null) {
    if (opts.canUpload && !opts.canUpload()) return
    const wsId = opts.getWorkspaceId()
    const files = fileList ? Array.from(fileList) : []
    if (!wsId || !files.length || uploading.value) return

    const ownerUserId = opts.getOwnerUserId?.()
    const usedNames = new Set(uploadedFiles.value.map((f) => f.name.toLowerCase()))
    const uploadEntries = files.map((file) => {
      let uploadName = buildComposerUploadFilename(file)
      if (isImageUploadFile(file)) {
        for (let attempt = 0; attempt < 8 && usedNames.has(uploadName.toLowerCase()); attempt++) {
          uploadName = buildComposerUploadFilename(file)
        }
      }
      usedNames.add(uploadName.toLowerCase())
      return { file, uploadName }
    })

    uploading.value = true
    const totalBytesHint = files.reduce((sum, f) => sum + (f.size || 0), 0)
    uploadingMeta.value = { count: files.length, firstName: uploadEntries[0]?.uploadName || files[0]?.name || '' }
    uploadProgress.value = {
      loaded: 0,
      total: totalBytesHint,
      percent: 0,
      speedBps: 0,
      phase: 'uploading',
    }
    const ctrl = new AbortController()
    uploadAbortCtrl = ctrl
    try {
      const form = new FormData()
      form.append('workspaceId', wsId)
      if (ownerUserId) form.append('ownerUserId', String(ownerUserId))
      form.append('dir', 'uploads')
      form.append('unique', '1')
      for (const entry of uploadEntries) {
        form.append('files', entry.file, entry.uploadName)
      }
      const q = new URLSearchParams({ workspaceId: wsId, dir: 'uploads', unique: '1' })
      if (ownerUserId) q.set('ownerUserId', String(ownerUserId))
      const res = await apiPostForm<{ uploaded?: UploadedFileChip[] }>(
        `/api/workspace/upload?${q.toString()}`,
        form,
        {
          totalBytesHint,
          signal: ctrl.signal,
          onProgress: (p) => {
            if (uploadAbortCtrl === ctrl) uploadProgress.value = p
          },
        },
      )
      if (uploadAbortCtrl !== ctrl || ctrl.signal.aborted) return
      mergeFiles(res.uploaded || [])
    } catch (e: unknown) {
      if (uploadAbortCtrl === ctrl && !ctrl.signal.aborted && !isAbortError(e)) {
        if (e instanceof PartialUploadError) {
          mergeFiles(e.uploaded)
          opts.onError(e.describe(files.length))
          return
        }
        const msg = e instanceof Error ? e.message : ''
        opts.onError(tr("上传文件失败：{0}", [msg || tr("请稍后重试")]))
      }
    } finally {
      if (uploadAbortCtrl === ctrl) {
        uploading.value = false
        uploadProgress.value = null
        uploadAbortCtrl = null
        if (uploadInputEl.value) uploadInputEl.value.value = ''
      }
    }
  }

  function onUploadInputChange(e: Event) {
    const input = e.target as HTMLInputElement | null
    void handleUploadFiles(input?.files || null)
  }

  function onPaste(e: ClipboardEvent) {
    if (opts.canUpload && !opts.canUpload()) return
    const files = extractClipboardFiles(e.clipboardData)
    if (files.length > 0) {
      e.preventDefault()
      void handleUploadFiles(files)
    }
  }

  function removeUploadedFile(path: string) {
    uploadedFiles.value = uploadedFiles.value.filter((f) => f.path !== path)
  }

  return {
    resetUpload,
    uploading,
    uploadProgress,
    uploadingMeta,
    uploadedFiles,
    uploadInputEl,
    triggerUploadPicker,
    cancelUpload,
    handleUploadFiles,
    onUploadInputChange,
    onPaste,
    removeUploadedFile,
  }
}
