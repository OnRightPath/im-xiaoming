// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import PermissionCard from './PermissionCard.vue'
import DirectoryBar from './DirectoryBar.vue'

vi.mock('@/kernel/protocol', () => ({ dispatchCommand: vi.fn() }))
const dispatch = vi.mocked(dispatchCommand)
const options = ['allow_once', 'reject_once'].map(optionId => ({ optionId, name: optionId, kind: optionId }))
const target = { image: 'sha256:123456789abcdef', hosts: ['api.anthropic.com'], remote: 'test-vm' }
const permission = {
  requestId: 'id', title: 'Review', status: 'pending', kind: 'project.export', options,
  rawInput: { files: ['a.txt', 'b.ts', 'c.ts'], historyPairs: 1, target },
}
const scope = { threadId: 'thread', turnId: 'turn' }
const props = { ...scope, permission }
beforeEach(() => dispatch.mockReset())

it('merges only the previewed version and revokes the current directory grant', async () => {
  const access = { id: 'grant', agent: 'isolated-test', share: 'demo', tree: 'abcd1234' }
  const wrapper = mount(DirectoryBar, { props: { threadId: 'thread', access, running: false } })
  const dialog = wrapper.get('dialog').element as HTMLDialogElement
  dialog.showModal = vi.fn()
  dialog.close = vi.fn()
  const binding = { threadId: 'thread', accessId: access.id }
  dispatch.mockResolvedValueOnce({ preview: { version: 'approved', files: ['a.ts'], diff: '+hello' } })
  await wrapper.get('.directory-bar > button').trigger('click')
  await flushPromises()
  expect(dispatch).toHaveBeenCalledWith('thread.directory.preview', binding)
  expect(dialog.showModal).toHaveBeenCalledOnce()
  expect(wrapper.get('pre').text()).toBe('+hello')
  await wrapper.get('dialog .btn-primary').trigger('click')
  await flushPromises()
  expect(dispatch).toHaveBeenCalledWith('thread.directory.merge', { ...binding, version: 'approved' })
  await wrapper.setProps({ running: true })
  const buttons = wrapper.findAll('.directory-bar > button')
  expect(buttons[0].attributes('disabled')).toBeDefined()
  await buttons[1].trigger('click')
  expect(dispatch).toHaveBeenLastCalledWith('thread.directory.revoke', binding)
  wrapper.unmount()
})

it('requires explicit consent for live edits and resets consent for a different request', async () => {
  const prompt = {
    ...permission, kind: 'project.access',
    rawInput: { target: { ...target, memoryMiB: 512 }, root: '/demo', trees: true },
    options: ['copy', 'direct', 'worktree'].map(optionId => ({ optionId, name: optionId, kind: optionId })),
  }
  const wrapper = mount(PermissionCard, { props: { ...scope, permission: prompt } })
  const actions = wrapper.findAll('.perm-actions button')
  expect(wrapper.text()).toContain('/demo')
  expect(wrapper.text()).toContain('.env')
  expect(actions[0].attributes('disabled')).toBeUndefined()
  expect(actions[1].attributes('disabled')).toBeDefined()
  expect(actions[2].attributes('disabled')).toBeDefined()
  await wrapper.get('input[type=checkbox]').setValue(true)
  await actions[1].trigger('click')
  expect(dispatch).toHaveBeenCalledWith('thread.permission.decide', { ...scope, requestId: 'id', optionId: 'direct' })
  await wrapper.setProps({ permission: { ...prompt, requestId: 'second' } })
  expect(actions[1].attributes('disabled')).toBeDefined()
  wrapper.unmount()
})

it('sends an explicit empty scope by default, including in empty workspaces', async () => {
  const w = mount(PermissionCard, { props })
  expect(w.text()).toContain('test-vm')
  expect(w.text()).toContain('api.anthropic.com')
  expect(w.text()).toContain('123456789abc')
  expect(w.findAll('input:checked')).toHaveLength(0)
  await w.setProps({ permission: { ...permission, rawInput: { ...permission.rawInput, files: [] } } })
  await w.get('.btn-primary').trigger('click')
  expect(dispatch).toHaveBeenCalledWith('thread.permission.decide', {
    ...scope, requestId: 'id', optionId: 'allow_once', project: { files: [], history: false },
  })
  w.unmount()
})

it('submits only selected files, resets on a new request and rejects without a project grant', async () => {
  const w = mount(PermissionCard, { props })
  await w.get('input[type=search]').setValue('.ts')
  await w.get('.project-filter button').trigger('click')
  await w.get('.project-export > label input').setValue(true)
  await w.get('.btn-primary').trigger('click')
  expect(dispatch).toHaveBeenCalledWith('thread.permission.decide', {
    ...scope, requestId: 'id', optionId: 'allow_once', project: { files: ['b.ts', 'c.ts'], history: true },
  })
  await flushPromises()
  await w.setProps({ permission: { ...permission, requestId: 'next' } })
  expect(w.findAll('input:checked')).toHaveLength(0)
  await w.get('.btn-danger').trigger('click')
  expect(dispatch).toHaveBeenLastCalledWith('thread.permission.decide', {
    ...scope, requestId: 'next', optionId: 'reject_once',
  })
  w.unmount()
})

it('projects the approved scope from the journal', () => {
  const state = createEmptyState()
  const project = { files: ['a.txt'], history: false }
  const base = { ...scope, workspaceId: 'ws', actorId: 'isolated-test', ts: '2026-05-20T06:00:00Z' }
  const events = [
    { kind: 'turn.started', payload: {} },
    { kind: 'turn.permission.requested', payload: permission },
    { kind: 'turn.permission.resolved', payload: { requestId: permission.requestId, optionId: 'allow_once', project } },
  ] as const
  events.forEach((event, index) => reduceEvent(state, { ...base, id: String(index), seq: index + 1, ...event }))
  expect(state.turnsByThread.thread[0].permissions?.[0]).toMatchObject({ status: 'approved', project })
})

it('shows sharer attribution, passes ownerUserId on decide, and blocks decisions in read-only mode', async () => {
  const wrapper = mount(PermissionCard, {
    props: {
      ...scope,
      ownerUserId: 1,
      shared: true,
      triggeredByName: 'Alice',
      permission: {
        requestId: 'req-shared',
        title: 'Run tests',
        status: 'pending',
        options,
      },
    },
  })
  try {
    expect(wrapper.text()).toContain('由 Alice 触发')
    await wrapper.get('.btn-primary').trigger('click')
    expect(dispatch).toHaveBeenCalledWith('thread.permission.decide', {
      ownerUserId: 1,
      ...scope,
      requestId: 'req-shared',
      optionId: 'allow_once',
    })
  } finally {
    wrapper.unmount()
  }

  const ro = mount(PermissionCard, {
    props: {
      ...scope,
      shared: true,
      triggeredByName: 'Alice',
      readOnly: true,
      permission: {
        requestId: 'req-ro',
        title: 'Run tests',
        status: 'pending',
        options,
      },
    },
  })
  try {
    expect(ro.text()).toContain('仅查看模式，无法审批')
    expect(ro.find('.perm-actions').exists()).toBe(false)
  } finally {
    ro.unmount()
  }
})
