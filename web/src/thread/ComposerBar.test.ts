import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { apiGet, apiPostForm, dispatchCommand } from '@/kernel/protocol'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import ComposerBar from './ComposerBar.vue'

vi.mock('@/kernel/protocol', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/kernel/protocol')>(),
  dispatchCommand: vi.fn(),
  apiPostForm: vi.fn(),
  apiGet: vi.fn(),
}))

it('expands the compact composer for file drags and attaches dropped files', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  studio.projected.workspaces = [{ id: 'ws', name: 'ws', path: '/', createdAt: '' }]
  const wrapper = shallowMount(ComposerBar, { global: { plugins: [pinia] } })
  try {
    const card = wrapper.get('.composer-card')
    const input = wrapper.get('textarea')
    await input.trigger('dragover', { dataTransfer: { types: ['text/plain'], files: [] } })
    expect(card.classes()).toContain('can-compact')
    const dataTransfer = { types: ['Files'], files: [] as File[], dropEffect: 'none' }
    await input.trigger('dragover', { dataTransfer })
    expect(dataTransfer.dropEffect).toBe('copy')
    expect(card.classes()).not.toContain('can-compact')
    await card.trigger('dragleave')
    expect(card.classes()).toContain('can-compact')
    await card.trigger('dragenter', { dataTransfer })
    dataTransfer.files = [new File(['a'], 'a.txt'), new File(['b'], 'b.txt')]
    vi.mocked(apiPostForm).mockResolvedValueOnce({
      uploaded: dataTransfer.files.map(({ name, size }) => ({ name, size, path: 'uploads/' + name })),
    })
    await input.trigger('drop', { dataTransfer })
    await flushPromises()
    expect(vi.mocked(apiPostForm).mock.calls[0][1].getAll('files')).toHaveLength(2)
    expect(wrapper.findAll('.attach-chip')).toHaveLength(2)
    expect(card.classes()).not.toContain('dragging-files')
    expect(card.classes()).not.toContain('can-compact')
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('previews explicit agenda requests without sending a message or creating an item', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  const wrapper = shallowMount(ComposerBar, { global: { plugins: [pinia] } })
  try {
    const send = vi.spyOn(studio, 'sendMessage').mockResolvedValue()
    await wrapper.get('textarea').setValue('/日程 明天下午三点提醒我开会')
    await wrapper.get('.send-btn').trigger('click')
    expect(send).not.toHaveBeenCalled()
    expect(useStageStore().activeSpoke).toBe('schedule')
    expect(useStageStore().scheduleSeed?.text).toBe('明天下午三点提醒我开会')
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('keeps the first draft if creating the thread fails', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.railFilterWorkspaceId = 'ws'
  vi.mocked(dispatchCommand).mockRejectedValueOnce(new Error('offline'))
  const wrapper = shallowMount(ComposerBar, { global: { plugins: [pinia] } })
  try {
    const input = wrapper.get('textarea')
    await input.setValue('my draft')
    await wrapper.get('.send-btn').trigger('click')
    await flushPromises()
    expect(dispatchCommand).toHaveBeenCalledWith('thread.create', expect.anything())
    expect(studio.activeThreadId).toBe('')
    expect(input.element.value).toBe('my draft')
    expect(wrapper.get('.composer-foot').isVisible()).toBe(true)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('keeps a real desktop input while idle and expands for drafts, menus and mobile', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  const wrapper = shallowMount(ComposerBar, { global: { plugins: [pinia] } })
  try {
    const input = wrapper.get('textarea')
    const card = wrapper.get('.composer-card')
    expect(card.classes()).toContain('can-compact')
    expect(input.isVisible()).toBe(true)
    await input.setValue('接下来')
    expect(card.classes()).not.toContain('can-compact')
    await input.setValue('')
    expect(card.classes()).toContain('can-compact')
    await wrapper.get('.usage-trigger').trigger('click')
    expect(card.classes()).not.toContain('can-compact')
    await wrapper.get('.usage-trigger').trigger('click')
    expect(card.classes()).toContain('can-compact')
    studio.isMobile = true
    await flushPromises()
    expect(card.classes()).not.toContain('can-compact')
    expect(wrapper.get('.mobile-foot').isVisible()).toBe(true)
    expect(wrapper.get('textarea').element).toBe(input.element)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('keeps Stop accessible in one line, expands for queued messages and stays visible after completion', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  studio.projected.threads = [{
    id: 't', workspaceId: 'w', kind: 'direct', title: '问答', agentId: '', model: '',
    thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
    running: true, queue: [], updatedAt: '', createdAt: '',
  }]
  studio.activeThreadId = 't'
  const wrapper = shallowMount(ComposerBar, { global: { plugins: [pinia] } })
  try {
    const card = wrapper.get('.composer-card')
    expect(card.classes()).toContain('can-compact')
    expect(wrapper.get('.stop-btn').isVisible()).toBe(true)
    studio.projected.threads[0].queue = [{ id: 'q', content: '再问' }]
    await flushPromises()
    expect(card.classes()).not.toContain('can-compact')
    studio.projected.threads[0].queue = []
    studio.projected.threads[0].running = false
    await flushPromises()
    expect(card.classes()).toContain('can-compact')
    expect(wrapper.get('textarea').isVisible()).toBe(true)
    expect(wrapper.find('.stop-btn').exists()).toBe(false)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('keeps the members menu above the expanding field and stops observing when it closes', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  studio.projected.threads = [{
    id: 't', workspaceId: 'w', kind: 'group', groupMembers: ['a'], title: '', agentId: '', model: '',
    thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
    running: false, queue: [], updatedAt: '', createdAt: '',
  }]
  studio.activeThreadId = 't'
  const observe = vi.fn()
  const disconnect = vi.fn()
  let resize!: () => void
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback }
    observe = observe
    disconnect = disconnect
  })
  const wrapper = shallowMount(ComposerBar, {
    global: { plugins: [pinia], stubs: { QuickTools: false, teleport: false } },
  })
  try {
    const card = wrapper.get('.composer-card').element
    const rect = vi.spyOn(card, 'getBoundingClientRect')
    rect.mockReturnValue(new DOMRect(50, 620, 480, 50))
    await wrapper.get('.pick-members').trigger('click')
    expect(observe).toHaveBeenCalledWith(card)
    const menu = () => document.querySelector<HTMLElement>('.nearby')!
    expect(menu().style.bottom).toBe(innerHeight - 620 + 10 + 'px')
    rect.mockReturnValue(new DOMRect(50, 582, 480, 88))
    resize()
    await flushPromises()
    expect(menu().style.bottom).toBe(innerHeight - 582 + 10 + 'px')
    await wrapper.get('.pick-members').trigger('click')
    expect(disconnect).toHaveBeenCalledOnce()
  } finally {
    wrapper.unmount()
    studio.shutdown()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  }
})

function setupDraft(mobile = false) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = mobile
  studio.projected.scratches = [
    { id: 's', status: 'open', content: '暂存内容', createdAt: '', updatedAt: '' },
    { id: 'old', status: 'archived', content: '旧稿', createdAt: '', updatedAt: '' },
    { id: 'long', status: 'open', title: '长稿', content: '保留全部内容'.repeat(110), createdAt: '', updatedAt: '' },
  ]
  const wrapper = shallowMount(ComposerBar, {
    attachTo: document.body,
    global: {
      plugins: [pinia],
      stubs: {
        QuickTools: false,
        DraftComposer: false,
        ScratchEditor: false,
        ComposerPopovers: false,
        UsageMenu: false,
        teleport: false,
      },
    },
  })
  const chat = wrapper.get<HTMLTextAreaElement>('.composer-input')
  const click = (selector: string) => wrapper.get(selector).trigger('click', { detail: 1 })
  const openDraft = async () => {
    if (studio.isMobile) {
      await click('.mobile-plus-btn')
      await vi.dynamicImportSettled()
      await flushPromises()
      await click('.mobile-draft-tile')
    } else {
      await click('.pick-idea')
    }
  }
  const cmd = vi.mocked(dispatchCommand).mockReset()
  return {
    wrapper, chat, click, openDraft, cmd, studio,
    close() {
      wrapper.unmount()
      studio.shutdown()
    },
  }
}

it('restores separate conversation input and caret across thread switches', async () => {
  const { chat, studio, close } = setupDraft()
  try {
    studio.activeThreadId = 'a'
    await chat.setValue('第一段')
    chat.element.setSelectionRange(1, 1)
    studio.activeThreadId = 'b'
    await flushPromises()
    expect(chat.element.value).toBe('')
    await chat.setValue('第二段')
    studio.activeThreadId = 'a'
    await flushPromises()
    expect(chat.element.value).toBe('第一段')
    expect(chat.element.selectionStart).toBe(1)
    studio.activeThreadId = 'b'
    await flushPromises()
    expect(chat.element.value).toBe('第二段')
  } finally { close() }
})

it.each([true, false])('inserts at the chat caret without consuming a draft, mobile=%s', async mobile => {
  const { chat, wrapper, openDraft, click, cmd, close } = setupDraft(mobile)
  try {
    await chat.setValue('前后')
    chat.element.setSelectionRange(1, 1)
    await openDraft()
    expect(chat.isVisible()).toBe(true)
    expect(wrapper.findAll('.draft-row')).toHaveLength(2)
    await click('.draft-row')
    expect(chat.element.value).toBe('前暂存内容后')
    expect(chat.element.selectionStart).toBe(5)
    expect(document.activeElement).toBe(chat.element)
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it('keeps the drawer open for multiple appends, marks drafts only after successful retry', async () => {
  const { chat, wrapper, openDraft, click, cmd, studio, close } = setupDraft()
  try {
    studio.activeThreadId = 'thread'
    await chat.setValue('手写')
    await openDraft()
    await click('.draft-append')
    await wrapper.findAll('.draft-append')[1].trigger('click')
    const text = '手写\n\n暂存内容\n\n长稿\n\n' + '保留全部内容'.repeat(110)
    expect(chat.element.value).toBe(text)
    expect(cmd).not.toHaveBeenCalled()
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.send-btn')
    await flushPromises()
    expect(cmd).toHaveBeenCalledTimes(1)
    expect(chat.element.value).toBe(text)
    cmd.mockResolvedValueOnce({ queued: true })
    await click('.send-btn')
    await flushPromises()
    expect(cmd).toHaveBeenCalledWith('scratch.update', { id: 'long', status: 'promoted' })
    expect(cmd).toHaveBeenCalledWith('scratch.update', { id: 's', status: 'promoted' })
  } finally { close() }
})

it('keeps removed or changed originals pending', async () => {
  const { chat, openDraft, click, cmd, studio, close } = setupDraft()
  try {
    studio.activeThreadId = 'thread'
    await openDraft()
    await click('.draft-row')
    await chat.setValue('')
    await chat.setValue('暂存内容')
    cmd.mockResolvedValueOnce({ queued: false })
    await click('.send-btn')
    await flushPromises()
    expect(cmd).toHaveBeenCalledTimes(1)
  } finally { close() }
})

it('does not restore a sent message on a failed status write', async () => {
  const { chat, openDraft, click, cmd, studio, close } = setupDraft()
  try {
    studio.activeThreadId = 'thread'
    await openDraft()
    await click('.draft-row')
    cmd.mockResolvedValueOnce({ queued: false }).mockRejectedValueOnce(new Error('offline'))
    await click('.send-btn')
    await flushPromises()
    expect(cmd).toHaveBeenCalledTimes(2)
    expect(chat.element.value).toBe('')
    expect(studio.lastError).toContain('随记状态')
  } finally { close() }
})

it.each([true, false])('stashes in one click, preserves input on failure and merges undo, mobile=%s', async mobile => {
  const { chat, wrapper, click, cmd, close } = setupDraft(mobile)
  try {
    await chat.setValue('待办')
    expect(wrapper.get('.stash-chat').text()).toBe('记入随记')
    expect(wrapper.find('.compact-tools .pick-idea').exists()).toBe(false)
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.stash-chat')
    await flushPromises()
    expect(chat.element.value).toBe('待办')
    cmd.mockResolvedValueOnce({ scratch: { id: 'new' } })
    await click('.stash-chat')
    await flushPromises()
    expect(chat.element.value).toBe('')
    expect(document.activeElement).toBe(chat.element)
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    await chat.setValue('新内容')
    await useScratchStore().undo()
    expect(chat.element.value).toBe('待办\n\n新内容')
    expect(cmd).toHaveBeenLastCalledWith('scratch.delete', { id: 'new' })
  } finally { close() }
})

it('does not clear edits typed during a pending save', async () => {
  const { chat, click, cmd, close } = setupDraft()
  try {
    await chat.setValue('先记下')
    cmd.mockResolvedValueOnce({ scratch: { id: 'new' } })
    const save = click('.stash-chat')
    await chat.setValue('继续写')
    await save
    await flushPromises()
    expect(chat.element.value).toBe('继续写')
  } finally { close() }
})

it('edits in place and keeps unsaved changes after failure', async () => {
  const { wrapper, chat, openDraft, click, cmd, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await openDraft()
    await click('.draft-edit')
    const edit = wrapper.get('.scratch-edit textarea')
    await edit.setValue('修改')
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.scratch-edit .btn-primary')
    await flushPromises()
    expect(useScratchStore().edits.s.content).toBe('修改')
    await click('.scratch-edit .btn-primary')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('scratch.update', { id: 's', content: '修改' })
    expect(chat.element.value).toBe('对话')
    expect(wrapper.find('.scratch-edit').exists()).toBe(false)
  } finally { close() }
})

it('brings full drafts from the scratch page into chat without truncation or promotion', async () => {
  const { chat, click, cmd, studio, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await click('.pick-idea')
    await click('.all-drafts')
    const item = studio.projected.scratches[2]
    await useScratchStore().promoteToDialogue(item)
    await flushPromises()
    expect(chat.element.value).toBe('对话\n\n长稿\n\n' + item.content)
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it('dismisses on outside press, Escape or thread switch, excluding IME composition', async () => {
  const { wrapper, chat, openDraft, studio, close } = setupDraft()
  try {
    await openDraft()
    await chat.trigger('keydown', { key: 'Escape', isComposing: true })
    expect(wrapper.find('.draft-preview').exists()).toBe(true)
    await chat.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    await openDraft()
    document.body.dispatchEvent(new Event('pointerdown'))
    await flushPromises()
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    await openDraft()
    studio.activeThreadId = 't2'
    await flushPromises()
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
  } finally { close() }
})

it('keeps composer focus on blank card clicks, toolbar gaps, disabled send and right-side buttons without blocking textarea input', async () => {
  const { wrapper, chat, cmd, close } = setupDraft()
  try {
    const press = (target: Element, type: 'pointerdown' | 'mousedown') => {
      const ev = new MouseEvent(type, { bubbles: true, cancelable: true, button: 0 })
      target.dispatchEvent(ev)
      return ev
    }
    const card = wrapper.get('.composer-card').element
    const footLeft = wrapper.get('.foot-left').element
    const footRight = wrapper.get('.foot-right').element
    const sendBtn = wrapper.get('.send-btn').element
    const usageBtn = wrapper.get('.usage-trigger').element

    // Clicking blank card while idle focuses the chat textarea instead of staying blurred.
    expect(document.activeElement).not.toBe(chat.element)
    expect(press(card, 'pointerdown').defaultPrevented).toBe(true)
    expect(press(card, 'mousedown').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(chat.element)

    // Clicking blank areas, button gaps, or disabled send never blurs the textarea or opens draft mode.
    for (const target of [card, footLeft, footRight, sendBtn]) {
      expect(press(target, 'pointerdown').defaultPrevented).toBe(true)
      expect(press(target, 'mousedown').defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(chat.element)
    }

    // Pressing right-side enabled controls keeps focus inside the composer card.
    expect(press(usageBtn, 'pointerdown').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(usageBtn)
    // Clicking blank card again brings focus back to the chat textarea.
    expect(press(card, 'pointerdown').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(chat.element)

    // Pressing the textarea itself stays native so caret placement and selection work.
    expect(press(chat.element, 'pointerdown').defaultPrevented).toBe(false)
    expect(press(chat.element, 'mousedown').defaultPrevented).toBe(false)

    // Right-click does not intercept context menus.
    const rightClick = new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 2 })
    card.dispatchEvent(rightClick)
    expect(rightClick.defaultPrevented).toBe(false)
    expect(wrapper.find('.draft-input').exists()).toBe(false)
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it('restores chat focus when agent or model menus close via Escape', async () => {
  const { wrapper, chat, studio, click, close } = setupDraft()
  try {
    studio.agents = [{ id: 'codex', name: 'codex', backend: 'codex', enabled: true, defaultModel: 'm1', models: ['m1'] }]
    await flushPromises()
    await click('.agent-trigger')
    expect(wrapper.get('.composer-card').classes()).not.toContain('can-compact')
    ;(document.activeElement as HTMLElement | null)?.blur?.()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.activeElement).toBe(chat.element)
  } finally { close() }
})

it('stars default model and reasoning effort from the composer popover without clobbering active thread overrides', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  studio.agents = [
    {
      id: 'antigravity',
      name: 'Antigravity',
      backend: 'antigravity',
      enabled: true,
      defaultModel: 'gemini-4-neon',
      defaultEffort: 'high',
    },
    {
      id: 'codex',
      name: 'Codex',
      backend: 'codex',
      enabled: true,
      defaultModel: 'gpt-6',
      defaultEffort: 'xhigh',
    },
  ]
  studio.agentMetaById.antigravity = {
    agentId: 'antigravity',
    configOptions: [
      {
        id: 'model',
        name: 'Model',
        category: 'model',
        currentValue: 'gemini-4-neon',
        options: [
          { value: 'gemini-4-neon', name: 'Gemini 4 Neon' },
          { value: 'claude-opus', name: 'Claude Opus' },
        ],
      },
      {
        id: 'thought_level',
        name: 'Thought Level',
        category: 'thought_level',
        currentValue: 'high',
        options: [
          { value: 'low', name: '低' },
          { value: 'medium', name: '中' },
          { value: 'high', name: '高' },
          { value: 'xhigh', name: '极高' },
        ],
      },
    ],
  }
  studio.projected.threads = [{
    id: 't1',
    workspaceId: 'ws1',
    kind: 'direct',
    title: '对话',
    agentId: 'antigravity',
    model: 'gemini-4-neon',
    thinkingEffort: 'high',
    autoApprove: false,
    pinned: false,
    archived: false,
    running: false,
    queue: [],
    updatedAt: '',
    createdAt: '',
  }]
  studio.activeThreadId = 't1'

  const cmd = vi.mocked(dispatchCommand).mockReset()
  const wrapper = mount(ComposerBar, {
    attachTo: document.body,
    global: {
      plugins: [pinia],
      stubs: {
        AgentIcon: true,
        UsageMenu: true,
        QuickTools: true,
        ComposerQueueDock: true,
        ComposerSlashPalette: true,
      },
    },
  })
  try {
    await wrapper.get('.model-trigger').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()

    expect(wrapper.find(".fast-mode").exists()).toBe(false)
    studio.agentMetaById.antigravity!.configOptions!.push({
      id: "fast-mode", name: "Fast mode", currentValue: "off", options: [], category: "model_config",
    })
    await flushPromises()
    cmd.mockResolvedValueOnce({ seq: 0 })
    const fastSwitch = wrapper.get('.fast-mode[role="switch"]')
    expect(fastSwitch.attributes('aria-checked')).toBe('false')
    await fastSwitch.trigger('click')
    expect(cmd).toHaveBeenLastCalledWith("thread.update", { threadId: "t1", fastMode: "on" })

    // Initial starred state reflects agent defaults.
    const modelStars = () => wrapper.findAll('.model-star-btn')
    expect(modelStars()).toHaveLength(2)
    expect(modelStars()[0]!.attributes('aria-pressed')).toBe('true')
    expect(modelStars()[1]!.attributes('aria-pressed')).toBe('false')
    expect(wrapper.get('.effort-star-btn').attributes('aria-pressed')).toBe('true')
    expect(wrapper.findAll('.solar-tick')[2]!.classes()).toContain('is-default')

    // Starring Claude Opus sets it as default while keeping the active thread on Gemini 4 Neon and popover open.
    cmd.mockResolvedValueOnce({ ok: true, agentId: 'antigravity', defaultModel: 'claude-opus', defaultEffort: 'high' })
    await modelStars()[1]!.trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('user.agent_defaults.set', {
      agentId: 'antigravity',
      defaultModel: 'claude-opus',
    })
    expect(studio.agentById.get('antigravity')?.defaultModel).toBe('claude-opus')
    expect(studio.activeThread?.model).toBe('gemini-4-neon')
    expect(wrapper.find('.model-menu').exists()).toBe(true)
    expect(modelStars()[1]!.attributes('aria-pressed')).toBe('true')

    // Clicking the effort tick '极高' updates the active thread without changing the saved default effort.
    cmd.mockResolvedValueOnce({ ok: true })
    await wrapper.findAll('.solar-tick')[3]!.trigger('click')
    await flushPromises()
    expect(studio.activeThread?.thinkingEffort).toBe('xhigh')
    expect(studio.agentById.get('antigravity')?.defaultEffort).toBe('high')
    expect(wrapper.get('.effort-star-btn').attributes('aria-pressed')).toBe('false')

    // Clicking the effort header star pins '极高' as default effort.
    cmd.mockResolvedValueOnce({ ok: true, agentId: 'antigravity', defaultModel: 'claude-opus', defaultEffort: 'xhigh' })
    await wrapper.get('.effort-star-btn').trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('user.agent_defaults.set', {
      agentId: 'antigravity',
      defaultEffort: 'xhigh',
    })
    expect(studio.agentById.get('antigravity')?.defaultEffort).toBe('xhigh')
    expect(wrapper.get('.effort-star-btn').attributes('aria-pressed')).toBe('true')
    expect(wrapper.findAll('.solar-tick')[3]!.classes()).toContain('is-default')

    // Clicking the starred effort star again clears defaultEffort to ''.
    cmd.mockResolvedValueOnce({ ok: true, agentId: 'antigravity', defaultModel: 'claude-opus', defaultEffort: '' })
    await wrapper.get('.effort-star-btn').trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('user.agent_defaults.set', {
      agentId: 'antigravity',
      defaultEffort: '',
    })
    expect(wrapper.get('.effort-star-btn').attributes('aria-pressed')).toBe('false')
    expect(wrapper.find('.solar-tick-star').exists()).toBe(false)

    // Temporarily picking Gemini 4 Neon in the current thread does NOT overwrite the starred Claude Opus default;
    // creating a new thread still uses Claude Opus.
    cmd.mockResolvedValueOnce({ ok: true })
    await wrapper.findAll('.model-pick-btn')[0]!.trigger('click')
    await flushPromises()
    expect(studio.agentById.get('antigravity')?.defaultModel).toBe('claude-opus')

    cmd.mockResolvedValueOnce({
      seq: 20,
      thread: {
        id: 't2', workspaceId: 'ws1', kind: 'direct', title: '新对话',
        agentId: 'antigravity', model: 'claude-opus', thinkingEffort: '',
        autoApprove: false, pinned: false, archived: false, running: false,
        queue: [], updatedAt: '', createdAt: '',
      },
    })
    await studio.createThread({ workspaceId: 'ws1' })
    expect(cmd).toHaveBeenLastCalledWith('thread.create', expect.objectContaining({
      agentId: 'antigravity',
      model: 'claude-opus',
      thinkingEffort: '',
    }))

    // Switching agents applies the target agent's starred defaults.
    await wrapper.get('.agent-trigger').trigger('click')
    await flushPromises()
    cmd.mockResolvedValueOnce({ seq: 21 })
    await wrapper.findAll('.agent-opt')[1]!.trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('thread.update', expect.objectContaining({
      threadId: 't2',
      agentId: 'codex',
      model: 'gpt-6',
      thinkingEffort: 'xhigh',
    }))
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('selects native slash commands, preserves arguments and sends an exact command on Enter', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.agents = [{ id: 'a', name: 'Agent A', backend: 'acp', enabled: true }]
  studio.projected.threads = [{
    id: 'chat', workspaceId: 'ws', kind: 'direct', title: 'Chat', agentId: 'a', model: '',
    thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
    running: false, queue: [], updatedAt: '', createdAt: '',
  }]
  studio.activeThreadId = 'chat'
  const commands = [
    ...Array.from({ length: 12 }, (_, index) => ({ name: 'cmd' + index, description: 'help' })),
    { name: 'help', description: 'Show commands' },
    { name: 'project:review', description: 'Review changes', inputHint: 'file path' },
  ]
  const get = vi.mocked(apiGet).mockReset().mockResolvedValue({ meta: { agentId: 'a', commands } })
  const send = vi.spyOn(studio, 'sendMessage').mockResolvedValue()
  const wrapper = mount(ComposerBar, {
    global: { plugins: [pinia], stubs: { AccountQuotaStatus: true, QuickTools: true } },
  })
  try {
    await flushPromises()
    const input = wrapper.get('textarea')
    await input.setValue('/')
    await vi.dynamicImportSettled()
    await flushPromises()
    expect(get).toHaveBeenCalledWith(expect.stringContaining('threadId=chat'))
    expect(wrapper.findAll('.slash-row')).toHaveLength(15)
    await input.trigger('keydown', { key: 'ArrowUp' })
    expect(wrapper.get('.slash-row.active').text()).toContain('/btw')
    await input.trigger('keydown', { key: 'ArrowUp' })
    expect(wrapper.get('.slash-row.active').text()).toContain('/project:review')
    await input.trigger('keydown', { key: 'Tab' })
    expect(input.element.value).toBe('/project:review ')
    expect(wrapper.get('.slash-input-hint').text()).toBe('file path')
    expect(send).not.toHaveBeenCalled()
    await input.setValue('/project:review @a')
    expect(wrapper.find('.mention-crystal').exists()).toBe(false)
    expect(wrapper.find('.slash-input-hint').exists()).toBe(false)
    await input.trigger('keydown', { key: 'Enter' })
    expect(send).toHaveBeenCalledWith('/project:review @a', false)
    await input.setValue('/help')
    expect(wrapper.get('.slash-row.active').text()).toContain('/help')
    await input.trigger('keydown', { key: 'Enter' })
    expect(send).toHaveBeenLastCalledWith('/help', false)
    await input.setValue('/rev')
    await wrapper.get('.slash-row').trigger('click')
    expect(input.element.value).toBe('/project:review ')
    await input.setValue('/tmp/file.go')
    expect(wrapper.find('.slash-crystal').exists()).toBe(false)
    expect(send).toHaveBeenCalledTimes(2)
    get.mockResolvedValue({ meta: { agentId: 'a', commands: [] } })
    await input.setValue('/')
    await flushPromises()
    // Even with 0 remote commands, builtin /btw remains reachable in the slash palette
    expect(wrapper.find('.slash-crystal').exists()).toBe(true)
    expect(wrapper.findAll('.slash-row')).toHaveLength(1)
    expect(wrapper.get('.slash-row').text()).toContain('/btw')
    expect(wrapper.get('.slash-input-hint').text()).toContain('直接输入')
    await input.setValue('/manual args')
    await wrapper.get('.send-btn').trigger('click')
    expect(send).toHaveBeenLastCalledWith('/manual args', false)
  } finally {
    get.mockReset()
    wrapper.unmount()
    studio.shutdown()
  }
})

it('opens @mention autocomplete in any thread, supports multi-agent picks, and ignores code fences', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
  studio.agents = [
    { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', specialty: '架构与前端', enabled: true },
    { id: 'codex', name: 'Codex', backend: 'codex', specialty: '后端重构', enabled: true },
    { id: 'disabled-bot', name: 'Disabled', backend: 'acp', enabled: false },
  ]
  studio.projected.threads = [{
    id: 't-uni', workspaceId: 'ws1', kind: 'direct', title: '统一会话', agentId: 'antigravity',
    model: 'gemini-4-neon', thinkingEffort: 'high', autoApprove: false, pinned: false, archived: false,
    running: false, queue: [], updatedAt: '', createdAt: '',
  }]
  studio.activeThreadId = 't-uni'

  const cmd = vi.mocked(dispatchCommand).mockReset()
  const wrapper = mount(ComposerBar, {
    attachTo: document.body,
    global: { plugins: [pinia] },
  })
  try {
    const input = wrapper.get<HTMLTextAreaElement>('textarea.composer-input')

    // Typing @co filters enabled agents and opens the liquid-glass mention palette.
    await input.setValue('@co')
    input.element.setSelectionRange(3, 3)
    await input.trigger('keyup')
    await vi.dynamicImportSettled()
    await flushPromises()

    const rows = wrapper.findAll('.mention-row')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('@codex')

    // Pressing Enter picks @codex instead of submitting the message.
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(input.element.value).toBe('@codex ')
    expect(cmd).not.toHaveBeenCalled()

    // Continuing with a second @an lets the user pick a second collaborating agent with Tab.
    await input.setValue('@codex @an')
    input.element.setSelectionRange(10, 10)
    await input.trigger('keyup')
    await flushPromises()
    expect(wrapper.findAll('.mention-row')).toHaveLength(1)
    expect(wrapper.find('.mention-row').text()).toContain('@antigravity')

    await input.trigger('keydown', { key: 'Tab' })
    await flushPromises()
    expect(input.element.value).toBe('@codex @antigravity ')

    // Inside a fenced code block or inline backtick span, @co must NOT pop up the mention palette.
    await input.setValue('```ts\n@co')
    input.element.setSelectionRange(9, 9)
    await input.trigger('keyup')
    await flushPromises()
    expect(wrapper.find('.mention-crystal').exists()).toBe(false)

    await input.setValue('看代码 `@co')
    input.element.setSelectionRange(8, 8)
    await input.trigger('keyup')
    await flushPromises()
    expect(wrapper.find('.mention-crystal').exists()).toBe(false)

    // Email-like prefixes and double '@@' must NOT pop up the mention palette.
    for (const blocked of ['user@co', 'a.b@co', '@@co']) {
      await input.setValue(blocked)
      input.element.setSelectionRange(blocked.length, blocked.length)
      await input.trigger('keyup')
      await flushPromises()
      expect(wrapper.find('.mention-crystal').exists()).toBe(false)
    }

    // Shared Chinese boundary matrix: punctuation and direct CJK adjacency all open palette cleanly.
    for (const [text, wantId] of [
      ['你好，@co', '@codex'],
      ['请@co', '@codex'],
      ['@codex，@an', '@antigravity'],
      ['@codex、@an', '@antigravity'],
    ] as const) {
      await input.setValue(text)
      input.element.setSelectionRange(text.length, text.length)
      await input.trigger('keyup')
      await flushPromises()
      expect(wrapper.findAll('.mention-row')).toHaveLength(1)
      expect(wrapper.find('.mention-row').text()).toContain(wantId)
    }

    // Mobile mode (studio.isMobile = true): Chinese IME full-width '＠' during active composition
    // opens palette, picks cleanly, and resists delayed compositionend + insertFromComposition echoes.
    studio.isMobile = true
    await flushPromises()
    await input.setValue('')
    await input.trigger('compositionstart')
    input.element.value = '＠co'
    input.element.setSelectionRange(3, 3)
    await input.trigger('compositionupdate')
    await input.trigger('input')
    await flushPromises()
    expect(wrapper.findAll('.mention-row')).toHaveLength(1)
    await wrapper.find('.mention-row').trigger('click')
    await flushPromises()
    expect(input.element.value).toBe('@codex ')
    // Simulate a late IME compositionend + trailing insertFromComposition echo trying to restore stale text.
    input.element.value = '@codex ＠co'
    await input.trigger('compositionend')
    input.element.value = '@codex ＠co'
    input.element.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertFromComposition', data: '＠co' }))
    await flushPromises()
    expect(input.element.value).toBe('@codex ')

    // Mobile mode: submitting while IME still holds uncommitted text sends live value cleanly AND
    // blocks delayed post-submit compositionend / insertFromComposition echoes from restoring sent text.
    await input.setValue('')
    await input.trigger('compositionstart')
    input.element.value = '请@codex看看'
    input.element.setSelectionRange(input.element.value.length, input.element.value.length)
    await input.trigger('input')
    await flushPromises()
    expect(wrapper.get('.send-btn').attributes('disabled')).toBeUndefined()
    cmd.mockResolvedValueOnce({ turnId: 't-ime' })
    await wrapper.get('.send-btn').trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('thread.send', expect.objectContaining({
      threadId: 't-uni',
      content: '请@codex看看',
    }))
    expect(input.element.value).toBe('')
    // Simulate mobile keyboard flushing/committing the old composition AFTER submit cleared the input.
    input.element.value = '请@codex看看'
    await input.trigger('compositionend')
    input.element.value = '请@codex看看'
    input.element.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertFromComposition', data: '请@codex看看' }))
    await flushPromises()
    expect(input.element.value).toBe('')

    // Mobile '+' menu provides a 1-tap '@协作点名' shortcut that opens the mention palette directly.
    await input.setValue('')
    await flushPromises()
    await wrapper.get('.mobile-plus-btn').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    const tiles = wrapper.findAll('.mobile-act-tile')
    const mentionTile = tiles.find((btn) => btn.text().includes('协作点名'))
    expect(mentionTile).toBeTruthy()
    await mentionTile!.trigger('click')
    await flushPromises()
    expect(input.element.value).toBe('@')
    expect(wrapper.findAll('.mention-row')).toHaveLength(2)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('keeps the mobile composer footer minimal and consolidates tools, group mentions, usage and agent switching', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = true
  studio.agents = [
    { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', enabled: true, defaultModel: 'gemini-4-neon' },
    { id: 'codex', name: 'Codex', backend: 'codex', enabled: true, defaultModel: 'gpt-6' },
  ]
  studio.agentMetaById.antigravity = {
    agentId: 'antigravity',
    configOptions: [
      {
        id: 'model',
        name: 'Model',
        category: 'model',
        currentValue: 'gemini-4-neon',
        options: [{ value: 'gemini-4-neon', name: 'Gemini 4 Neon' }],
      },
    ],
  }
  studio.projected.scratches = [
    { id: 's1', status: 'open', content: '星湖灵感', createdAt: '', updatedAt: '' },
  ]
  studio.projected.threads = [
    {
      id: 't-direct', workspaceId: 'ws1', kind: 'direct', title: '单聊', agentId: 'antigravity',
      model: 'gemini-4-neon', thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
      running: false, queue: [], updatedAt: '', createdAt: '',
    },
    {
      id: 't-group', workspaceId: 'ws1', kind: 'group', groupMembers: ['antigravity', 'codex'],
      title: '观星夜', agentId: 'antigravity', model: '', thinkingEffort: '', autoApprove: false,
      pinned: false, archived: false, running: false, queue: [], updatedAt: '', createdAt: '',
    },
  ]
  studio.activeThreadId = 't-direct'

  const cmd = vi.mocked(dispatchCommand).mockReset()
  const wrapper = mount(ComposerBar, {
    attachTo: document.body,
    global: { plugins: [pinia], stubs: { AgentIcon: true, AccountQuotaDetail: true } },
  })
  try {
    // Quota stays visible alongside the mobile controls.
    const directFootButtons = wrapper.findAll('.composer-foot button')
    expect(directFootButtons).toHaveLength(4)
    await wrapper.get(".account-quota-trigger").trigger("click")
    await flushPromises()
    expect(wrapper.get(".usage-menu header").text()).toContain("账号额度")
    await wrapper.get(".usage-menu header button").trigger("click")
    expect(wrapper.find('.mobile-plus-btn').exists()).toBe(true)
    expect(wrapper.find('.mobile-model-trigger').exists()).toBe(true)
    expect(wrapper.find('.send-btn').exists()).toBe(true)
    expect(wrapper.find('.usage-trigger').exists()).toBe(false)
    expect(wrapper.find('.pick-idea').exists()).toBe(false)
    expect(wrapper.find('.pick-members').exists()).toBe(false)

    // Tapping model trigger on mobile includes Coding Agent switching right above models.
    await wrapper.get('.mobile-model-trigger').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    const agentChips = wrapper.findAll('.model-menu .mobile-chip-btn')
    expect(agentChips).toHaveLength(2)
    expect(agentChips[0]!.classes()).toContain('selected')
    cmd.mockResolvedValueOnce({ seq: 5 })
    await agentChips[1]!.trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('thread.update', expect.objectContaining({
      threadId: 't-direct',
      agentId: 'codex',
    }))

    // Tapping '+' opens one unified menu with upload (no duplicate), drafts (with count), mention, and usage/settings rows.
    await wrapper.get('.mobile-plus-btn').trigger('click')
    await flushPromises()
    const menu = wrapper.get('.mobile-tools-menu')
    expect(menu.findAll('.mobile-act-tile').map(tile => tile.text())).toEqual([
      '上传文件', '插入随记1', '协作点名',
    ])
    expect(menu.get('.mobile-draft-tile').text()).toContain('插入随记')
    expect(menu.get('.mobile-draft-tile').text()).toContain('1')
    const menuRows = menu.findAll('.popover-item').map((b) => b.text())
    expect(menuRows).toEqual(['会话上下文'])
    expect(menu.text().match(/上传文件/g)).toHaveLength(1)

    // Drill into '会话上下文' and return to the unified menu.
    await menu.findAll('.popover-item')[0]!.trigger('click')
    await flushPromises()
    expect(menu.text()).toContain('尚未收到上下文读数')
    await menu.get('header button').trigger('click')
    await flushPromises()
    expect(menu.find('.mobile-draft-tile').exists()).toBe(true)
    await menu.get('.mobile-draft-tile').trigger('pointerdown')
    await menu.get('.mobile-draft-tile').trigger('click')
    await flushPromises()
    expect(wrapper.find('.draft-preview').exists()).toBe(true)

    // Group member chips remain inside the tools menu.
    studio.activeThreadId = 't-group'
    await flushPromises()
    expect(wrapper.findAll('.composer-foot button')).toHaveLength(3)
    expect(wrapper.find('.mobile-model-trigger').exists()).toBe(false)
    expect(wrapper.find('.pick-members').exists()).toBe(false)
    expect(wrapper.find('.pick-idea').exists()).toBe(false)
    expect(wrapper.find('.usage-trigger').exists()).toBe(false)

    await wrapper.get('.mobile-plus-btn').trigger('click')
    await flushPromises()
    const groupMenu = wrapper.get('.mobile-tools-menu')
    expect(groupMenu.findAll('.mobile-act-tile')).toHaveLength(2)
    const memberChips = groupMenu.findAll('.mobile-member-chip')
    expect(memberChips).toHaveLength(2)
    await memberChips[1]!.trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>('.composer-input').element.value).toBe('@codex ')
    expect(wrapper.find('.mobile-tools-menu').exists()).toBe(false)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it.each([false, true])('reloads reasoning levels when switching to a relay model, mobile=%s', async mobile => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = mobile
  studio.agents = [{ id: 'relay', name: 'Relay', backend: 'codex', enabled: true, defaultModel: 'model-a' }]
  studio.projected.threads = [{
    id: 'thread', workspaceId: 'ws', kind: 'direct', title: 'Relay', agentId: 'relay',
    model: 'model-a', thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
    running: false, queue: [], updatedAt: '', createdAt: '',
  }]
  studio.activeThreadId = 'thread'
  studio.draftModel = 'other-draft'
  const model = {
    id: 'model', name: 'Model', currentValue: 'model-a',
    options: [{ value: 'model-a', name: 'A' }, { value: 'model-b', name: 'B' }],
  }
  const effort = {
    id: 'reasoning_effort', category: 'thought_level', currentValue: 'high',
    options: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'].map(value => ({ value, name: value })),
  }
  const get = vi.mocked(apiGet).mockReset()
  get.mockResolvedValueOnce({ meta: { agentId: 'relay', configOptions: [model] } })
  get.mockResolvedValueOnce({ meta: { agentId: 'relay', configOptions: [{ ...model, currentValue: 'model-b' }, effort] } })
  const cmd = vi.mocked(dispatchCommand).mockReset().mockResolvedValue({ ok: true })
  const wrapper = mount(ComposerBar, { global: { plugins: [pinia], stubs: { AccountQuotaStatus: true, UsageMenu: true, QuickTools: true } } })
  try {
    await wrapper.get(mobile ? '.mobile-model-trigger' : '.model-trigger').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    expect(wrapper.find('.effort-section').exists()).toBe(false)
    await wrapper.findAll('.model-pick-btn')[1]!.trigger('click')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(expect.stringContaining('&model=model-b'))
    expect(wrapper.findAll('.solar-tick')).toHaveLength(7)
    expect(wrapper.find('.effort-quick').exists()).toBe(false)
    await wrapper.findAll('.solar-tick')[3]!.trigger('click')
    expect(cmd).toHaveBeenLastCalledWith('thread.update', { threadId: 'thread', thinkingEffort: 'xhigh' })
  } finally {
    wrapper.unmount()
    studio.shutdown()
    get.mockReset()
    cmd.mockReset()
  }
})

it('keeps scratch and stash controls mutually exclusive in the same trailing foot-left slot', async () => {
  const { chat, wrapper, studio, close } = setupDraft(false)
  try {
    studio.agents = [{ id: 'a', name: 'Agent A', backend: 'codex', enabled: true, defaultModel: 'm1' }]
    studio.projected.threads = [
      {
        id: 't-direct', workspaceId: 'ws', kind: 'direct', title: 'Direct', agentId: 'a',
        model: 'm1', thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
        running: false, queue: [], updatedAt: '', createdAt: '',
      },
      {
        id: 't-group', workspaceId: 'ws', kind: 'group', groupMembers: ['a'], title: 'Group', agentId: 'a',
        model: '', thinkingEffort: '', autoApprove: false, pinned: false, archived: false,
        running: false, queue: [], updatedAt: '', createdAt: '',
      },
    ]
    studio.activeThreadId = 't-direct'
    await flushPromises()

    const leftButtons = () => wrapper.findAll('.foot-left button').map((b) => {
      if (b.classes('agent-trigger')) return 'agent'
      if (b.classes('model-trigger')) return 'model'
      if (b.classes('mobile-plus-btn')) return 'plus'
      if (b.classes('mobile-model-trigger')) return 'mobile-model'
      if (b.classes('pick-members')) return 'members'
      if (b.classes('stash-chat')) return 'stash'
      if (b.classes('pick-idea')) return b.element.closest('.stash-group') ? 'stash-pick' : 'scratch'
      return 'other'
    })

    // Direct desktop: scratch sits after agent + model; typing swaps it in place with stash.
    expect(leftButtons()).toEqual(['agent', 'model', 'scratch'])
    expect(wrapper.get('.compact-tools').classes()).not.toContain('empty')
    await chat.setValue('灵感')
    expect(leftButtons()).toEqual(['agent', 'model', 'stash', 'stash-pick'])
    expect(wrapper.get('.compact-tools').classes()).toContain('empty')
    await chat.setValue('')
    expect(leftButtons()).toEqual(['agent', 'model', 'scratch'])

    // Group desktop: scratch and stash stay right after members.
    studio.activeThreadId = 't-group'
    await flushPromises()
    expect(leftButtons()).toEqual(['members', 'scratch'])
    await chat.setValue('群聊灵感')
    expect(leftButtons()).toEqual(['members', 'stash', 'stash-pick'])
    expect(wrapper.get('.compact-tools').classes()).not.toContain('empty')

    // Scratch spoke open: compact-tools hides cleanly when empty, and stash stays in the same trailing slot.
    useStageStore().activeSpoke = 'scratch'
    await flushPromises()
    expect(leftButtons()).toEqual(['members', 'stash'])
    studio.activeThreadId = 't-direct'
    await flushPromises()
    expect(leftButtons()).toEqual(['agent', 'model'])
    expect(wrapper.get('.compact-tools').classes()).toContain('empty')
    await chat.setValue('边看随记边记')
    expect(leftButtons()).toEqual(['agent', 'model', 'stash'])
    expect(wrapper.get('.compact-tools').classes()).toContain('empty')
    useStageStore().activeSpoke = 'none'
    await chat.setValue('')

    // Mobile: stash appears after '+' and model without shifting them right.
    studio.isMobile = true
    await flushPromises()
    expect(leftButtons()).toEqual(['plus', 'mobile-model'])
    await chat.setValue('手机灵感')
    expect(leftButtons()).toEqual(['plus', 'mobile-model', 'stash'])
  } finally { close() }
})

it('shows brainstorming hint, filters shared @mentions to callable non-isolated agents, and intercepts /btw without calling sendMessage', async () => {
  const { useAuthStore } = await import('@/stores/auth')
  const { useBtwStore } = await import('@/stores/btwStore')
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.user = {
    id: 2,
    username: 'bob',
    displayName: 'Bob',
    role: 'user',
    disabled: false,
    workspaceRoot: '/home/bob',
    skillsRoot: '/home/bob/.skills',
    allowedAgents: ['codex', 'admin-ag'],
    quotaLimit2h: 0,
    quotaLimitDay: 0,
  }
  const studio = useStudioStore()
  studio.isMobile = false
  studio.agents = [
    { id: 'codex', name: 'Codex', backend: 'codex', enabled: true },
    { id: 'admin-ag', name: 'AdminOnly', backend: 'claude', enabled: true, adminOnly: true },
    { id: 'iso-ag', name: 'Isolated', backend: 'codex', enabled: true, sandboxId: 'kvm-1' },
    { id: 'iso-be', name: 'IsolatedBackend', backend: 'isolated', enabled: true },
    { id: 'isolated-box', name: 'IsolatedPrefix', backend: 'acp', enabled: true },
    { id: 'denied-ag', name: 'Denied', backend: 'gemini', enabled: true },
  ]
  studio.sharedState.threads = [
    {
      id: 'th-shared-collab',
      workspaceId: 'ws-1',
      title: '头脑风暴',
      kind: 'direct',
      agentId: 'codex',
      model: '',
      thinkingEffort: '',
      autoApprove: false,
      pinned: false,
      archived: false,
      running: false,
      queue: [],
      createdAt: '',
      updatedAt: '',
      ownerUserId: 1,
      ownerUsername: 'alice',
      ownerName: 'Alice',
      sharePermission: 'collaborate',
      shareSource: 'thread',
      isShared: true,
    },
  ] as any
  studio.activeThreadId = 'th-shared-collab'
  const sendSpy = vi.spyOn(studio, 'sendMessage').mockResolvedValue()
  const btw = useBtwStore()
  const btwOpenSpy = vi.spyOn(btw, 'open').mockImplementation(() => {})

  const wrapper = mount(ComposerBar, {
    global: { plugins: [pinia], stubs: { AccountQuotaStatus: true } },
  })
  try {
    await flushPromises()
    expect(wrapper.find('.shared-brainstorm-hint').text()).toContain('仅共享对话，AI 无法访问原目录 · @代理 触发 AI')

    // @ mention in shared thread only lists callable, non-isolated, non-adminOnly agents
    const input = wrapper.get('textarea')
    await input.setValue('@')
    await input.trigger('input')
    await flushPromises()
    const rows = wrapper.findAll('.mention-row')
    expect(rows.map((r) => r.text())).toHaveLength(1)
    expect(rows[0].text()).toContain('@codex')

    // /btw <question> opens ephemeral btw window and NEVER calls studio.sendMessage
    await input.setValue('/btw 这个词是什么意思？')
    await wrapper.get('.send-btn').trigger('click')
    await flushPromises()
    expect(btwOpenSpy).toHaveBeenCalledWith('这个词是什么意思？')
    expect(sendSpy).not.toHaveBeenCalled()
    expect((input.element as HTMLTextAreaElement).value).toBe('')

    // Thread-only collaborate share hides upload in desktop UsageMenu and rejects file drag-drop
    await wrapper.get('.usage-trigger').trigger('click')
    await flushPromises()
    expect(wrapper.find('.usage-menu').text()).not.toContain('上传文件')
    await wrapper.get('.usage-trigger').trigger('click')
    await flushPromises()

    const dropEvent = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(dropEvent, 'dataTransfer', {
      value: {
        types: ['Files'],
        files: [new File(['hi'], 'note.txt')],
        dropEffect: '',
      },
    })
    wrapper.get('.composer-card').element.dispatchEvent(dropEvent)
    await flushPromises()
    expect(wrapper.find('.attach-chip').exists()).toBe(false)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})

it('renders image thumbnails with random filenames, quick-add tile, preview click, removal, and error fallback', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.projected.workspaces = [{ id: 'ws-img', name: 'Demo', path: '/tmp/demo', createdAt: '' }]
  studio.activeWorkspaceId = 'ws-img'
  const openFileSpy = vi.spyOn(studio, 'openFile').mockImplementation(() => {})
  const post = vi.mocked(apiPostForm).mockReset()
  post.mockImplementationOnce(async (_url, form) => {
    const sent = form.getAll('files') as File[]
    return {
      uploaded: sent.map((f) => ({ name: f.name, size: f.size, path: `uploads/${f.name}` })),
    }
  })

  const wrapper = mount(ComposerBar, {
    global: { plugins: [pinia], stubs: { AccountQuotaStatus: true } },
  })
  try {
    const input = wrapper.get('textarea')
    const img1 = new File(['png-1'], 'image.png', { type: 'image/png' })
    const img2 = new File(['png-2'], 'image.png', { type: 'image/png' })
    const doc = new File(['doc'], 'spec.pdf', { type: 'application/pdf' })
    const dataTransfer = { types: ['Files'], files: [img1, img2, doc], dropEffect: 'copy' }
    await input.trigger('drop', { dataTransfer })
    await flushPromises()

    expect(post).toHaveBeenCalledTimes(1)
    expect(post.mock.calls[0][0]).toContain('unique=1')
    const sentFiles = (post.mock.calls[0][1] as FormData).getAll('files') as File[]
    expect(sentFiles).toHaveLength(3)
    expect(sentFiles[0].name).toMatch(/^img-[0-9a-f]{8}\.png$/)
    expect(sentFiles[1].name).toMatch(/^img-[0-9a-f]{8}\.png$/)
    expect(sentFiles[0].name).not.toBe(sentFiles[1].name)
    expect(sentFiles[2].name).toBe('spec.pdf')

    // Two image thumbnail cards + one regular file chip + quick-add tile
    const imgCards = wrapper.findAll('.attach-chip--image')
    expect(imgCards).toHaveLength(2)
    expect(wrapper.findAll('.attach-chip')).toHaveLength(3)
    expect(wrapper.find('.attach-add-btn--tile').exists()).toBe(true)

    const firstImg = imgCards[0].get('img.attach-thumb-img')
    expect(firstImg.attributes('src')).toBe(
      `/api/query/file/raw?workspaceId=ws-img&path=${encodeURIComponent(`uploads/${sentFiles[0].name}`)}`,
    )
    expect(imgCards[0].text()).toContain(sentFiles[0].name)

    // Clicking thumbnail opens full image in Canvas
    await imgCards[0].get('.attach-thumb-btn').trigger('click')
    expect(openFileSpy).toHaveBeenCalledWith(`uploads/${sentFiles[0].name}`)

    // Broken image falls back gracefully to a regular file chip
    await imgCards[1].get('img.attach-thumb-img').trigger('error')
    await flushPromises()
    expect(wrapper.findAll('.attach-chip--image')).toHaveLength(1)
    expect(wrapper.findAll('.attach-chip')).toHaveLength(3)

    // Clicking overlay remove button deletes the thumbnail from attachments
    await wrapper.get('.attach-chip--image .attach-rm--overlay').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.attach-chip--image')).toHaveLength(0)
    expect(wrapper.findAll('.attach-chip')).toHaveLength(2)
  } finally {
    wrapper.unmount()
    studio.shutdown()
  }
})
