// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import DiffSurface from './DiffSurface.vue'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

const mockStudio = reactive<{
  sessionEpoch: number
  activeWorkspace: { id: string; name: string } | null
  activeSnapshot: any
  activeThread: any
  activeOwnerUserId?: number
  activeWorkspaceOwnerUserId?: number
  isActiveCanvasReadOnly: boolean
  projected: { snapshots: any[] }
  activeSnapshots: any[]
}>({
  sessionEpoch: 1,
  activeWorkspace: { id: 'ws-shared', name: 'Family Repo' },
  activeSnapshot: null,
  activeThread: null,
  activeOwnerUserId: 12,
  activeWorkspaceOwnerUserId: 12,
  isActiveCanvasReadOnly: true,
  projected: { snapshots: [] },
  activeSnapshots: [],
})

vi.mock('@/stores/studio', () => ({ useStudioStore: () => mockStudio }))
vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: unknown[]) => apiGetMock(...args),
  dispatchCommand: (...args: unknown[]) => dispatchCommandMock(...args),
}))

describe('DiffSurface cross-tenant & read-only guards', () => {
  beforeEach(() => {
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset().mockResolvedValue({})
    mockStudio.sessionEpoch = 1
    mockStudio.activeWorkspace = { id: 'ws-shared', name: 'Family Repo' }
    mockStudio.activeSnapshot = null
    mockStudio.activeThread = null
    mockStudio.activeOwnerUserId = 12
    mockStudio.activeWorkspaceOwnerUserId = 12
    mockStudio.isActiveCanvasReadOnly = true
    mockStudio.projected.snapshots = []
    mockStudio.activeSnapshots = [
      { id: 'snap-1', workspaceId: 'ws-shared', beforeOid: 'aaa1111', afterOid: 'bbb2222', label: 'turn 1', changedFiles: ['README.md'], createdAt: '' },
    ]
  })

  it('forwards ownerUserId on git status/diff and hides snapshot capture, commit, and rollback in read-only mode', async () => {
    apiGetMock.mockImplementation((url: string) => {
      if (url.startsWith('/api/query/git/status')) return Promise.resolve({ status: { branch: 'main', clean: false } })
      return Promise.resolve({ version: 'v1', files: ['README.md'], diff: '+hello\n-world' })
    })

    const wrapper = mount(DiffSurface)
    try {
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/git/status?workspaceId=ws-shared&ownerUserId=12',
        expect.anything(),
      )
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/git/diff?workspaceId=ws-shared&ownerUserId=12',
        expect.anything(),
      )
      expect(wrapper.find('.diff-card').text()).toContain('+hello')
      expect(wrapper.find('.commit-island').exists()).toBe(false)
      expect(wrapper.find('button[title="拍摄手动快照"]').exists()).toBe(false)

      mockStudio.activeSnapshot = mockStudio.activeSnapshots[0]
      await flushPromises()
      expect(wrapper.find('.snap-banner').exists()).toBe(true)
      expect(wrapper.find('.snap-banner button').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('skips git status and working-tree diff on thread-only shares until a snapshot is picked', async () => {
    mockStudio.activeWorkspace = { id: 'ws-shared', name: 'Private', threadOnlyShare: true } as any
    mockStudio.activeWorkspaceOwnerUserId = 12
    mockStudio.activeOwnerUserId = 12
    mockStudio.activeThread = { id: 'th-only', shareSource: 'thread' }
    apiGetMock.mockResolvedValueOnce({ version: 'v1', files: ['note.md'], diff: '+line' })

    const wrapper = mount(DiffSurface)
    try {
      await flushPromises()
      expect(apiGetMock).not.toHaveBeenCalled()
      expect(wrapper.find('.diff-card').exists()).toBe(false)

      mockStudio.activeSnapshot = mockStudio.activeSnapshots[0]
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledTimes(1)
      expect(apiGetMock).toHaveBeenCalledWith(
        '/api/query/git/diff?workspaceId=ws-shared&ownerUserId=12&threadId=th-only&from=aaa1111&to=bbb2222',
        expect.anything(),
      )
      expect(wrapper.find('.diff-card').text()).toContain('+line')
    } finally {
      wrapper.unmount()
    }
  })

  it('allows snapshot capture and commit with ownerUserId on collaborative shared workspaces', async () => {
    mockStudio.isActiveCanvasReadOnly = false
    apiGetMock.mockImplementation((url: string) => {
      if (url.startsWith('/api/query/git/status')) return Promise.resolve({ status: { branch: 'main', clean: false } })
      return Promise.resolve({ version: 'v1', files: ['README.md'], diff: '+collab' })
    })

    const wrapper = mount(DiffSurface)
    try {
      await flushPromises()
      expect(wrapper.find('.commit-island').exists()).toBe(true)
      expect(wrapper.find('button[title="拍摄手动快照"]').exists()).toBe(true)

      await wrapper.get('button[title="拍摄手动快照"]').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.snapshot.capture', {
        workspaceId: 'ws-shared',
        ownerUserId: 12,
        label: '手动检查点',
      })
    } finally {
      wrapper.unmount()
    }
  })
})
