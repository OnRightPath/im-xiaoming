// @vitest-environment jsdom
import { flushPromises, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import WhiteboardStage from './WhiteboardStage.vue'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  dispatchCommand: vi.fn(),
}))

it('keeps early and failed follow-ups, and preserves typing while sending', async () => {
  setActivePinia(createPinia())
  useStageStore().openWhiteboard({ quote: 'seed' })
  const studio = useStudioStore()
  let created!: (id: string) => void
  vi.spyOn(studio, 'createThread').mockImplementation(() => new Promise(resolve => { created = resolve }))
  const send = vi.mocked(dispatchCommand)
  send.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('offline'))
  const wrapper = shallowMount(WhiteboardStage)
  const input = wrapper.get('textarea')
  await input.setValue('question')
  await input.trigger('keydown', { key: 'Enter' })
  expect(send).not.toHaveBeenCalled()
  expect(input.element.value).toBe('question')
  created('thread')
  await flushPromises()
  await wrapper.get('.wb-send-btn').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('question')
  expect(studio.lastError).toBe('offline')
  let done!: (data: unknown) => void
  send.mockImplementationOnce(() => new Promise(resolve => { done = resolve }))
  await wrapper.get('.wb-send-btn').trigger('click')
  await input.trigger('keydown', { key: 'Enter' })
  await input.setValue('another')
  done({})
  await flushPromises()
  expect(send).toHaveBeenCalledTimes(3)
  expect(input.element.value).toBe('another')
  wrapper.unmount()
})
