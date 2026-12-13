// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import DocxSurface from './DocxSurface.vue'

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
