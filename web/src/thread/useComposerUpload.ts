import { t as tr } from '@/i18n'
import { onScopeDispose, ref, watch } from 'vue'
import { apiPostForm, isAbortError, type UploadProgress } from '@/kernel/protocol'
import { PartialUploadError, type UploadedFile } from '@/kernel/upload'
export { formatFileBytes as formatFileSize } from '@/utils/formatters'

export type UploadedFileChip = UploadedFile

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
    uploading.value = true
    const totalBytesHint = files.reduce((sum, f) => sum + (f.size || 0), 0)
    uploadingMeta.value = { count: files.length, firstName: files[0]?.name || '' }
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
      for (const f of files) {
        form.append('files', f, f.name)
      }
      const q = new URLSearchParams({ workspaceId: wsId, dir: 'uploads' })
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
    const files = e.clipboardData?.files
    if (files && files.length > 0) {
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
