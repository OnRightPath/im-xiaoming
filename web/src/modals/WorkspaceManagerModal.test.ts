// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as protocol from '@/kernel/protocol'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import WorkspaceManagerModal from './WorkspaceManagerModal.vue'

describe('WorkspaceManagerModal unified flat workspace manager', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  function seedStudio(role: 'admin' | 'user' = 'admin') {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role,
      disabled: false,
      workspaceRoot: '/home/alice/workspaces/alice',
      skillsRoot: '/home/alice/skills',
      allowedAgents: [],
      quotaLimit2h: 10,
      quotaLimitDay: 50,
    }

    const studio = useStudioStore()
    studio.kernelInfo = {
      defaultProjectRoot: '/home/alice/projects',
      workspaceRoot: '/home/alice/workspaces/alice',
    }
    studio.projected.workspaces = [
      {
        id: 'ws-default',
        name: '默认工作区',
        path: '/home/alice/workspaces/alice',
        archived: false,
        createdAt: '2026-12-01T00:00:00Z',
      },
      {
        id: 'ws-app',
        name: '核心应用',
        path: '/home/alice/projects/core-app',
        archived: false,
        createdAt: '2026-12-02T00:00:00Z',
      },
      {
        id: 'ws-empty',
        name: '空白实验',
        path: '/home/alice/projects/empty-lab',
        archived: false,
        createdAt: '2026-12-03T00:00:00Z',
      },
      {
        id: 'ws-hist',
        name: '历史笔记',
        path: '/home/alice/projects/history-notes',
        archived: false,
        createdAt: '2026-12-04T00:00:00Z',
      },
      {
        id: 'ws-arch',
        name: '旧版归档',
        path: '/home/alice/projects/legacy-arch',
        archived: true,
        createdAt: '2026-11-01T00:00:00Z',
      },
    ]
    studio.projected.threads = [
      {
        id: 'th-1',
        workspaceId: 'ws-app',
        title: '正在运行任务',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: true,
        queue: [],
        createdAt: '2026-12-10T00:00:00Z',
        updatedAt: '2026-12-13T10:00:00Z',
      },
      {
        id: 'th-2',
        workspaceId: 'ws-hist',
        title: '已归档历史讨论',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: true,
        running: false,
        queue: [],
        createdAt: '2026-11-10T00:00:00Z',
        updatedAt: '2026-11-12T00:00:00Z',
      },
    ]
    studio.activeWorkspaceId = 'ws-default'
    studio.workspaceModalTab = 'manage'
    return { auth, studio }
  }

  it('renders a single unified crystal sheet with 3 flat peer tabs and zero nested drawers', async () => {
    const { studio } = seedStudio()
    const filterSpy = vi.spyOn(studio, 'setRailFilterWorkspace').mockResolvedValue()
    const wrapper = mount(WorkspaceManagerModal)

    expect(wrapper.findAll('.crystal-island')).toHaveLength(1)
    expect(wrapper.findAll('.ws-tab')).toHaveLength(3)
    expect(wrapper.find('.ws-drawer').exists()).toBe(false)
    expect(wrapper.text()).toContain('仅含 1 条已归档对话')
    expect(wrapper.text()).toContain('无对话')

    // Running project floats to top in default 'recent' sort
    const names = wrapper.findAll('.ws-row-name').map((n) => n.text())
    expect(names[0]).toBe('核心应用')

    // Clicking a row switches to that workspace and closes modal
    await wrapper.findAll('.ws-row')[0].trigger('click')
    await flushPromises()
    expect(filterSpy).toHaveBeenCalledWith('ws-app')
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('supports inline rename and two-step inline remove without native prompt/confirm', async () => {
    const { studio } = seedStudio()
    const promptSpy = vi.spyOn(window, 'prompt')
    const confirmSpy = vi.spyOn(window, 'confirm')
    const renameSpy = vi.spyOn(studio, 'renameWorkspace').mockImplementation(async (id, next) => {
      const ws = studio.projected.workspaces.find((w) => w.id === id)
      if (ws) ws.name = next
      return true
    })
    const deleteSpy = vi.spyOn(studio, 'deleteWorkspace').mockImplementation(async (id) => {
      studio.projected.workspaces = studio.projected.workspaces.filter((w) => w.id !== id)
      return true
    })

    const wrapper = mount(WorkspaceManagerModal)

    // Inline rename on first row ('核心应用')
    await wrapper.findAll('.ws-act-btn')[0].trigger('click')
    const input = wrapper.find('.ws-rename-input')
    expect(input.exists()).toBe(true)
    await input.setValue('核心应用 V2')
    await input.trigger('keydown.enter')
    await flushPromises()

    expect(renameSpy).toHaveBeenCalledWith('ws-app', '核心应用 V2')
    expect(promptSpy).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('已重命名为「核心应用 V2」')

    // Two-step confirm remove on '空白实验'
    const emptyRow = wrapper.findAll('.ws-row').find((r) => r.text().includes('空白实验'))!
    const delBtn = emptyRow.find('.ws-del-btn')
    await delBtn.trigger('click')
    expect(deleteSpy).not.toHaveBeenCalled()
    expect(delBtn.text()).toContain('确认移除')

    await delBtn.trigger('click')
    await flushPromises()
    expect(deleteSpy).toHaveBeenCalledWith('ws-empty')
    expect(confirmSpy).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('guards archiving running projects, offers Undo toast on archive, and supports floating bulk dock', async () => {
    const { studio } = seedStudio()
    const archiveSpy = vi.spyOn(studio, 'setWorkspaceArchived').mockImplementation(async (id, archived) => {
      const ws = studio.projected.workspaces.find((w) => w.id === id)
      if (ws) ws.archived = archived
      return true
    })
    const batchSpy = vi.spyOn(studio, 'batchArchiveWorkspaces').mockImplementation(async (ids, archived) => {
      const set = new Set(ids)
      for (const w of studio.projected.workspaces) {
        if (set.has(w.id)) w.archived = archived
      }
      return true
    })

    const wrapper = mount(WorkspaceManagerModal)

    // Running project requires 2-step archive confirmation
    const runningRow = wrapper.findAll('.ws-row').find((r) => r.text().includes('核心应用'))!
    const runningArchBtn = runningRow.find('.ws-act-pill')
    await runningArchBtn.trigger('click')
    expect(archiveSpy).not.toHaveBeenCalled()
    expect(runningArchBtn.text()).toContain('运行中·确认归档')

    // Normal project archives immediately + shows Undo button
    const emptyRow = wrapper.findAll('.ws-row').find((r) => r.text().includes('空白实验'))!
    await emptyRow.find('.ws-act-pill').trigger('click')
    await flushPromises()
    expect(archiveSpy).toHaveBeenCalledWith('ws-empty', true)
    expect(wrapper.find('.ws-toast-undo').exists()).toBe(true)

    // Click Undo restores it
    await wrapper.find('.ws-toast-undo').trigger('click')
    await flushPromises()
    expect(archiveSpy).toHaveBeenLastCalledWith('ws-empty', false)

    // Switch to Idle view, select truly empty idle projects, and run batch archive via floating dock
    const filterPills = wrapper.findAll('.ws-filter-pill')
    await filterPills[1].trigger('click') // Idle view
    await wrapper.find('.ws-idle-pick-btn').trigger('click')
    expect(wrapper.find('.ws-bulk-dock').exists()).toBe(true)
    expect(wrapper.find('.ws-dock-count').text()).toContain('已选 1 项')

    await wrapper.find('.ws-dock-primary').trigger('click')
    await flushPromises()
    expect(batchSpy).toHaveBeenCalledWith(['ws-empty'], true)
    wrapper.unmount()
  })

  it('supports flat directory browser with unified path bar, aligned status slot, inline alias, and batch mount', async () => {
    const { studio } = seedStudio('admin')
    studio.workspaceModalTab = 'mount'

    const apiGetSpy = vi.spyOn(protocol, 'apiGet').mockImplementation(async (url: string) => {
      if (url === '/api/query/host-dirs') {
        return {
          base: '/home/alice/projects',
          parent: '/home/alice',
          root: '',
          dirs: [
            { name: 'alpha', path: '/home/alice/projects/alpha', isGit: true },
            { name: 'beta', path: '/home/alice/projects/beta', isGit: false },
            { name: 'core-app', path: '/home/alice/projects/core-app', isGit: true },
          ],
        }
      }
      if (url.includes('alpha')) {
        return {
          base: '/home/alice/projects/alpha',
          parent: '/home/alice/projects',
          root: '',
          dirs: [{ name: 'subpkg', path: '/home/alice/projects/alpha/subpkg', isGit: false }],
        }
      }
      return { base: '/home/alice/projects', parent: '/home/alice', root: '', dirs: [] }
    })

    const cmdSpy = vi.spyOn(protocol, 'dispatchCommand').mockResolvedValue({ id: 'ws-new' })
    const selectSpy = vi.spyOn(studio, 'selectWorkspace').mockResolvedValue()

    const wrapper = mount(WorkspaceManagerModal)
    await flushPromises()

    // No redundant browse/manual tab switcher inside mount pane
    expect(wrapper.find('.ws-mode-switch').exists()).toBe(false)
    expect(apiGetSpy).toHaveBeenCalledWith('/api/query/host-dirs')
    const dirRows = wrapper.findAll('.dir-row')
    expect(dirRows).toHaveLength(3)
    // Every row renders a fixed leading status slot so folder icons stay aligned
    expect(wrapper.findAll('.dir-lead-slot')).toHaveLength(3)

    // Inline path bar edit navigates directly
    await wrapper.find('button[aria-label="手动输入路径"]').trigger('click')
    const pathInput = wrapper.find('.dir-path-input')
    expect(pathInput.exists()).toBe(true)
    await pathInput.setValue('/home/alice/projects/alpha')
    await pathInput.trigger('keydown.enter')
    await flushPromises()
    expect(apiGetSpy).toHaveBeenCalledWith('/api/query/host-dirs?path=%2Fhome%2Falice%2Fprojects%2Falpha')
    expect(wrapper.findAll('.dir-row')).toHaveLength(1)

    // Select 'subpkg' (does NOT auto-close!), customize display name inline in footer, then submit
    await wrapper.find('.dir-row').trigger('click')
    expect(wrapper.emitted('close')).toBeUndefined()
    await wrapper.find('#ws-mount-alias').setValue('自定义子包')
    await wrapper.find('.ws-pane-foot .btn-primary').trigger('click')
    await flushPromises()

    expect(cmdSpy).toHaveBeenCalledWith('workspace.register', {
      name: '自定义子包',
      path: '/home/alice/projects/alpha/subpkg',
      createNew: false,
    })
    expect(selectSpy).toHaveBeenCalledWith('ws-new')
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('detects path collisions in create tab and omits duplicate root presets in inline parent picker', async () => {
    const { studio } = seedStudio('admin')
    studio.workspaceModalTab = 'create'
    const filterSpy = vi.spyOn(studio, 'setRailFilterWorkspace').mockResolvedValue()
    const cmdSpy = vi.spyOn(protocol, 'dispatchCommand')
    vi.spyOn(protocol, 'apiGet').mockResolvedValue({
      base: '/home/alice/projects',
      parent: '/home/alice',
      root: '',
      dirs: [],
    })

    const wrapper = mount(WorkspaceManagerModal)
    await flushPromises()

    // Expanding parent browser must NOT duplicate preset chips
    await wrapper.find('.ws-browse-btn').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.dir-preset-chip')).toHaveLength(0)

    await wrapper.find('#ws-create-name').setValue('core-app')
    expect(wrapper.text()).toContain('该路径已挂载为活跃项目「核心应用」')
    expect(wrapper.find('.ws-pane-foot .btn-primary').text()).toContain('打开已有项目')

    await wrapper.find('.ws-pane-foot .btn-primary').trigger('click')
    await flushPromises()
    expect(cmdSpy).not.toHaveBeenCalled()
    expect(filterSpy).toHaveBeenCalledWith('ws-app')
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('updates railFilterWorkspaceId when archiving the currently filtered workspace', async () => {
    const { studio } = seedStudio('admin')
    studio.railFilterWorkspaceId = 'ws-empty'
    studio.activeWorkspaceId = 'ws-empty'
    vi.spyOn(protocol, 'dispatchCommand').mockResolvedValue({ ok: true })

    const ok = await studio.setWorkspaceArchived('ws-empty', true)
    await flushPromises()

    expect(ok).toBe(true)
    expect(studio.railFilterWorkspaceId).toBe('ws-default')
  })
})
