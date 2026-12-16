import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { apiGet, apiPostForm, dispatchCommand } from '@/kernel/protocol'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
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
        ComposerPopovers: false,
        UsageMenu: false,
        teleport: false,
      },
    },
  })
  const chat = wrapper.get<HTMLTextAreaElement>('.composer-input')
  const editor = () => wrapper.get<HTMLTextAreaElement>('.draft-input')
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
    wrapper, chat, editor, click, openDraft, cmd, studio,
    close() {
      wrapper.unmount()
      studio.shutdown()
    },
  }
}

it('keeps focus through a press and opens the editor and scrollable preview together', async () => {
  const { wrapper, chat, editor, click, cmd, close } = setupDraft()
  try {
    chat.element.focus()
    const trigger = wrapper.get('.pick-idea')
    const press = new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
    trigger.get('span').element.dispatchEvent(press)
    expect(press.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(trigger.element)
    expect(wrapper.find('.draft-input').exists()).toBe(false)
    await click('.pick-idea')
    expect(chat.isVisible()).toBe(false)
    expect(document.activeElement).toBe(editor().element)
    expect(editor().element.value).toBe('')
    expect(wrapper.get('.draft-preview').isVisible()).toBe(true)
    expect(wrapper.find('.draft-toggle').exists()).toBe(false)
    window.dispatchEvent(new Event('resize'))
    await flushPromises()
    expect(wrapper.findAll('.draft-row')).toHaveLength(2)
    await editor().trigger('keydown', { key: 'Escape', isComposing: true })
    expect(wrapper.find('.draft-preview').exists()).toBe(true)
    await editor().trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    expect(document.activeElement).toBe(editor().element)
    await editor().trigger('keydown', { key: 'Escape' })
    expect(document.activeElement).toBe(chat.element)
    expect(chat.element.value).toBe('')
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it.each([true, false])('only transfers the chosen full draft on explicit action, mobile=%s', async mobile => {
  const { wrapper, chat, editor, click, openDraft, cmd, close } = setupDraft(mobile)
  try {
    const full = '长稿\n\n' + '保留全部内容'.repeat(110)
    await chat.setValue('我的对话')
    await openDraft()
    await click('.draft-row')
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    await click('.draft-back')
    expect(chat.element.value).toBe('我的对话')
    await openDraft()
    expect(editor().element.value).toBe('暂存内容')
    expect(wrapper.get('.draft-row').attributes('aria-pressed')).toBe('true')
    await wrapper.findAll('.draft-row')[1].trigger('click')
    expect(editor().element.value).toBe(full)
    expect(wrapper.get('.draft-save').attributes('disabled')).toBeDefined()
    expect(chat.element.value).toBe('我的对话')
    expect(cmd).not.toHaveBeenCalled()
    cmd.mockResolvedValueOnce({})
    await click('.draft-insert')
    await flushPromises()
    expect(chat.element.value).toBe('我的对话\n\n' + full)
    expect(cmd).toHaveBeenCalledExactlyOnceWith('scratch.update', { id: 'long', status: 'promoted' })
    expect(document.activeElement).toBe(chat.element)
    await openDraft()
    expect(editor().element.value).toBe('')
  } finally { close() }
})

it('shows drafts again when the selection is cleared or a new draft is saved', async () => {
  const { wrapper, chat, editor, click, cmd, close } = setupDraft()
  try {
    await chat.setValue('保留原文')
    await click('.pick-idea')
    await click('.draft-row')
    await editor().setValue('修改原稿')
    expect(wrapper.find('.draft-preview').exists()).toBe(false)
    await editor().setValue('')
    expect(wrapper.findAll('.draft-row')).toHaveLength(2)
    expect(cmd).not.toHaveBeenCalled()

    await click('.draft-row')
    await editor().setValue('另存新稿')
    cmd.mockResolvedValueOnce({})
    await click('.draft-save')
    await flushPromises()
    expect(wrapper.findAll('.draft-row')).toHaveLength(2)
    expect(editor().element.value).toBe('')
    expect(chat.element.value).toBe('保留原文')
    expect(cmd).toHaveBeenCalledExactlyOnceWith('scratch.create', expect.objectContaining({ content: '另存新稿' }))
  } finally { close() }
})

it('allows writing the first draft directly without selecting anything', async () => {
  const { wrapper, editor, studio, openDraft, cmd, close } = setupDraft(true)
  try {
    studio.projected.scratches = []
    await openDraft()
    expect(wrapper.get('.draft-list').text()).toContain('还没有草稿')
    expect(document.activeElement).toBe(editor().element)
    await editor().setValue('新灵感')
    expect(wrapper.get('.draft-save').attributes('disabled')).toBeUndefined()
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it('keeps hand-written text and appends the selection without modifying the original', async () => {
  const { chat, editor, click, cmd, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await click('.pick-idea')
    await editor().setValue('手写')
    await editor().trigger('keydown', { key: 'Enter' })
    await click('.draft-row')
    expect(editor().element.value).toBe('手写\n\n暂存内容')
    await click('.draft-insert')
    await flushPromises()
    expect(chat.element.value).toBe('对话\n\n手写\n\n暂存内容')
    expect(cmd).not.toHaveBeenCalled()
  } finally { close() }
})

it('preserves drafts on failed transfer or save and keeps edits made during save', async () => {
  const { chat, editor, click, cmd, studio, wrapper, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await click('.pick-idea')
    await click('.draft-row')
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.draft-insert')
    await flushPromises()
    expect(editor().element.value).toBe('暂存内容')
    expect(chat.element.value).toBe('对话')
    await editor().setValue('修改后的内容')
    expect(wrapper.get('.draft-save').text()).toContain('另存')
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.draft-save')
    await flushPromises()
    expect(editor().element.value).toBe('修改后的内容')
    expect(studio.lastError).toBeTruthy()
    let finish!: () => void
    cmd.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({}) }))
    await click('.draft-save')
    await editor().setValue('又写了一句')
    finish()
    await flushPromises()
    expect(editor().element.value).toBe('又写了一句')
    expect(cmd).toHaveBeenLastCalledWith('scratch.create', expect.objectContaining({ content: '修改后的内容' }))
    expect(studio.projected.scratches[0].content).toBe('暂存内容')
  } finally { close() }
})

it('only clears stashed chat text after success and never clears the draft being written', async () => {
  const { chat, editor, click, cmd, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await click('.pick-idea')
    await editor().setValue('另一条草稿')
    cmd.mockRejectedValueOnce(new Error('offline'))
    await click('.stash-chat')
    await flushPromises()
    expect(chat.element.value).toBe('对话')
    cmd.mockResolvedValueOnce({})
    await click('.stash-chat')
    await flushPromises()
    expect(chat.element.value).toBe('')
    expect(editor().element.value).toBe('另一条草稿')
  } finally { close() }
})

it('brings long drafts from the full scratch stage into the same chat without quote truncation', async () => {
  const { chat, click, cmd, studio, close } = setupDraft()
  try {
    await chat.setValue('对话')
    await click('.pick-idea')
    await click('.all-drafts')
    cmd.mockResolvedValueOnce({})
    const item = studio.projected.scratches[2]
    await useScratchStore().promoteToDialogue(item)
    await flushPromises()
    expect(chat.isVisible()).toBe(true)
    expect(chat.element.value).toBe('对话\n\n长稿\n\n' + item.content)
    expect(cmd).toHaveBeenCalledExactlyOnceWith('scratch.update', { id: 'long', status: 'promoted' })
  } finally { close() }
})

it('exits inline draft mode on thread switch or full scratch escalation while keeping unsent draft text', async () => {
  const { wrapper, chat, editor, click, studio, close } = setupDraft()
  try {
    studio.activeThreadId = 't-1'
    await click('.pick-idea')
    await editor().setValue('未发送的草稿')
    expect(wrapper.find('.draft-input').exists()).toBe(true)

    studio.activeThreadId = 't-2'
    await flushPromises()
    expect(wrapper.find('.draft-input').exists()).toBe(false)
    expect(chat.isVisible()).toBe(true)
    expect(useScratchStore().composerDraft).toBe('未发送的草稿')

    await click('.pick-idea')
    expect(editor().element.value).toBe('未发送的草稿')
    await click('.all-drafts')
    await flushPromises()
    expect(wrapper.find('.draft-input').exists()).toBe(false)
    expect(chat.isVisible()).toBe(true)
    expect(useScratchStore().composerDraft).toBe('未发送的草稿')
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

it('keeps draft preview open and editor focused on blank clicks while preserving draft list scrolling', async () => {
  const { wrapper, editor, click, cmd, close } = setupDraft()
  try {
    const press = (target: Element, type: 'pointerdown' | 'mousedown') => {
      const ev = new MouseEvent(type, { bubbles: true, cancelable: true, button: 0 })
      target.dispatchEvent(ev)
      return ev
    }
    await click('.pick-idea')
    await editor().setValue('未保存草稿')
    expect(wrapper.get('.draft-preview').isVisible()).toBe(true)

    const grow = wrapper.get('.draft-actions .grow').element
    const header = wrapper.get('.draft-preview header').element
    const list = wrapper.get('.draft-list').element
    const draftSave = wrapper.get('.draft-save').element

    // Move focus to a toolbar button, then click blank space in draft mode -> refocuses draft input without closing preview.
    wrapper.get<HTMLButtonElement>('.draft-back').element.focus()
    expect(press(grow, 'pointerdown').defaultPrevented).toBe(true)
    expect(press(grow, 'mousedown').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(editor().element)
    expect(press(header, 'mousedown').defaultPrevented).toBe(true)
    expect(wrapper.get('.draft-preview').isVisible()).toBe(true)
    expect(editor().element.value).toBe('未保存草稿')

    // Non-button press on the scrollable draft list stays native so scrollbar dragging works.
    expect(press(list, 'pointerdown').defaultPrevented).toBe(false)
    expect(press(list, 'mousedown').defaultPrevented).toBe(false)
    // Pressing the draft textarea itself stays native.
    expect(press(editor().element, 'mousedown').defaultPrevented).toBe(false)
    // Pressing an enabled draft button focuses it without blurring outside the card.
    expect(press(draftSave, 'pointerdown').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(draftSave)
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
    // Direct chat on mobile: only '+', model trigger, and send button on the footer bar.
    const directFootButtons = wrapper.findAll('.composer-foot button')
    expect(directFootButtons).toHaveLength(3)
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
    expect(menu.findAll('.mobile-act-tile')).toHaveLength(3)
    expect(menu.get('.mobile-draft-tile').text()).toContain('草稿')
    expect(menu.get('.mobile-draft-tile').text()).toContain('1')
    const menuRows = menu.findAll('.popover-item').map((b) => b.text())
    expect(menuRows).toEqual(['会话上下文', '账号额度', '执行模式与审批策略'])
    expect(menu.text().match(/上传文件/g)).toHaveLength(1)

    // Drill into '会话上下文' and return to the unified menu.
    await menu.findAll('.popover-item')[0]!.trigger('click')
    await flushPromises()
    expect(menu.text()).toContain('尚未收到上下文读数')
    await menu.get('header button').trigger('click')
    await flushPromises()
    expect(menu.find('.mobile-draft-tile').exists()).toBe(true)

    // Switch to group chat on mobile: footer bar only has '+' and send button; group member chips live inside '+'.
    studio.activeThreadId = 't-group'
    await flushPromises()
    expect(wrapper.findAll('.composer-foot button')).toHaveLength(2)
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

it('reloads reasoning levels when switching the current thread to a relay model', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const studio = useStudioStore()
  studio.isMobile = false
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
  const wrapper = mount(ComposerBar, { global: { plugins: [pinia], stubs: { UsageMenu: true, QuickTools: true } } })
  try {
    await wrapper.get('.model-trigger').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    expect(wrapper.find('.effort-section').exists()).toBe(false)
    await wrapper.findAll('.model-pick-btn')[1]!.trigger('click')
    await flushPromises()
    expect(get).toHaveBeenLastCalledWith(expect.stringContaining('&model=model-b'))
    expect(wrapper.findAll('.solar-tick')).toHaveLength(7)
    await wrapper.findAll('.solar-tick')[3]!.trigger('click')
    expect(cmd).toHaveBeenLastCalledWith('thread.update', { threadId: 'thread', thinkingEffort: 'xhigh' })
  } finally {
    wrapper.unmount()
    studio.shutdown()
    get.mockReset()
    cmd.mockReset()
  }
})
