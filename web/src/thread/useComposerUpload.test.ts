// @vitest-environment jsdom
import { effectScope, ref } from 'vue'
import { expect, it, vi } from 'vitest'
import {
  buildComposerUploadFilename,
  isPreviewableImagePath,
  parseUserUploadedMessage,
  PartialUploadError,
} from '@/kernel/upload'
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

it('assigns random filenames to uploaded & pasted images and sends unique=1', async () => {
  const scope = effectScope()
  const post = vi.mocked(apiPostForm).mockReset()
  post.mockImplementation(async (_url, form) => {
    const sent = form.getAll('files') as File[]
    return {
      uploaded: sent.map((f) => ({ name: f.name, path: `uploads/${f.name}`, size: f.size })),
    }
  })

  const upload = scope.run(() => useComposerUpload({
    getWorkspaceId: () => 'ws-1',
    onError: vi.fn(),
  }))!

  const shotA = new File(['aaa'], 'image.png', { type: 'image/png' })
  const shotB = new File(['bbb'], 'image.png', { type: 'image/png' })
  await upload.handleUploadFiles([shotA, shotB])

  expect(post).toHaveBeenCalledTimes(1)
  expect(post.mock.calls[0][0]).toContain('unique=1')
  const form1 = post.mock.calls[0][1] as FormData
  expect(form1.get('unique')).toBe('1')
  const sent1 = form1.getAll('files') as File[]
  expect(sent1).toHaveLength(2)
  expect(sent1[0].name).toMatch(/^img-[0-9a-f]{8}\.png$/)
  expect(sent1[1].name).toMatch(/^img-[0-9a-f]{8}\.png$/)
  expect(sent1[0].name).not.toBe(sent1[1].name)

  // Clipboard paste via DataTransfer.items fallback (when clipboardData.files is empty)
  const itemImg = new File(['ccc'], '', { type: 'image/webp' })
  const pasteEv = {
    clipboardData: {
      files: [],
      items: [{ kind: 'file', getAsFile: () => itemImg }],
    },
    preventDefault: vi.fn(),
  } as unknown as ClipboardEvent
  upload.onPaste(pasteEv)
  expect(pasteEv.preventDefault).toHaveBeenCalledTimes(1)
  await vi.waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  const sent2 = (post.mock.calls[1][1] as FormData).getAll('files') as File[]
  expect(sent2[0].name).toMatch(/^img-[0-9a-f]{8}\.webp$/)
  expect(upload.uploadedFiles.value).toHaveLength(3)
  scope.stop()
})

it('parses upload blocks from user messages and builds safe image filenames', () => {
  expect(buildComposerUploadFilename({ name: 'report.pdf', type: 'application/pdf' }, () => 'a1b2c3d4')).toBe('report.pdf')
  expect(buildComposerUploadFilename({ name: 'image.png', type: 'image/png' }, () => 'a1b2c3d4')).toBe('img-a1b2c3d4.png')
  expect(buildComposerUploadFilename({ name: 'PHOTO.JPG', type: '' }, () => 'deadbeef')).toBe('img-deadbeef.jpg')
  expect(buildComposerUploadFilename({ name: '', type: 'image/jpeg; charset=binary' }, () => '00112233')).toBe('img-00112233.jpg')

  expect(isPreviewableImagePath('uploads/img-a1b2c3d4.png')).toBe(true)
  expect(isPreviewableImagePath('uploads/icon.svg')).toBe(false)
  expect(isPreviewableImagePath('uploads/spec.pdf')).toBe(false)

  expect(parseUserUploadedMessage('[已上传文件]\n- `uploads/img-a1b2c3d4.png`\n- `uploads/spec.pdf`\n\n帮我看看')).toEqual({
    attachments: [
      { path: 'uploads/img-a1b2c3d4.png', name: 'img-a1b2c3d4.png', isImage: true },
      { path: 'uploads/spec.pdf', name: 'spec.pdf', isImage: false },
    ],
    body: '帮我看看',
  })

  expect(parseUserUploadedMessage('/review\n\n请查看我刚上传的文件：\n- `uploads/img-12345678.webp`')).toEqual({
    attachments: [
      { path: 'uploads/img-12345678.webp', name: 'img-12345678.webp', isImage: true },
    ],
    body: '/review',
  })

  // Header without valid bullets or unsafe traversal paths stays plain text
  expect(parseUserUploadedMessage('[已上传文件]\n没有列表项')).toEqual({
    attachments: [],
    body: '[已上传文件]\n没有列表项',
  })
  expect(parseUserUploadedMessage('[Uploaded files]\n- `../etc/passwd`\n- `javascript:alert(1)`\n\nhi')).toEqual({
    attachments: [],
    body: '[Uploaded files]\n- `../etc/passwd`\n- `javascript:alert(1)`\n\nhi',
  })
})
