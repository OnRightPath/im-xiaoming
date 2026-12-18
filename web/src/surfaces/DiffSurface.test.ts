// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import DiffSurface from './DiffSurface.vue'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  apiGet: vi.fn(), dispatchCommand: vi.fn(),
}))

it('isolates snapshots and ignores late diffs and commits from the previous workspace', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  studio.projected.workspaces = ['a', 'b'].map(id => ({ id, name: id, path: '/' + id, createdAt: '' }))
  studio.activeWorkspaceId = 'a'
  studio.projected.snapshots = [{ id: 's', label: 'only-a', workspaceId: 'a', beforeOid: 'old', afterOid: 'new' } as any]
  studio.activeSnapshot = studio.projected.snapshots[0]
  let finish!: (data: unknown) => void
  vi.mocked(apiGet).mockImplementation(async url => {
    if (url.includes('status')) return { status: {} }
    if (url.includes('workspaceId=a')) return new Promise(resolve => { finish = resolve })
    return { diff: '+right', version: 'preview-b' }
  })
  const wrapper = mount(DiffSurface)
  await flushPromises()
  studio.activeWorkspaceId = 'b'
  await flushPromises()
  finish({ diff: '+wrong' })
  await flushPromises()
  expect(wrapper.text()).toContain('+right')
  expect(wrapper.text()).not.toContain('+wrong')
  expect(wrapper.find('.snap-banner').exists()).toBe(false)
  await wrapper.get('.snap-trigger').trigger('click')
  expect(wrapper.text()).not.toContain('only-a')
  let commit!: (data: unknown) => void
  vi.mocked(dispatchCommand).mockImplementation(() => new Promise(resolve => { commit = resolve }))
  const input = wrapper.get('.commit-input')
  await input.setValue('first')
  await input.trigger('keydown', { key: 'Enter' })
  await input.trigger('keydown', { key: 'Enter' })
  expect(dispatchCommand).toHaveBeenCalledTimes(1)
  expect(dispatchCommand).toHaveBeenCalledWith('workspace.git.commit', {workspaceId: 'b', message: 'first', version: 'preview-b'})
  await input.setValue('new draft')
  commit({ oid: 'ok' })
  await flushPromises()
  expect((input.element as HTMLInputElement).value).toBe('new draft')
  wrapper.unmount()
})

it('requires an explicit file selection for shared snapshots', async () => {
  vi.clearAllMocks()
  setActivePinia(createPinia())
  const studio = useStudioStore()
  studio.projected.workspaces = [{ id: 'ws', name: 'Workspace', path: '/ws', createdAt: '' }]
  studio.activeWorkspaceId = 'ws'
  studio.projected.snapshots = [{ id: 'snap', workspaceId: 'ws', directoryKey: 'key', beforeOid: 'old', afterOid: 'new' } as any]
  studio.activeSnapshot = studio.projected.snapshots[0]
  vi.mocked(apiGet).mockResolvedValue({ status: {}, files: ['main', 'notes'] })
  vi.mocked(dispatchCommand).mockResolvedValue({ ok: true })
  const wrapper = mount(DiffSurface)
  await flushPromises()
  const action = wrapper.get('.snap-banner button')
  expect(action.attributes('disabled')).toBeDefined()
  expect(wrapper.findAll('.restore-files input:checked')).toHaveLength(0)
  await wrapper.get('.restore-files input').setValue(true)
  await action.trigger('click')
  expect(dispatchCommand).toHaveBeenCalledWith('workspace.snapshot.restore', {
    workspaceId: 'ws', snapshotId: 'snap', targetOid: 'old', wholeWorkspace: false, files: ['main'],
  })
  wrapper.unmount()
})
