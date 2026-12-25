// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import DocxSurface from './DocxSurface.vue'

vi.mock('@/kernel/protocol', () => ({ dispatchCommand: vi.fn() }))

it('binds edits to the opened document and drops late saves after navigation', async () => {
  const documentModel = { version: 'first', blocks: [{ id: 'p-0', text: 'first' }] }
  const wrapper = mount(DocxSurface, { props: { workspaceId: 'ws', filePath: 'one.docx', documentModel } })
  await wrapper.get('.blk-view').trigger('dblclick')
  await wrapper.get('textarea').setValue('draft')
  expect(wrapper.emitted('dirty')).toEqual([[true]])
  await wrapper.setProps({ documentModel: { ...documentModel, version: 'newer' } })
  let finish!: () => void
  vi.mocked(dispatchCommand).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ document: { version: 'saved' } })
  }))
  await wrapper.get('.blk-ops .btn-primary').trigger('click')
  expect(dispatchCommand).toHaveBeenCalledWith('docx.apply_edits', expect.objectContaining({
    workspaceId: 'ws', path: 'one.docx', version: 'first', edits: [{ blockId: 'p-0', newText: 'draft' }],
  }))
  await wrapper.setProps({ filePath: 'two.docx' })
  finish()
  await flushPromises()
  expect(wrapper.emitted('updated')).toBeUndefined()
  expect(wrapper.emitted('dirty')?.at(-1)).toEqual([false])
  wrapper.unmount()
})

const render = vi.hoisted(() => vi.fn())
vi.mock('docx-preview', () => ({ renderAsync: render }))

it('publishes only the latest Word render after removing unsafe markup', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, arrayBuffer: async () => new ArrayBuffer(1) }))
  let finish!: () => void
  render.mockImplementationOnce((_, host: HTMLElement) => new Promise<void>(resolve => {
    finish = () => { host.textContent = 'old'; resolve() }
  })).mockImplementationOnce(async (_, host: HTMLElement) => {
    host.innerHTML = '<a href="javascript:void(0)" onclick="void(0)">new</a><iframe></iframe>'
  })
  const wrapper = mount(DocxSurface, { props: { workspaceId: 'ws', filePath: 'a.docx', rawUrl: '/a' } })
  try {
    await flushPromises()
    await wrapper.setProps({ filePath: 'b.docx', rawUrl: '/b' })
    await flushPromises()
    finish()
    await flushPromises()
    expect(wrapper.get('.docx-render-host').text()).toBe('new')
    expect(wrapper.get('.docx-render-host').find('iframe, a[onclick], a[href]').exists()).toBe(false)
  } finally {
    wrapper.unmount()
    vi.unstubAllGlobals()
  }
})

it('forwards ownerUserId on collaborative docx edits and blocks editing in readOnly mode', async () => {
  const documentModel = { version: 'v1', blocks: [{ id: 'p-0', text: 'original' }] }
  vi.mocked(dispatchCommand).mockReset().mockResolvedValueOnce({ document: { version: 'v2', blocks: [{ id: 'p-0', text: 'updated' }] } })
  const wrapper = mount(DocxSurface, { props: { workspaceId: 'ws-shared', ownerUserId: 19, filePath: 'plan.docx', documentModel } })
  try {
    await wrapper.get('.blk-view').trigger('dblclick')
    await wrapper.get('textarea').setValue('updated')
    await wrapper.get('.blk-ops .btn-primary').trigger('click')
    await flushPromises()
    expect(dispatchCommand).toHaveBeenCalledWith('docx.apply_edits', expect.objectContaining({
      workspaceId: 'ws-shared', ownerUserId: 19, path: 'plan.docx', version: 'v1',
    }))

    await wrapper.setProps({ readOnly: true })
    expect(wrapper.find('.blk-edit-btn').exists()).toBe(false)
    await wrapper.get('.blk-view').trigger('dblclick')
    expect(wrapper.find('textarea').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})
