// @vitest-environment jsdom
import { effectScope, ref } from 'vue'
import { expect, it, vi } from 'vitest'
import { PartialUploadError } from '@/kernel/upload'
import { apiPostForm } from '@/kernel/protocol'
import { useComposerUpload } from './useComposerUpload'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  apiPostForm: vi.fn(),
}))

it('discards aborted uploads, late progress and completed chips across workspace switches', async () => {
  const scope = effectScope()
  const workspace = ref('a')
  const upload = scope.run(() => useComposerUpload({ getWorkspaceId: () => workspace.value, onError: vi.fn() }))!
  const file = new File(['a'], 'note.txt')
  const result = { uploaded: [{ name: file.name, path: 'uploads/note.txt', size: file.size }] }
  let finish!: (res: unknown) => void
  const post = vi.mocked(apiPostForm)
  post.mockResolvedValueOnce(result).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    .mockResolvedValueOnce(result)
  await upload.handleUploadFiles([file])
  expect(upload.uploadedFiles.value).toHaveLength(1)
  const pending = upload.handleUploadFiles([file])
  const previous = post.mock.calls[1][2]!
  workspace.value = 'b'
  expect(previous.signal?.aborted).toBe(true)
  expect(upload.uploadedFiles.value).toHaveLength(0)
  const next = upload.handleUploadFiles([file])
  previous.onProgress?.({ loaded: 1, total: 1, percent: 100, speedBps: 1, phase: 'processing' })
  expect(upload.uploadProgress.value?.percent).toBe(0)
  finish({ uploaded: [{ path: 'old' }] })
  await Promise.all([pending, next])
  expect(upload.uploadedFiles.value).toEqual(result.uploaded)
  scope.stop()
})

it('keeps committed attachments after a name conflict and replaces outdated metadata', async () => {
  const scope = effectScope()
  const onError = vi.fn()
  const upload = scope.run(() => useComposerUpload({ getWorkspaceId: () => 'a', onError }))!
  const saved = { name: 'a.txt', path: 'uploads/a.txt', size: 5 }
  upload.uploadedFiles.value = [{ ...saved, size: 1 }]
  vi.mocked(apiPostForm).mockRejectedValueOnce(new PartialUploadError('重名', [saved], false))
  await upload.handleUploadFiles([new File(['first'], 'a.txt'), new File(['other'], 'a.txt')])
  expect(upload.uploadedFiles.value).toEqual([saved])
  expect(onError).toHaveBeenCalledWith('已保存 1/2 个文件。重名')
  scope.stop()
})

it('forwards ownerUserId in query & FormData for shared workspaces and blocks uploads when canUpload is false', async () => {
  const scope = effectScope()
  const owner = ref<number | undefined>(7)
  const allowed = ref(true)
  const post = vi.mocked(apiPostForm).mockReset()
  post.mockResolvedValueOnce({ uploaded: [{ name: 'doc.txt', path: 'uploads/doc.txt', size: 3 }] })

  const upload = scope.run(() => useComposerUpload({
    getWorkspaceId: () => 'ws-shared',
    getOwnerUserId: () => owner.value,
    canUpload: () => allowed.value,
    onError: vi.fn(),
  }))!

  await upload.handleUploadFiles([new File(['abc'], 'doc.txt')])
  expect(post).toHaveBeenCalledTimes(1)
  expect(post.mock.calls[0][0]).toContain('workspaceId=ws-shared')
  expect(post.mock.calls[0][0]).toContain('ownerUserId=7')
  const sentForm = post.mock.calls[0][1] as FormData
  expect(sentForm.get('ownerUserId')).toBe('7')

  // Switching to read-only / thread-only blocks upload & paste
  allowed.value = false
  await upload.handleUploadFiles([new File(['xyz'], 'blocked.txt')])
  const pasteEv = {
    clipboardData: { files: [new File(['xyz'], 'pasted.txt')] },
    preventDefault: vi.fn(),
  } as unknown as ClipboardEvent
  upload.onPaste(pasteEv)
  expect(pasteEv.preventDefault).not.toHaveBeenCalled()
  expect(post).toHaveBeenCalledTimes(1)
  scope.stop()
})
