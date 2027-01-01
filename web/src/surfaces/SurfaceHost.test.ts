// @vitest-environment jsdom
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, nextTick } from 'vue'
import { apiPostForm } from '@/kernel/protocol'
import { PartialUploadError } from '@/kernel/upload'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { deleteDirectTextTarget } from './directDelete'
import SurfaceHost from './SurfaceHost.vue'
import DocSurface from './DocSurface.vue'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: unknown[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  apiPostForm: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: unknown[]) => dispatchCommandMock(...args),
  isAbortError: (err: unknown) => Boolean(err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError'),
  SeqEventStream: vi.fn().mockImplementation(() => ({ connect: vi.fn(), disconnect: vi.fn() })),
}))

const SpreadsheetStub = defineComponent({
  name: 'SpreadsheetSurface',
  props: {
    filePath: String,
    allowSourceToggle: Boolean,
    content: String,
  },
  emits: ['toggleSource'],
  template: '<div class="spreadsheet-stub" :data-allow-source="String(allowSourceToggle)" />',
})

const DocStub = defineComponent({
  name: 'DocSurface',
  props: {
    filePath: String,
    content: String,
    readOnly: Boolean,
  },
  emits: ['pick', 'directEdit', 'dirty', 'focusAnchor', 'openFileRef', 'toggleDiff'],
  template: '<div class="doc-stub" :data-content="content" :data-readonly="String(Boolean(readOnly))" />',
})

const SymbolBarStub = defineComponent({
  name: 'SymbolActionBar',
  props: { pick: Object, readOnly: Boolean },
  emits: ['directDelete', 'commit', 'sendWhiteboard', 'saveScratch', 'close'],
  template: '<button class="direct-del-trigger" :data-readonly="String(Boolean(readOnly))" @click="$emit(\'directDelete\')">del</button>',
})

const ShareSummaryStub = defineComponent({
  name: 'ShareSummaryCard',
  props: {
    targetType: String,
    targetId: String,
    ownerUserId: Number,
    summary: Object,
    isOwner: Boolean,
    ownerName: String,
  },
  template: '<div class="share-summary-stub" :data-target-type="targetType" :data-target-id="targetId" :data-owner-id="ownerUserId ?? \'\'" :data-owner-name="ownerName || \'\'" />',
})

describe('deleteDirectTextTarget', () => {
  it('refuses overlapping duplicates with and without a line number', () => {
    expect(deleteDirectTextTarget('aaa', { quote: 'aa' })).toBeNull()
    expect(deleteDirectTextTarget('aaa', { quote: 'aa', line: 1 })).toBeNull()
  })

  it('deletes only the targeted 1-based line even when an earlier line contains the same quote', () => {
    const content = 'const x = 1 // return\nfunction f() {\n  return\n}\n'
    expect(deleteDirectTextTarget(content, { quote: 'return', line: 3 })).toBe(
      'const x = 1 // return\nfunction f() {\n}\n',
    )
  })

  it('deletes only the targeted substring on the given line and preserves earlier matching lines', () => {
    const content = 'alpha target\nbeta target gamma\ndelta'
    expect(deleteDirectTextTarget(content, { quote: 'target', line: 2 })).toBe(
      'alpha target\nbeta  gamma\ndelta',
    )
  })

  it('handles deleting the final line (LF and CRLF) and refuses mismatched lines or ambiguous no-line quotes', () => {
    expect(deleteDirectTextTarget('one\ntwo\none', { quote: 'one', line: 3 })).toBe('one\ntwo')
    expect(deleteDirectTextTarget('one\r\ntwo\r\n  one', { quote: 'one', line: 3 })).toBe('one\r\ntwo')
    expect(deleteDirectTextTarget('one\ntwo\nthree', { quote: 'one', line: 2 })).toBeNull()
    expect(deleteDirectTextTarget('dup\ndup', { quote: 'dup' })).toBeNull()
  })

  it('deletes the multi-line occurrence overlapping the targeted line', () => {
    const content = 'a\nb\n---\na\nb'
    expect(deleteDirectTextTarget(content, { quote: 'a\nb', line: 5 })).toBe('a\nb\n---\n')
  })
})

describe('SurfaceHost safety & concurrency guards', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset().mockResolvedValue({})
  })

  function mountHost(realEditor = false) {
    const studio = useStudioStore()
    const stage = useStageStore()
    studio.projected.workspaces = [
      { id: 'ws-1', name: 'One', path: '/tmp/1', createdAt: '' },
      { id: 'ws-2', name: 'Two', path: '/tmp/2', createdAt: '' },
    ]
    studio.activeWorkspaceId = 'ws-1'
    stage.openCanvas('files')

    const wrapper = mount(SurfaceHost, {
      global: {
        stubs: {
          SpreadsheetSurface: SpreadsheetStub,
          DocSurface: realEditor ? DocSurface : DocStub,
          SymbolActionBar: SymbolBarStub,
          ShareSummaryCard: ShareSummaryStub,
          ExecutionDock: true,
          WebSurface: true,
          DocxSurface: true,
          ArchiveSurface: true,
          MediaSurface: true,
          DiffSurface: true,
          TerminalSurface: true,
          MonitorSurface: true,
          UploadProgressBar: true,
        },
      },
    })
    return { studio, stage, wrapper }
  }

  it('does not highlight stale lines when returning from a whiteboard', async () => {
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', version: 'changed', content: 'new revision' } : { entries: [] })
    const { studio, wrapper } = mountHost()
    studio.openFile('paper.md', 12, 'old')
    await flushPromises()
    expect(wrapper.get('[role=status]').text()).toContain('原文件已变化')
    expect(wrapper.getComponent(DocStub).attributes('target-line')).toBeUndefined()
    studio.openFile('paper.md', 1, 'changed')
    await flushPromises()
    expect(wrapper.getComponent(DocStub).attributes('target-line')).toBe('1')
    wrapper.unmount()
  })

  it('retries a failed child directory without losing the parent listing', async () => {
    apiGetMock.mockResolvedValueOnce({ entries: [{ name: 'docs', path: 'docs', isDir: true }] })
      .mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ entries: [] })
    const { wrapper } = mountHost()
    await nextTick()
    expect(wrapper.find('.drawer-entries [role="status"]').exists()).toBe(true)
    await flushPromises()
    await wrapper.get('.entry-row').trigger('click')
    await flushPromises()
    expect(wrapper.get('.entry-row').text()).toContain('docs')
    await wrapper.get('.drawer-entries [role="alert"] button').trigger('click')
    await flushPromises()
    expect(apiGetMock.mock.calls.at(-1)?.[0]).toContain('path=docs')
    expect(wrapper.get('.drawer-entries').text()).toContain('目录为空')
    wrapper.unmount()
  })

  it('keeps dialogue visible for a desktop file link and returns on close', async () => {
    apiGetMock.mockResolvedValue({ kind: 'text', content: 'draft' })
    const { studio, stage, wrapper } = mountHost()
    stage.closeSpoke()
    studio.openFile('note.txt')
    await flushPromises()
    expect(stage.companionOpen).toBe(true)
    expect(stage.dialoguePreview).toBe(true)
    vi.stubGlobal('innerWidth', 390)
    window.dispatchEvent(new Event('resize'))
    expect(stage.companionOpen).toBe(false)
    vi.unstubAllGlobals()
    window.dispatchEvent(new Event('resize'))
    expect(stage.companionOpen).toBe(true)
    await wrapper.get('[title="关闭画布"]').trigger('click')
    expect(stage.activeSpoke).toBe('none')
    expect(studio.activeFilePath).toBe('')
    wrapper.unmount()
  })

  it.each([390, 1280])('returns to the directory before exiting at %i px', async width => {
    vi.stubGlobal('innerWidth', width)
    apiGetMock.mockResolvedValueOnce({ entries: [{ name: 'one', path: 'one', isDir: false }] })
      .mockResolvedValueOnce({ kind: 'text', content: 'one' })
    const { studio, stage, wrapper } = mountHost()
    try {
      await flushPromises()
      await wrapper.get('.entry-row').trigger('click')
      await flushPromises()
      expect(wrapper.find('.file-drawer').exists()).toBe(width > 960)
      await wrapper.get('[title="关闭画布"]').trigger('click')
      expect(stage.activeSpoke).toBe('canvas')
      expect(studio.activeFilePath).toBe('')
      expect(wrapper.get('.entry-row').text()).toContain('one')
      await wrapper.get('[title="关闭画布"]').trigger('click')
      expect(stage.activeSpoke).toBe('none')
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
  })

  it('ignores a late file response after returning to the directory', async () => {
    let finish!: (value: unknown) => void
    apiGetMock.mockResolvedValueOnce({ entries: [{ name: 'one', path: 'one', isDir: false }] })
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const { studio, stage, wrapper } = mountHost()
    await flushPromises()
    await wrapper.get('.entry-row').trigger('click')
    await wrapper.get('[title="关闭画布"]').trigger('click')
    finish({ kind: 'text', content: 'late' })
    await flushPromises()
    expect(studio.activeFilePath).toBe('')
    expect(stage.activeSpoke).toBe('canvas')
    expect(wrapper.get('.entry-row').text()).toContain('one')
    wrapper.unmount()
  })

  it('offers direct downloads from the file drawer without opening a preview', async () => {
    apiGetMock.mockResolvedValue({
      entries: [{ name: 'bundle.zip', path: 'archives/bundle.zip', isDir: false, size: 12, modified: 0 }],
    })
    const { wrapper } = mountHost()
    await flushPromises()

    expect(wrapper.get('.entry-download').attributes('href')).toBe(
      '/api/query/file/raw?workspaceId=ws-1&path=archives%2Fbundle.zip&download=1',
    )
    expect(apiGetMock.mock.calls.some(([url]) => String(url).includes('/api/query/file?'))).toBe(false)
    wrapper.unmount()
  })

  it('keeps the directory trigger, inspect switch, more and close together in one row', async () => {
    apiGetMock.mockImplementation((path: string) => path.includes('/file?')
      ? { kind: 'text', content: '<button>Demo</button>' } : { entries: [] })
    const { studio, stage, wrapper } = mountHost()
    studio.openFile('demo.html')
    await flushPromises()
    const row = wrapper.get('.canvas-header')
    expect(row.findAll('button')).toHaveLength(4)
    expect(row.get('.file-crumb-trigger').text()).toBe('demo.html')
    const toggle = row.get('.inspect-toggle')
    expect(toggle.attributes('aria-pressed')).toBe('false')
    await toggle.trigger('click')
    expect(toggle.attributes('aria-pressed')).toBe('true')
    await row.get('.canvas-more-trigger').trigger('click')
    await row.get('.view-source').trigger('click')
    expect(row.find('.inspect-toggle').exists()).toBe(false)
    expect(row.find('.canvas-menu').exists()).toBe(false)
    await row.get('.canvas-more-trigger').trigger('click')
    await row.get('.view-source').trigger('click')
    expect(row.get('.inspect-toggle').attributes('aria-pressed')).toBe('false')
    await row.get('.canvas-more-trigger').trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(row.find('.canvas-menu').exists()).toBe(false)
    await row.get('.canvas-ops button[title="关闭画布"]').trigger('click')
    expect(stage.activeSpoke).toBe('none')
    wrapper.unmount()
  })

  it('refreshes after a journal failure without unmounting the open editor', async () => {
    apiGetMock.mockResolvedValueOnce({ entries: [] }).mockResolvedValueOnce({ kind: 'text', content: 'draft' })
      .mockResolvedValueOnce({ entries: [{ name: 'one', path: 'one', isDir: false }] })
    const { studio, wrapper } = mountHost()
    studio.openFile('note.txt')
    await flushPromises()
    const editor = wrapper.getComponent(DocStub).vm
    vi.mocked(apiPostForm).mockRejectedValueOnce(new PartialUploadError('journal failed', [
      { name: 'one', path: 'one', size: 1 },
    ], true))
    await wrapper.get('.files-stage-wrap').trigger('drop', { dataTransfer: { files: [new File(['x'], 'one')] } })
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('已保存 1/1 个文件。事件日志写入失败')
    expect(wrapper.getComponent(DocStub).vm).toBe(editor)
    await wrapper.get('.drawer-toggle-btn').trigger('click')
    expect(wrapper.get('.entry-row').text()).toContain('one')
    apiGetMock.mockResolvedValueOnce({ entries: [] })
    studio.activeWorkspaceId = 'ws-2'
    await nextTick()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('invalidates an in-flight file open when switching workspaces', async () => {
    let finish!: (value: unknown) => void
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? new Promise(resolve => { finish = resolve }) : { entries: [] })
    const { studio, wrapper } = mountHost()
    studio.openFile('old.txt')
    await nextTick()
    studio.activeWorkspaceId = 'ws-2'
    finish({ kind: 'text', content: 'stale' })
    await flushPromises()
    expect(studio.activeFilePath).toBe('')
    expect(wrapper.find('.doc-stub').exists()).toBe(false)
    wrapper.unmount()
  })

  it('opens an absolute workspace link with matching annotation and thread context', async () => {
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'test' } : { entries: [] })
    const { studio, stage, wrapper } = mountHost()
    studio.openFile('/tmp/2/readme.txt')
    await flushPromises()
    expect(stage.activeSpoke).toBe('canvas')
    expect(studio.activeWorkspace?.id).toBe('ws-2')
    wrapper.getComponent(DocStub).vm.$emit('pick', {
      target: { kind: 'text', file: 'readme.txt', line: 1, quote: 'test' },
      rect: { x: 10, y: 10 },
    })
    await nextTick()
    wrapper.getComponent(SymbolBarStub).vm.$emit('commit', { intent: 'edit', note: 'change' })
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('artifact.upsert', expect.objectContaining({
      workspaceId: 'ws-2', id: 'file@ws-2:readme.txt',
    }))
    expect(dispatchCommandMock).toHaveBeenCalledWith('anchor.create', expect.objectContaining({
      artifactId: 'file@ws-2:readme.txt',
    }))
    wrapper.unmount()
  })

  it('uses the nested workspace for file links, annotation targets and rollback', async () => {
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'example' } : { files: ['note.md'], diff: '-example' })
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { studio, wrapper } = mountHost()
    studio.projected.workspaces[1].path = '/tmp/1/nested'
    studio.projected.anchors = [{ id: 'edit', artifactId: 'file@ws-2:note.md', status: 'resolved',
      snapshotId: 'snap', kind: 'annotation', messages: [], updatedAt: '', quote: 'example' }]
    const snap = { id: 'snap', workspaceId: 'ws-2', beforeOid: 'right', afterOid: 'after', changedFiles: ['note.md'], label: '', createdAt: '' }
    studio.projected.snapshots = [snap, { ...snap, id: 'other', workspaceId: 'ws-1', beforeOid: 'wrong' }]
    studio.openFile('/tmp/1/nested/note.md')
    await flushPromises()
    expect(studio.activeWorkspaceId).toBe('ws-2')
    expect(studio.activeFilePath).toBe('note.md')
    wrapper.getComponent(DocStub).vm.$emit('focusAnchor', 'edit')
    await nextTick()
    await wrapper.get('.anchor-verify-card .btn-outline').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.snapshot.restore', { workspaceId: 'ws-2', snapshotId: 'snap', targetOid: 'right', files: ['note.md'] })
    expect(dispatchCommandMock).toHaveBeenCalledWith('anchor.update', { id: 'edit', status: 'open' })
    wrapper.unmount()
  })

  it('restores a conflicting draft across navigation and requires review of the new disk version', async ({ onTestFinished }) => {
    let version = 'v1'
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'disk ' + version, version } : { entries: [] })
    const { studio, wrapper } = mountHost(true)
    onTestFinished(() => wrapper.unmount())
    studio.openFile('a.txt')
    await flushPromises()
    await wrapper.get('textarea.doc-editor').setValue('unsaved')
    version = 'v2'
    dispatchCommandMock.mockRejectedValueOnce(Object.assign(new Error('HTTP 409'), {status: 409}))
    await wrapper.get('.sub-ops .btn-primary').trigger('click')
    await flushPromises()
    expect(wrapper.get('.disk-comparison pre').text()).toBe('disk v2')
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('unsaved')
    expect(wrapper.get('.sub-ops .btn-primary').attributes('disabled')).toBeDefined()
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
    studio.openFile('b.txt')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('disk v2')
    studio.openFile('a.txt')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('unsaved')
    expect(wrapper.get('[role=alert]').text()).toContain('磁盘内容已变化')
    expect(wrapper.get('.sub-ops .btn-primary').attributes('disabled')).toBeDefined()
    await wrapper.get('[role=alert] button').trigger('click')
    dispatchCommandMock.mockResolvedValueOnce({ version: 'v3' })
    await wrapper.get('.sub-ops .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('workspace.file.write', {
      workspaceId: 'ws-1', path: 'a.txt', content: 'unsaved', version: 'v2',
    })
    studio.openFile('a.txt')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('disk v2')
  })

  it('keeps an empty draft scoped to the original workspace and session', async ({ onTestFinished }) => {
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'disk', version: 'v1' } : { entries: [] })
    const { studio, wrapper } = mountHost(true)
    onTestFinished(() => wrapper.unmount())
    async function open(workspace: string) {
      studio.activeWorkspaceId = workspace
      studio.openFile('a.txt')
      await flushPromises()
    }
    await open('ws-1')
    await wrapper.get('textarea.doc-editor').setValue('')
    await open('ws-2')
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('disk')
    await open('ws-1')
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('')
    studio.sessionEpoch++
    await open('ws-1')
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe('disk')
  })

  it.each(['second', 'disk'])('keeps edits made during a save, including an undo to "%s"', async (text) => {
    let finish!: (result: { version: string }) => void
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'disk', version: 'v1' } : { entries: [] })
    dispatchCommandMock.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const { studio, wrapper } = mountHost(true)
    onTestFinished(() => wrapper.unmount())
    studio.openFile('a.txt')
    await flushPromises()
    await wrapper.get('textarea.doc-editor').setValue('first')
    await wrapper.get('.sub-ops .btn-primary').trigger('click')
    await wrapper.get('textarea.doc-editor').setValue(text)
    studio.openFile('b.txt')
    await flushPromises()
    studio.openFile('a.txt')
    await flushPromises()
    finish({ version: 'v2' })
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('textarea.doc-editor').element.value).toBe(text)
    await wrapper.get('.sub-ops .btn-primary').trigger('click')
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('workspace.file.write', {
      workspaceId: 'ws-1', path: 'a.txt', content: text, version: 'v2',
    })
  })

  it('does not replace a newly opened document when an older save finishes', async () => {
    let finish!: () => void
    apiGetMock.mockImplementation((url: string) => url.includes('/file?')
      ? { kind: 'text', content: 'untouched' } : { entries: [] })
    dispatchCommandMock.mockImplementation(() => new Promise<void>(resolve => { finish = resolve }))
    const { studio, wrapper } = mountHost()
    studio.openFile('a.txt')
    await flushPromises()
    wrapper.getComponent(DocStub).vm.$emit('directEdit', 'old save')
    studio.openFile('b.txt')
    await flushPromises()
    finish()
    await flushPromises()
    expect(wrapper.getComponent(DocStub).props('content')).toBe('untouched')
    expect(studio.activeFilePath).toBe('b.txt')
    wrapper.unmount()
  })

  it('never writes an empty file if the existence check failed offline', async () => {
    apiGetMock.mockResolvedValueOnce({ entries: [] }).mockRejectedValueOnce(new Error('offline'))
    const { wrapper } = mountHost()
    await flushPromises()
    await wrapper.get('.drawer-menu-anchor .icon-btn').trigger('click')
    await wrapper.findAll('.drawer-ops-menu .popover-item')[0].trigger('click')
    await wrapper.get('.create-field').setValue('nested/keep.txt')
    await wrapper.get('.create-row .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('offline')
    wrapper.unmount()
  })

  it('guards loadDir against stale responses when switching workspaces rapidly', async () => {
    let resolveWs1!: (v: any) => void
    const signals: AbortSignal[] = []
    apiGetMock.mockImplementation((path: string, opts?: { signal?: AbortSignal }) => {
      if (opts?.signal) signals.push(opts.signal)
      if (path.includes('workspaceId=ws-1')) {
        return new Promise((r) => { resolveWs1 = r })
      }
      if (path.includes('workspaceId=ws-2')) {
        return Promise.resolve({
          entries: [{ name: 'ws2.ts', path: 'ws2.ts', isDir: false, size: 10, modified: 0 }],
        })
      }
      return Promise.resolve({ entries: [] })
    })

    const { studio, wrapper } = mountHost()
    await nextTick()
    expect(signals[0]?.aborted).toBe(false)

    // Switch quickly to ws-2 before ws-1 directory listing resolves
    studio.activeWorkspaceId = 'ws-2'
    await flushPromises()
    expect(signals[0]?.aborted).toBe(true)
    expect(wrapper.text()).toContain('ws2.ts')

    // Stale ws-1 response arrives late and must be ignored
    resolveWs1({
      entries: [{ name: 'stale-ws1.ts', path: 'stale-ws1.ts', isDir: false, size: 10, modified: 0 }],
    })
    await flushPromises()
    expect(wrapper.text()).toContain('ws2.ts')
    expect(wrapper.text()).not.toContain('stale-ws1.ts')
    wrapper.unmount()
  })

  it('refuses to overwrite an existing file during submitCreate (both local entries and remote check)', async () => {
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/files')) {
        return Promise.resolve({
          entries: [{ name: 'README.md', path: 'README.md', isDir: false, size: 120, modified: 0 }],
        })
      }
      if (path.includes('path=nested%2Fexisting.md')) {
        return Promise.resolve({ path: 'nested/existing.md', kind: 'text', content: 'keep me' })
      }
      if (path.includes('path=brand-new.md')) {
        return Promise.reject(new Error('HTTP 404'))
      }
      return Promise.resolve({ path: 'brand-new.md', kind: 'text', content: '' })
    })

    const { wrapper } = mountHost()
    await flushPromises()

    // Open drawer menu and choose "新建文件"
    await wrapper.find('.drawer-menu-anchor .icon-btn').trigger('click')
    await wrapper.findAll('.drawer-ops-menu .popover-item')[0].trigger('click')

    // 1. Existing file in entries.value must be refused without writing
    await wrapper.find('.create-field').setValue('README.md')
    await wrapper.find('.create-row .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    expect(wrapper.find('.surface-msg.err').text()).toContain('README.md')

    // 2. Existing nested file detected via /api/query/file must also be refused
    await wrapper.find('.create-field').setValue('nested/existing.md')
    await wrapper.find('.create-row .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    expect(wrapper.find('.surface-msg.err').text()).toContain('nested/existing.md')

    // 3. Brand-new file succeeds
    await wrapper.find('.create-field').setValue('brand-new.md')
    await wrapper.find('.create-row .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.file.write', {
      workspaceId: 'ws-1',
      path: 'brand-new.md',
      content: '',
    })
    wrapper.unmount()
  })

  it('disables source editing for >16 MiB CSV/TSV files without inline content while allowing inline CSV editing', async () => {
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/files')) {
        return Promise.resolve({
          entries: [
            { name: 'huge.csv', path: 'huge.csv', isDir: false, size: 20 * 1024 * 1024, modified: 0 },
            { name: 'small.csv', path: 'small.csv', isDir: false, size: 20, modified: 0 },
          ],
        })
      }
      if (path.includes('path=huge.csv')) {
        // Server omits `content` for >16 MiB CSV files
        return Promise.resolve({
          path: 'huge.csv',
          kind: 'spreadsheet',
          format: 'csv',
          size: 20 * 1024 * 1024,
          rawUrl: '/api/query/file/raw?workspaceId=ws-1&path=huge.csv',
        })
      }
      if (path.includes('path=small.csv')) {
        return Promise.resolve({
          path: 'small.csv',
          kind: 'spreadsheet',
          format: 'csv',
          size: 20,
          rawUrl: '/api/query/file/raw?workspaceId=ws-1&path=small.csv',
          content: 'a,b\n1,2\n',
        })
      }
      return Promise.resolve({})
    })

    const { wrapper } = mountHost()
    await flushPromises()

    // Open huge.csv (>16 MiB, no inline content)
    await wrapper.findAll('.entry-row')[0].trigger('click')
    await flushPromises()
    expect(wrapper.find('.spreadsheet-stub').attributes('data-allow-source')).toBe('false')
    await wrapper.get('.canvas-more-trigger').trigger('click')
    expect(wrapper.find('.view-source').exists()).toBe(false)
    await wrapper.get('.canvas-more-trigger').trigger('click')

    // The directory stays visible while previewing on desktop.
    await wrapper.findAll('.entry-row')[1].trigger('click')
    await flushPromises()
    expect(wrapper.find('.spreadsheet-stub').attributes('data-allow-source')).toBe('true')
    await wrapper.get('.canvas-more-trigger').trigger('click')
    expect(wrapper.find('.view-source').exists()).toBe(true)
    wrapper.unmount()
  })

  it('refreshes the active workspace after a burst and keeps the draft version on conflict', async ({ onTestFinished }) => {
    vi.useFakeTimers()
    onTestFinished(() => { vi.useRealTimers() })
    let version = 'first'
    apiGetMock.mockImplementation(async (path: string) => path.startsWith('/api/query/files')
      ? { entries: [{ name: 'demo.ts', path: 'demo.ts', isDir: false, size: 10, modified: 0 }] }
      : { path: 'demo.ts', kind: 'text', version, content: version })
    const { wrapper, studio } = mountHost()
    onTestFinished(() => wrapper.unmount())
    await flushPromises()
    await wrapper.get('.entry-row').trigger('click')
    await flushPromises()
    const doc = wrapper.findComponent(DocStub)
    expect(doc.props('content')).toBe('first')
    const event = { id: 'one', seq: 1, ts: '', workspaceId: 'ws-1', kind: 'workspace.file.mutated', payload: { path: 'demo.ts', op: 'write' } } as const
    version = 'second'
    studio.projected.recentEvents.unshift({ ...event, id: 'two', seq: 2, workspaceId: 'ws-2' }, event)
    await nextTick()
    await vi.advanceTimersByTimeAsync(200)
    expect(doc.props('content')).toBe('second')
    doc.vm.$emit('dirty', true)
    version = 'third'
    studio.projected.recentEvents.unshift({ ...event, id: 'three', seq: 3 })
    await nextTick()
    await vi.advanceTimersByTimeAsync(200)
    expect(doc.props('content')).toBe('second')
    dispatchCommandMock.mockRejectedValueOnce(Object.assign(new Error('HTTP 409'), { status: 409 }))
    doc.vm.$emit('directEdit', 'draft')
    await flushPromises()
    expect(wrapper.get('.disk-comparison pre').text()).toBe('third')
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.file.write', {
      workspaceId: 'ws-1', path: 'demo.ts', version: 'second', content: 'draft',
    })
    expect(doc.props('content')).toBe('third')
  })

  it('uses pick.target.line in handleDirectDelete so earlier matching lines are preserved', async () => {
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/files')) {
        return Promise.resolve({
          entries: [{ name: 'demo.ts', path: 'demo.ts', isDir: false, size: 40, modified: 0 }],
        })
      }
      return Promise.resolve({
        path: 'demo.ts',
        kind: 'text',
        version: 'original',
        content: 'const a = 1 // return\nfunction run() {\n  return\n}\n',
      })
    })

    const { wrapper } = mountHost()
    await flushPromises()
    await wrapper.findAll('.entry-row')[0].trigger('click')
    await flushPromises()

    wrapper.findComponent(DocStub).vm.$emit('pick', {
      target: { kind: 'text', file: 'demo.ts', line: 3, quote: 'return' },
      rect: { x: 10, y: 10 },
      canDirectDelete: true,
    })
    await nextTick()
    await wrapper.find('.direct-del-trigger').trigger('click')
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.file.write', {
      workspaceId: 'ws-1',
      path: 'demo.ts',
      version: 'original',
      content: 'const a = 1 // return\nfunction run() {\n}\n',
    })
    wrapper.unmount()
  })

  it('closes canvas without fetching the new workspace directory when jumping to another session', async () => {
    apiGetMock.mockImplementation((path: string) =>
      path.startsWith('/api/query/thread')
        ? Promise.resolve({ seq: 2, turns: [] })
        : Promise.resolve({ entries: [] }),
    )
    const { studio, stage, wrapper } = mountHost()
    studio.projected.threads = [
      { id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'One', agentId: 'codex', updatedAt: '' } as any,
      { id: 'th-2', workspaceId: 'ws-2', kind: 'direct', title: 'Two', agentId: 'codex', updatedAt: '' } as any,
    ]
    studio.activeThreadId = 'th-1'
    await flushPromises()
    apiGetMock.mockClear()

    await studio.jumpToThread('th-2')
    await flushPromises()

    expect(stage.activeSpoke).toBe('none')
    expect(studio.activeWorkspaceId).toBe('ws-2')
    expect(studio.activeThreadId).toBe('th-2')
    expect(apiGetMock.mock.calls.some(([url]) => String(url).includes('/api/query/files?workspaceId=ws-2'))).toBe(false)
    wrapper.unmount()
  })

  it('keeps direct archive download available in CanvasMore and when a preview component fails to load', async () => {
    const rawUrl = '/api/query/file/raw?workspaceId=ws-1&path=lifeworld_weights_v2.zip'
    apiGetMock.mockImplementation((path: string) =>
      path.includes('/file?')
        ? Promise.resolve({
            path: 'lifeworld_weights_v2.zip',
            kind: 'archive',
            format: 'zip',
            size: 4096,
            rawUrl,
            archive: { format: 'zip', total: 1, entries: [{ name: 'README.md', size: 120, isDir: false }] },
          })
        : Promise.resolve({ entries: [] }),
    )
    const BrokenArchive = defineComponent({
      setup() {
        throw new TypeError('Importing a module script failed.')
      },
      render: () => null,
    })
    const studio = useStudioStore()
    const stage = useStageStore()
    studio.projected.workspaces = [{ id: 'ws-1', name: 'One', path: '/tmp/1', createdAt: '' }]
    studio.activeWorkspaceId = 'ws-1'
    stage.openCanvas('files')

    const wrapper = mount(SurfaceHost, {
      global: {
        stubs: {
          ArchiveSurface: BrokenArchive,
          SpreadsheetSurface: true,
          DocSurface: true,
          SymbolActionBar: true,
          ExecutionDock: true,
          WebSurface: true,
          DocxSurface: true,
          MediaSurface: true,
          DiffSurface: true,
          TerminalSurface: true,
          MonitorSurface: true,
          UploadProgressBar: true,
        },
      },
    })
    studio.openFile('lifeworld_weights_v2.zip')
    await flushPromises()

    expect(wrapper.get('.surface-msg.err').text()).toContain('预览资源加载失败')
    const dl = wrapper.get('.surface-msg-actions a[download]')
    expect(dl.attributes('href')).toBe(rawUrl + '&download=1')
    expect(wrapper.get('.surface-msg-actions button').text()).toContain('刷新')

    await wrapper.get('.canvas-more-trigger').trigger('click')
    expect(wrapper.get('.canvas-menu a[download]').attributes('href')).toBe(rawUrl + '&download=1')
    wrapper.unmount()
  })

  it('enforces read-only guards, forwards ownerUserId, and renders workspace ShareSummaryCard on view-only shared workspaces', async () => {
    vi.mocked(apiPostForm).mockReset()
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/files?')) {
        return Promise.resolve({
          readOnly: true,
          entries: [{ name: 'index.html', path: 'index.html', isDir: false, size: 30, modified: 0 }],
        })
      }
      if (path.startsWith('/api/query/file?')) {
        return Promise.resolve({
          path: 'index.html',
          kind: 'text',
          readOnly: true,
          version: 'v1',
          rawUrl: '/api/query/file/raw?workspaceId=ws-fam&path=index.html&ownerUserId=9',
          content: '<h1>Shared</h1>',
        })
      }
      return Promise.resolve({ status: { clean: true } })
    })

    const { studio, wrapper } = mountHost()
    try {
      studio.sharedState.workspaces = [
        {
          id: 'ws-fam',
          key: 'shared:9:ws-fam',
          name: '家庭食谱',
          path: '',
          createdAt: '',
          ownerUserId: 9,
          ownerUsername: 'mom',
          ownerName: '妈妈',
          sharePermission: 'view',
          isShared: true,
          canShare: false,
          summary: { status: 'ready', summary: '周末菜谱合集', highlights: ['川菜'], sourceSeq: 1, editedByUser: false },
        },
      ]
      studio.activeWorkspaceId = 'shared:9:ws-fam'
      await flushPromises()

      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/files?workspaceId=ws-fam&path=&ownerUserId=9',
        expect.anything(),
      )
      // Workspace ShareSummaryCard mounted with shared workspace metadata
      const summaryCard = wrapper.get('.share-summary-stub')
      expect(summaryCard.attributes('data-target-type')).toBe('workspace')
      expect(summaryCard.attributes('data-target-id')).toBe('ws-fam')
      expect(summaryCard.attributes('data-owner-id')).toBe('9')
      expect(summaryCard.attributes('data-owner-name')).toBe('妈妈')

      // Drawer hides create/upload menu & delete button, keeps refresh & download with ownerUserId
      expect(wrapper.find('.drawer-menu-anchor').exists()).toBe(false)
      expect(wrapper.find('.drawer-refresh-btn').exists()).toBe(true)
      expect(wrapper.find('.entry-del').exists()).toBe(false)
      expect(wrapper.get('.entry-download').attributes('href')).toBe(
        '/api/query/file/raw?workspaceId=ws-fam&path=index.html&download=1&ownerUserId=9',
      )

      // Drag-drop upload must be ignored in read-only mode
      await wrapper.get('.files-stage-wrap').trigger('drop', { dataTransfer: { files: [new File(['x'], 'blocked.txt')] } })
      await flushPromises()
      expect(apiPostForm).not.toHaveBeenCalled()

      // Open index.html -> WebSurface inspect toggle hidden, Terminal hidden in CanvasMore
      await wrapper.get('.entry-row').trigger('click')
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/file?workspaceId=ws-fam&path=index.html&ownerUserId=9',
        expect.anything(),
      )
      expect(wrapper.find('.inspect-toggle').exists()).toBe(false)

      await wrapper.get('.canvas-more-trigger').trigger('click')
      const menuText = wrapper.get('.canvas-menu').text()
      expect(menuText).not.toContain('终端')
      expect(menuText).not.toContain('学习练习')
      await wrapper.get('.view-source').trigger('click')
      await flushPromises()

      const doc = wrapper.getComponent(DocStub)
      expect(doc.attributes('data-readonly')).toBe('true')
      doc.vm.$emit('directEdit', 'should not save')
      doc.vm.$emit('pick', {
        target: { kind: 'text', file: 'index.html', line: 1, quote: 'Shared' },
        rect: { x: 10, y: 10 },
        canDirectDelete: true,
      })
      await nextTick()
      const symBar = wrapper.getComponent(SymbolBarStub)
      expect(symBar.attributes('data-readonly')).toBe('true')
      symBar.vm.$emit('directDelete')
      symBar.vm.$emit('commit', { intent: 'edit', note: 'blocked' })
      await flushPromises()
      expect(dispatchCommandMock).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it('forwards ownerUserId on collaborative shared workspace writes, uploads, and keeps terminal available', async () => {
    vi.mocked(apiPostForm).mockReset().mockResolvedValue({})
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/files?')) {
        return Promise.resolve({
          readOnly: false,
          entries: [{ name: 'plan.md', path: 'plan.md', isDir: false, size: 12, modified: 0 }],
        })
      }
      if (path.startsWith('/api/query/file?')) {
        return Promise.resolve({
          path: 'plan.md',
          kind: 'text',
          readOnly: false,
          version: 'v1',
          content: 'hello',
        })
      }
      return Promise.resolve({ status: { clean: true } })
    })

    const { studio, stage, wrapper } = mountHost()
    try {
      studio.sharedState.workspaces = [
        {
          id: 'ws-collab',
          key: 'shared:5:ws-collab',
          name: '旅行计划',
          path: '',
          createdAt: '',
          ownerUserId: 5,
          ownerUsername: 'dad',
          ownerName: '爸爸',
          sharePermission: 'collaborate',
          isShared: true,
          canShare: false,
        },
      ]
      studio.activeWorkspaceId = 'shared:5:ws-collab'
      await flushPromises()

      expect(wrapper.find('.drawer-menu-anchor').exists()).toBe(true)
      expect(wrapper.find('.entry-del').exists()).toBe(true)

      // Upload forwards ownerUserId on both query and FormData
      await wrapper.get('.files-stage-wrap').trigger('drop', { dataTransfer: { files: [new File(['hi'], 'trip.txt')] } })
      await flushPromises()
      expect(vi.mocked(apiPostForm)).toHaveBeenCalledWith(
        '/api/workspace/upload?workspaceId=ws-collab&ownerUserId=5',
        expect.any(FormData),
        expect.anything(),
      )
      expect(vi.mocked(apiPostForm).mock.calls[0][1].get('ownerUserId')).toBe('5')

      // Direct edit forwards ownerUserId
      await wrapper.get('.entry-row').trigger('click')
      await flushPromises()
      dispatchCommandMock.mockResolvedValueOnce({ version: 'v2' })
      wrapper.getComponent(DocStub).vm.$emit('directEdit', 'hello family')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.file.write', {
        workspaceId: 'ws-collab',
        path: 'plan.md',
        content: 'hello family',
        version: 'v1',
        ownerUserId: 5,
      })

      await wrapper.get('.canvas-more-trigger').trigger('click')
      const menu = wrapper.get('.canvas-menu')
      expect(menu.text()).toContain('终端')
      expect(menu.text()).not.toContain('学习练习')

      const scheduleBtn = menu.findAll('button').find(b => b.text().includes('加入日程'))!
      await scheduleBtn.trigger('click')
      expect(stage.scheduleSeed?.source?.workspaceId).toBe('')
    } finally {
      wrapper.unmount()
    }
  })

  it('forwards ownerUserId and threadId for thread-only shared files and enforces read-only without workspace dir listing', async () => {
    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/file?')) {
        return Promise.resolve({
          path: 'report.md',
          kind: 'text',
          readOnly: true,
          version: 'v1',
          content: '# Summary',
        })
      }
      return Promise.resolve({ entries: [] })
    })

    const { studio, wrapper } = mountHost()
    try {
      studio.sharedState.threads = [
        {
          id: 'th-shared-only',
          workspaceId: 'ws-private',
          workspaceName: '私有目录',
          title: '单会话分享',
          kind: 'direct',
          agentId: 'codex',
          model: '',
          thinkingEffort: '',
          autoApprove: false,
          pinned: false,
          archived: false,
          running: false,
          queue: [],
          updatedAt: '',
          createdAt: '',
          ownerUserId: 8,
          ownerUsername: 'alice',
          ownerName: 'Alice',
          sharePermission: 'collaborate',
          shareSource: 'thread',
          isShared: true,
        },
      ]
      studio.activeThreadId = 'th-shared-only'
      await flushPromises()
      apiGetMock.mockClear()

      studio.openFile('report.md')
      await flushPromises()

      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/file?workspaceId=ws-private&path=report.md&ownerUserId=8&threadId=th-shared-only',
        expect.anything(),
      )
      expect(apiGetMock.mock.calls.some(([url]) => String(url).startsWith('/api/query/files?'))).toBe(false)
      expect(wrapper.find('.share-summary-stub').exists()).toBe(false)
      expect(wrapper.getComponent(DocStub).attributes('data-readonly')).toBe('true')
    } finally {
      wrapper.unmount()
    }
  })
})
