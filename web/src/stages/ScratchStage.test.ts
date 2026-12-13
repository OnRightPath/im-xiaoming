// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ScratchStage from './ScratchStage.vue'
import { useScratchStore } from '@/stores/scratchStore'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ seq: 1, turns: [] }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('ScratchStage unsent draft preservation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    dispatchCommandMock.mockReset()
    dispatchCommandMock.mockResolvedValue({
      scratch: { id: 'sc-1', content: 'saved', status: 'open', createdAt: '', updatedAt: '' },
    })
  })

  it('keeps unsent input text across unmount and remount', async () => {
    const first = mount(ScratchStage)
    const input1 = first.find('textarea.sc-input')
    await input1.setValue('写到一半的草稿\n第二行')
    first.unmount()

    const second = mount(ScratchStage)
    const input2 = second.find('textarea.sc-input')
    expect((input2.element as HTMLTextAreaElement).value).toBe('写到一半的草稿\n第二行')
    second.unmount()
  })

  it('restores unsent input text if scratch.create fails', async () => {
    dispatchCommandMock.mockRejectedValueOnce(new Error('network error'))
    const wrapper = mount(ScratchStage)
    const scratch = useScratchStore()
    const input = wrapper.find('textarea.sc-input')
    await input.setValue('网络异常也不能丢的草稿')
    await wrapper.find('button.sc-send-btn').trigger('click')
    await flushPromises()

    expect(scratch.composerDraft).toBe('网络异常也不能丢的草稿')
    wrapper.unmount()
  })
})
