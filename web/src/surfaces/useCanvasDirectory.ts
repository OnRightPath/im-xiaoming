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
  const dirLoading = ref(false)
  const failedDir = ref<string | null>(null)
  const entries = ref<FileNode[]>([])
  const dirOpen = ref(!studio.activeFilePath)
  const dirReadOnly = ref(false)
  const dragOver = ref(false)
  const uploadInputEl = ref<HTMLInputElement | null>(null)
  const uploading = ref(false)
  const uploadWarning = ref('')
  const uploadProgress = ref<UploadProgress | null>(null)
  const uploadingMeta = ref({ count: 0, firstName: '' })
  let uploadAbortCtrl: AbortController | null = null
  let loadDirAbortCtrl: AbortController | null = null
  let loadDirSeq = 0

  function currentOwnerUserId(): number | undefined {
    return studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId
  }

  async function loadDir(dir = currentDir.value) {
    const wsId = studio.activeWorkspace?.id
    const ownerUserId = currentOwnerUserId()
    loadDirAbortCtrl?.abort()
    const reqSeq = ++loadDirSeq
    failedDir.value = null
    dirLoading.value = false
    if (!wsId || studio.activeWorkspace?.threadOnlyShare) {
      loadDirAbortCtrl = null
      currentDir.value = ''
      entries.value = []
      dirReadOnly.value = Boolean(studio.activeWorkspace?.threadOnlyShare)
      return
    }
    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
    dirLoading.value = true
    loadDirAbortCtrl = ctrl
    try {
      const params = new URLSearchParams({ workspaceId: wsId, path: dir })
      if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
      const res = await apiGet<{ entries: FileNode[]; readOnly?: boolean }>(
        `/api/query/files?${params.toString()}`,
        ctrl ? { signal: ctrl.signal } : undefined,
      )
      if (reqSeq !== loadDirSeq || studio.activeWorkspace?.id !== wsId || currentOwnerUserId() !== ownerUserId) return
      currentDir.value = dir
      entries.value = res.entries || []
      dirReadOnly.value = Boolean(res.readOnly)
    } catch (e: unknown) {
      if (isAbortError(e) || reqSeq !== loadDirSeq) return
      failedDir.value = dir
      throw e
    } finally {
      if (reqSeq === loadDirSeq) dirLoading.value = false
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
    const ownerUserId = currentOwnerUserId()
    const files = fileList ? Array.from(fileList) : []
    if (!wsId || !files.length || uploading.value || studio.isActiveCanvasReadOnly || dirReadOnly.value) return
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
      if (ownerUserId) form.append('ownerUserId', String(ownerUserId))
      if (currentDir.value) form.append('dir', currentDir.value)
      for (const f of files) form.append('files', f, f.name)
      const q = new URLSearchParams({ workspaceId: wsId })
      if (ownerUserId) q.set('ownerUserId', String(ownerUserId))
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
    if (ctrl.signal.aborted || studio.activeWorkspace?.id !== wsId || currentOwnerUserId() !== ownerUserId) return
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
    failedDir.value = null
    dirLoading.value = false
    uploadAbortCtrl?.abort()
    uploadAbortCtrl = null
    if (uploadInputEl.value) uploadInputEl.value.value = ''
    uploading.value = false
    uploadProgress.value = null
    uploadWarning.value = ''
    currentDir.value = ''
    entries.value = []
    dirOpen.value = true
    dirReadOnly.value = false
    dragOver.value = false
  }

  watch([() => studio.activeWorkspace?.id, currentOwnerUserId, () => studio.sessionEpoch], () => {
    resetDirectory()
    if (stage.activeSpoke === 'canvas') void loadDir('').catch(() => {})
  }, { flush: 'sync' })

  onMounted(() => {
    if (!loadDirSeq) void loadDir('').catch(() => {})
  })
  onBeforeUnmount(resetDirectory)

  return {
    currentDir, dirLoading, failedDir, entries, dirOpen, dirReadOnly, loadDir, goUp, dragOver, uploadInputEl, uploading, uploadWarning,
    uploadProgress, uploadingMeta, uploadFiles, cancelUpload: () => uploadAbortCtrl?.abort(),
  }
}
