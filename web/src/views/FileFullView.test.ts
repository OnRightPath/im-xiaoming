// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent } from 'vue'
import FileFullView from './FileFullView.vue'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: unknown[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: unknown[]) => dispatchCommandMock(...args),
  isAbortError: (err: unknown) => Boolean(err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError'),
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

describe('FileFullView guards', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset().mockResolvedValue({})
  })

  it.each(['svg', 'html'])('renders inline %s in the preview sandbox and reserves raw for downloads', async ext => {
    const path = 'drawing.' + ext
    const rawUrl = '/api/query/file/raw?workspaceId=ws-1&path=' + path
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=' + path)
    apiGetMock.mockResolvedValueOnce({ path, rawUrl, kind: 'text', content: '<svg></svg>' })
    const wrapper = mount(FileFullView)
    try {
      await vi.dynamicImportSettled()
      await vi.waitFor(() => expect(wrapper.get('iframe').attributes('src')).toBe('/preview-sandbox.html'), { timeout: 5000 })
      expect(wrapper.get('iframe').attributes('sandbox')).toBe('allow-scripts')
      expect(wrapper.get('a[download]').attributes('href')).toBe(rawUrl + '&download=1')
    } finally {
      wrapper.unmount()
    }
  })

  it('offers direct downloads from a standalone directory listing', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=.')
    apiGetMock.mockImplementation((url: string) => url.startsWith('/api/query/file?')
      ? Promise.resolve({ path: '.', kind: 'dir' })
      : Promise.resolve({ entries: [{ name: 'bundle.zip', path: 'archives/bundle.zip', isDir: false, size: 12 }] }))

    const wrapper = mount(FileFullView)
    await flushPromises()

    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    await wrapper.get('.ff-dir-download').trigger('keydown.enter')
    expect(open).not.toHaveBeenCalled()
    open.mockRestore()
    expect(wrapper.get('.ff-dir-download').attributes('href')).toBe(
      '/api/query/file/raw?workspaceId=ws-1&path=archives%2Fbundle.zip&download=1',
    )
    wrapper.unmount()
  })

  it('can save a draft after leaving edit mode', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=test.txt')
    apiGetMock.mockResolvedValue({ kind: 'text', content: 'start' })
    const wrapper = mount(FileFullView)
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text() === '编辑')!.trigger('click')
    await wrapper.get('textarea').setValue('draft')
    await wrapper.findAll('button').find(b => b.text() === '退出编辑')!.trigger('click')
    await wrapper.get('.btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.file.write', expect.objectContaining({ content: 'draft' }))
    expect(wrapper.find('.btn-primary').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps edits made during save dirty and allows retry after a failed write', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=test.txt')
    apiGetMock.mockResolvedValue({ kind: 'text', content: 'start' })
    let finish!: () => void
    dispatchCommandMock.mockImplementationOnce(() => new Promise<void>(resolve => { finish = resolve }))
      .mockRejectedValueOnce(new Error('offline'))
    const wrapper = mount(FileFullView)
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text() === '编辑')!.trigger('click')
    const editor = wrapper.get('textarea')
    await editor.setValue('one')
    await wrapper.get('.btn-primary').trigger('click')
    await editor.setValue('two')
    finish()
    await flushPromises()
    expect(wrapper.get('.btn-primary').attributes('disabled')).toBeUndefined()
    await wrapper.get('.btn-primary').trigger('click')
    await flushPromises()
    expect(wrapper.get('textarea').element.value).toBe('two')
    expect(wrapper.get('[role=alert]').text()).toBe('offline')
    wrapper.unmount()
  })

  it('disables source and edit modes for >16 MiB CSV/TSV files lacking inline content', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=huge.csv')
    apiGetMock.mockResolvedValueOnce({
      path: 'huge.csv',
      kind: 'spreadsheet',
      format: 'csv',
      size: 20 * 1024 * 1024,
      rawUrl: '/api/query/file/raw?workspaceId=ws-1&path=huge.csv',
    })

    const wrapper = mount(FileFullView, {
      global: {
        stubs: {
          SpreadsheetSurface: SpreadsheetStub,
          DocxSurface: true,
          ArchiveSurface: true,
          MediaSurface: true,
          WebSurface: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('.spreadsheet-stub').attributes('data-allow-source')).toBe('false')
    expect(wrapper.text()).not.toContain('源码视图')
    expect(wrapper.text()).not.toContain('编辑')
    wrapper.unmount()
  })

  it('allows source and edit modes when inline CSV content is present', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=small.csv')
    apiGetMock.mockResolvedValueOnce({
      path: 'small.csv',
      kind: 'spreadsheet',
      format: 'csv',
      size: 16,
      rawUrl: '/api/query/file/raw?workspaceId=ws-1&path=small.csv',
      content: 'a,b\n1,2\n',
    })

    const wrapper = mount(FileFullView, {
      global: {
        stubs: {
          SpreadsheetSurface: SpreadsheetStub,
          DocxSurface: true,
          ArchiveSurface: true,
          MediaSurface: true,
          WebSurface: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('.spreadsheet-stub').attributes('data-allow-source')).toBe('true')
    expect(wrapper.text()).toContain('源码视图')
    expect(wrapper.text()).toContain('编辑')
    wrapper.unmount()
  })

  it('ignores stale directory responses during rapid navigation via loadSeq', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-1&path=.')
    let resolveDirA!: (v: any) => void
    let resolveDirB!: (v: any) => void

    apiGetMock.mockImplementation((path: string) => {
      if (path.startsWith('/api/query/file?')) {
        const u = new URL(path, 'http://localhost')
        const p = u.searchParams.get('path') || '.'
        return Promise.resolve({ path: p, kind: 'dir' })
      }
      if (path.includes('path=dir-a')) {
        return new Promise((r) => { resolveDirA = r })
      }
      if (path.includes('path=dir-b')) {
        return new Promise((r) => { resolveDirB = r })
      }
      return Promise.resolve({
        entries: [
          { name: 'dir-a', path: 'dir-a', isDir: true, size: 0, modified: 0 },
          { name: 'dir-b', path: 'dir-b', isDir: true, size: 0, modified: 0 },
        ],
      })
    })

    const wrapper = mount(FileFullView, {
      global: {
        stubs: {
          SpreadsheetSurface: SpreadsheetStub,
          DocxSurface: true,
          ArchiveSurface: true,
          MediaSurface: true,
          WebSurface: true,
        },
      },
    })
    await flushPromises()

    const rows = wrapper.findAll('.ff-dir-row')
    await rows[0].trigger('click') // open dir-a (slow)
    await rows[1].trigger('click') // immediately open dir-b
    await vi.waitFor(() => expect(resolveDirB).toBeTypeOf('function'))

    resolveDirB({
      entries: [{ name: 'from-b.txt', path: 'dir-b/from-b.txt', isDir: false, size: 5, modified: 0 }],
    })
    await flushPromises()
    expect(wrapper.text()).toContain('from-b.txt')

    // Stale dir-a resolves later and must not overwrite dir-b entries
    resolveDirA({
      entries: [{ name: 'stale-a.txt', path: 'dir-a/stale-a.txt', isDir: false, size: 5, modified: 0 }],
    })
    await flushPromises()
    expect(wrapper.text()).toContain('from-b.txt')
    expect(wrapper.text()).not.toContain('stale-a.txt')
    expect(wrapper.find('.ff-path').text()).toBe('dir-b')
    wrapper.unmount()
  })

  it('forwards ownerUserId and threadId from URL params, honors server readOnly, and preserves scope in new-tab links', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-shared&path=guide.md&ownerUserId=7&threadId=th-99')
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
    apiGetMock.mockResolvedValueOnce({
      path: 'guide.md',
      kind: 'text',
      readOnly: true,
      rawUrl: '/api/query/file/raw?workspaceId=ws-shared&path=guide.md&ownerUserId=7&threadId=th-99',
      content: 'See `notes/sub.md:12` for details',
    })

    const wrapper = mount(FileFullView)
    try {
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/file?workspaceId=ws-shared&path=guide.md&ownerUserId=7&threadId=th-99',
        expect.anything(),
      )
      expect(wrapper.find('.ff-left .pill').text()).toBe('只读')
      expect(wrapper.findAll('button').some(b => b.text() === '编辑')).toBe(false)
      expect(wrapper.findAll('button').some(b => b.text() === '保存')).toBe(false)
      expect(window.location.search).toContain('ownerUserId=7')
      expect(window.location.search).toContain('threadId=th-99')

      const fileRef = wrapper.find('[data-file-path]')
      if (fileRef.exists()) {
        await fileRef.trigger('click')
        expect(openSpy).toHaveBeenCalledWith(expect.stringContaining('ownerUserId=7'), '_blank')
        expect(openSpy).toHaveBeenCalledWith(expect.stringContaining('threadId=th-99'), '_blank')
      }
    } finally {
      openSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('propagates ownerUserId on directory listings and downloads in standalone shared directory view', async () => {
    window.history.replaceState(null, '', '/?view=file&workspaceId=ws-shared&path=.&ownerUserId=7')
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
    apiGetMock.mockImplementation((url: string) => url.startsWith('/api/query/file?')
      ? Promise.resolve({ path: '.', kind: 'dir', readOnly: true })
      : Promise.resolve({
          readOnly: true,
          entries: [{ name: 'doc.txt', path: 'doc.txt', isDir: false, size: 10 }],
        }))

    const wrapper = mount(FileFullView)
    try {
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/files?workspaceId=ws-shared&path=&ownerUserId=7',
        expect.anything(),
      )
      expect(wrapper.find('.ff-left .pill').text()).toBe('只读')
      expect(wrapper.get('.ff-dir-download').attributes('href')).toBe(
        '/api/query/file/raw?workspaceId=ws-shared&path=doc.txt&download=1&ownerUserId=7',
      )
      await wrapper.get('.ff-dir-row').trigger('click')
      expect(openSpy).toHaveBeenCalledWith(expect.stringContaining('ownerUserId=7'), '_blank')
    } finally {
      openSpy.mockRestore()
      wrapper.unmount()
    }
  })
})
