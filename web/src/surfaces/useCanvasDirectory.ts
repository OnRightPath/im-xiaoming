import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet, apiPostForm, isAbortError, type UploadProgress } from '@/kernel/protocol'
import type { FileNode } from '@/kernel/types'
import { PartialUploadError } from '@/kernel/upload'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'

export function useCanvasDirectory() {
  const studio = useStudioStore()
  const stage = useStageStore()
  const currentDir = ref('')
  const entries = ref<FileNode[]>([])
  const dirOpen = ref(!studio.activeFilePath)
  const dragOver = ref(false)
  const uploadInputEl = ref<HTMLInputElement | null>(null)
  const uploading = ref(false)
  const uploadWarning = ref('')
  const uploadProgress = ref<UploadProgress | null>(null)
  const uploadingMeta = ref({ count: 0, firstName: '' })
  let uploadAbortCtrl: AbortController | null = null
  let loadDirAbortCtrl: AbortController | null = null
  let loadDirSeq = 0

  async function loadDir(dir = currentDir.value) {
    const wsId = studio.activeWorkspace?.id
    loadDirAbortCtrl?.abort()
    const reqSeq = ++loadDirSeq
    if (!wsId) {
      loadDirAbortCtrl = null
      currentDir.value = ''
      entries.value = []
      return
    }
    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
    loadDirAbortCtrl = ctrl
    try {
      const res = await apiGet<{ entries: FileNode[] }>(
        `/api/query/files?workspaceId=${encodeURIComponent(wsId)}&path=${encodeURIComponent(dir)}`,
        ctrl ? { signal: ctrl.signal } : undefined,
      )
      if (reqSeq !== loadDirSeq || studio.activeWorkspace?.id !== wsId) return
      currentDir.value = dir
      entries.value = res.entries || []
    } catch (e: unknown) {
      if (isAbortError(e) || reqSeq !== loadDirSeq) return
      throw e
    } finally {
      if (loadDirAbortCtrl === ctrl) loadDirAbortCtrl = null
    }
  }

  function goUp() {
    const parts = currentDir.value.split('/').filter(Boolean)
    parts.pop()
    void loadDir(parts.join('/')).catch(() => {})
  }

  async function uploadFiles(fileList: FileList | File[] | null) {
    const wsId = studio.activeWorkspace?.id
    const files = fileList ? Array.from(fileList) : []
    if (!wsId || !files.length || uploading.value) return
    uploadWarning.value = ''
    uploading.value = true
    const totalBytesHint = files.reduce((s, f) => s + (f.size || 0), 0)
    uploadingMeta.value = { count: files.length, firstName: files[0]?.name || '' }
    uploadProgress.value = { loaded: 0, total: totalBytesHint, percent: 0, speedBps: 0, phase: 'uploading' }
    const ctrl = new AbortController()
    uploadAbortCtrl = ctrl
    try {
      const form = new FormData()
      form.append('workspaceId', wsId)
      if (currentDir.value) form.append('dir', currentDir.value)
      for (const f of files) form.append('files', f, f.name)
      const q = new URLSearchParams({ workspaceId: wsId })
      if (currentDir.value) q.set('dir', currentDir.value)
      await apiPostForm(`/api/workspace/upload?${q.toString()}`, form, {
        totalBytesHint,
        signal: ctrl.signal,
        onProgress: (p) => { if (uploadAbortCtrl === ctrl) uploadProgress.value = p },
      })
    } catch (e) {
      if (uploadAbortCtrl !== ctrl || ctrl.signal.aborted || isAbortError(e)) return
      if (!(e instanceof PartialUploadError)) {
        uploadWarning.value = tr("上传失败：{0}", [e instanceof Error ? e.message : tr("请重试")])
        return
      }
      uploadWarning.value = e.describe(files.length)
    } finally {
      if (uploadAbortCtrl === ctrl) {
        uploading.value = false
        uploadProgress.value = null
        uploadAbortCtrl = null
        if (uploadInputEl.value) uploadInputEl.value.value = ''
      }
    }
    if (ctrl.signal.aborted || studio.activeWorkspace?.id !== wsId) return
    // Committed files need a refresh even when the journal could not notify us.
    try {
      await loadDir(currentDir.value)
    } catch {
      if (!uploadWarning.value) uploadWarning.value = tr("文件已保存，目录刷新失败")
    }
  }

  function resetDirectory() {
    loadDirAbortCtrl?.abort()
    loadDirSeq++
    uploadAbortCtrl?.abort()
    uploadAbortCtrl = null
    if (uploadInputEl.value) uploadInputEl.value.value = ''
    uploading.value = false
    uploadProgress.value = null
    uploadWarning.value = ''
    currentDir.value = ''
    entries.value = []
    dirOpen.value = true
    dragOver.value = false
  }

  watch([() => studio.activeWorkspace?.id, () => studio.sessionEpoch], () => {
    resetDirectory()
    if (stage.activeSpoke === 'canvas') void loadDir('').catch(() => {})
  }, { flush: 'sync' })

  onMounted(() => {
    if (!loadDirSeq) void loadDir('').catch(() => {})
  })
  onBeforeUnmount(resetDirectory)

  return {
    currentDir, entries, dirOpen, loadDir, goUp, dragOver, uploadInputEl, uploading, uploadWarning,
    uploadProgress, uploadingMeta, uploadFiles, cancelUpload: () => uploadAbortCtrl?.abort(),
  }
}
