// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import PermissionCard from './PermissionCard.vue'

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
  const payloads = [{}, permission, { requestId: permission.requestId, optionId: 'allow_once', project }]
  const base = { ...scope, workspaceId: 'ws', actorId: 'isolated-test', ts: '2026-05-20T06:00:00Z' }
  const kinds = ['turn.started', 'turn.permission.requested', 'turn.permission.resolved']
  kinds.forEach((kind, i) => reduceEvent(state, { ...base, id: String(i), seq: i + 1, kind, payload: payloads[i] }))
  expect(state.turnsByThread.thread[0].permissions?.[0]).toMatchObject({ status: 'approved', project })
})
