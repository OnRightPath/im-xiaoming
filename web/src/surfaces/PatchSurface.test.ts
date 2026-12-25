// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import PatchSurface from './PatchSurface.vue'

vi.mock('@/kernel/protocol', () => ({ dispatchCommand: vi.fn() }))
const review = { id: 'one', digest: 'hash', status: 'pending' as const, count: 1, expires: '2030-05-20T06:00:00Z' }
const props = { review, threadId: 'thread', turnId: 'turn', workspaceId: 'ws' }
const edits = [{ path: 'note.md', before: { text: 'before', mode: 420 }, after: { text: 'after', mode: 493 } }]
const dispatch = vi.mocked(dispatchCommand)
beforeEach(() => dispatch.mockReset())

it('displays the immutable preview and sends only the scope and review identity', async () => {
  dispatch.mockResolvedValueOnce({ review, edits }).mockResolvedValueOnce({ review: { ...review, status: 'applied' } })
  const wrapper = mount(PatchSurface, { props })
  expect(wrapper.get('.accept').attributes('disabled')).toBeDefined()
  await flushPromises()
  expect(wrapper.get('.del').text()).toContain('before')
  expect(wrapper.get('.add').text()).toContain('after')
  expect(wrapper.get('.filename').text()).toContain('644 → 755')
  await wrapper.get('.accept').trigger('click')
  await flushPromises()
  expect(dispatch).toHaveBeenLastCalledWith('workspace.patch', { workspaceId: 'ws', threadId: 'thread', turnId: 'turn', digest: 'hash', id: 'one', action: 'accept' })
  expect(wrapper.find('.accept').exists()).toBe(false)
  wrapper.unmount()
})

it('disables writeback on conflicts and ignores stale previews', async () => {
  let finish!: (v: unknown) => void
  dispatch.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    .mockResolvedValueOnce({ review: { ...review, id: 'two' }, conflict: true, edits: [{ ...edits[0], path: 'new.md' }] })
  const wrapper = mount(PatchSurface, { props })
  await wrapper.setProps({ review: { ...review, id: 'two' } })
  finish({ review, edits })
  await flushPromises()
  expect(wrapper.text()).not.toContain('note.md')
  expect(wrapper.text()).toContain('new.md')
  expect(wrapper.get('.accept').attributes('disabled')).toBeDefined()
  wrapper.unmount()
})

it('projects the same review after turn completion, including recovery and rollback', () => {
  const state = createEmptyState()
  const base = { threadId: 'thread', turnId: 'turn', workspaceId: 'ws', actorId: 'worker', ts: review.expires }
  const events = [
    { kind: 'turn.started', payload: {} },
    { kind: 'turn.patch', payload: review },
    { kind: 'turn.completed', payload: { status: 'done' } },
    { kind: 'turn.patch', payload: { ...review, status: 'applying' } },
    { kind: 'turn.patch', payload: { ...review, status: 'reverted' } },
  ] as const
  events.forEach((event, index) => reduceEvent(state, { ...base, id: String(index), seq: index + 1, ...event }))
  expect(state.turnsByThread.thread[0].patch?.status).toBe('reverted')
})

it('hides accept/reject/rollback controls in readOnly mode while keeping diff preview and ownerUserId passthrough', async () => {
  dispatch.mockResolvedValueOnce({ review, edits })
  const wrapper = mount(PatchSurface, { props: { ...props, readOnly: true, ownerUserId: 9 } })
  await flushPromises()
  expect(dispatch).toHaveBeenCalledWith('workspace.patch', {
    workspaceId: 'ws', threadId: 'thread', turnId: 'turn', digest: 'hash', id: 'one', action: 'preview', ownerUserId: 9,
  })
  expect(wrapper.get('.del').text()).toContain('before')
  expect(wrapper.get('.add').text()).toContain('after')
  expect(wrapper.find('footer').exists()).toBe(false)
  wrapper.unmount()
})
