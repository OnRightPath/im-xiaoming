import { useStudioStore } from '@/stores/studio'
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

describe('scratch organization', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    dispatchCommandMock.mockReset()
  })

  it('searches collapsed history and restores a deleted item with its source', async () => {
    const scratch = useScratchStore()
    const old = { id: 's', content: '参考', status: 'promoted', sourceKind: 'file', sourceRef: 'guide.md', createdAt: '', updatedAt: '' }
    const studio = useStudioStore()
    studio.projected.scratches = [old]
    const wrapper = mount(ScratchStage)
    expect(wrapper.find('.sc-card').exists()).toBe(false)
    await wrapper.get('.sc-search').setValue('guide')
    expect(wrapper.get('.sc-card').text()).toContain('参考')
    await wrapper.get('.more').trigger('click')
    await wrapper.get('.danger').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('scratch.delete', { id: 's' })
    await scratch.undo()
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('scratch.create', old)
    wrapper.unmount()
  })

  it('leaves Enter for newlines and submits on Ctrl+Enter outside IME composition', async () => {
    const wrapper = mount(ScratchStage)
    const input = wrapper.get('.sc-input')
    await input.setValue('想法')
    await input.trigger('keydown', { key: 'Enter' })
    await input.trigger('keydown', { key: 'Enter', ctrlKey: true, isComposing: true })
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    dispatchCommandMock.mockResolvedValueOnce({ scratch: { id: 's' } })
    await input.trigger('keydown', { key: 'Enter', ctrlKey: true })
    expect(dispatchCommandMock).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('retains a failed direct send and promotes only after acceptance', async () => {
    const studio = useStudioStore()
    const item = { id: 's', content: 'note', status: 'open', createdAt: '', updatedAt: '' }
    studio.projected.scratches = [item]
    const send = vi.spyOn(studio, 'sendMessage').mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce()
    const scratch = useScratchStore()
    await scratch.promoteToDialogue(item, true)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    await scratch.promoteToDialogue(item, true)
    expect(send).toHaveBeenCalledTimes(2)
    expect(dispatchCommandMock).toHaveBeenCalledExactlyOnceWith('scratch.update', { id: 's', status: 'promoted' })
  })
})
