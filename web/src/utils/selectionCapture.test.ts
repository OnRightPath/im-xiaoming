// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import {
  createSelectionCapture,
  MULTI_CLICK_CAPTURE_DELAY_MS,
  POPOVER_CLICK_GUARD_MS,
} from './selectionCapture'
import EventTurn from '@/thread/EventTurn.vue'
import ChatSelectionBar from '@/chrome/ChatSelectionBar.vue'
import { useStudioStore } from '@/stores/studio'
import type { TurnView } from '@/kernel/types'

function mockRangeRect(range: Range, rect: { left: number; top: number; width: number; height: number }) {
  const domRect = {
    x: rect.left,
    y: rect.top,
    left: rect.left,
    top: rect.top,
    width: rect.width,
    height: rect.height,
    right: rect.left + rect.width,
    bottom: rect.top + rect.height,
    toJSON: () => ({}),
  } as DOMRect
  Object.defineProperty(range, 'getBoundingClientRect', {
    value: () => domRect,
    configurable: true,
  })
}

function selectNodeText(node: Node, rect = { left: 260, top: 240, width: 120, height: 22 }) {
  const range = document.createRange()
  range.selectNodeContents(node)
  mockRangeRect(range, rect)
  const sel = window.getSelection()!
  sel.removeAllRanges()
  sel.addRange(range)
  return range
}

describe('selectionCapture multi-click & click-through guards', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    setActivePinia(createPinia())
    document.body.innerHTML = ''
    window.getSelection()?.removeAllRanges()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
    window.getSelection()?.removeAllRanges()
  })

  it('captures drag selection immediately, delays double-click, and cancels on a rapid 3rd click', () => {
    const host = document.createElement('div')
    const p = document.createElement('p')
    p.textContent = 'Quantum tunneling explanation'
    host.appendChild(p)
    document.body.appendChild(host)

    const capture = vi.fn()
    const scheduler = createSelectionCapture()

    selectNodeText(p.firstChild!)

    // Drag selection (detail === 1) captures immediately.
    const dragUp = new MouseEvent('mouseup', { button: 0, detail: 1, bubbles: true })
    Object.defineProperty(dragUp, 'target', { value: p })
    Object.defineProperty(dragUp, 'currentTarget', { value: host })
    scheduler.handleMouseUp(dragUp, capture, host)
    expect(capture).toHaveBeenCalledTimes(1)

    // Double-click (detail === 2) waits before capturing.
    const dblUp = new MouseEvent('mouseup', { button: 0, detail: 2, bubbles: true })
    Object.defineProperty(dblUp, 'target', { value: p })
    Object.defineProperty(dblUp, 'currentTarget', { value: host })
    scheduler.handleMouseUp(dblUp, capture, host)
    expect(capture).toHaveBeenCalledTimes(1)

    // A rapid 3rd click (pointerdown) cancels the pending double-click capture.
    vi.advanceTimersByTime(100)
    document.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    vi.advanceTimersByTime(MULTI_CLICK_CAPTURE_DELAY_MS)
    expect(capture).toHaveBeenCalledTimes(1)

    // When the user stops after a double/triple-click, capture fires once the delay elapses.
    const tripleUp = new MouseEvent('mouseup', { button: 0, detail: 3, bubbles: true })
    Object.defineProperty(tripleUp, 'target', { value: p })
    Object.defineProperty(tripleUp, 'currentTarget', { value: host })
    scheduler.handleMouseUp(tripleUp, capture, host)
    vi.advanceTimersByTime(MULTI_CLICK_CAPTURE_DELAY_MS - 1)
    expect(capture).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(1)
    expect(capture).toHaveBeenCalledTimes(2)

    // Copy cancels a pending multi-click capture so the bar does not flash after Cmd+C.
    scheduler.handleMouseUp(dblUp, capture, host)
    document.dispatchEvent(new Event('copy', { bubbles: true }))
    vi.advanceTimersByTime(MULTI_CLICK_CAPTURE_DELAY_MS)
    expect(capture).toHaveBeenCalledTimes(2)

    scheduler.cancel()
  })

  it('ignores non-primary clicks, interactive controls, and selections outside the container', () => {
    const host = document.createElement('div')
    const p = document.createElement('p')
    p.textContent = 'Prose text '
    const link = document.createElement('a')
    link.href = '#doc'
    link.textContent = 'reference'
    p.appendChild(link)
    const btn = document.createElement('button')
    btn.textContent = 'Copy'
    host.append(p, btn)

    const outside = document.createElement('p')
    outside.textContent = 'Other turn text'
    document.body.append(host, outside)

    const capture = vi.fn()
    const scheduler = createSelectionCapture()

    // Right-click ignored
    selectNodeText(p.firstChild!)
    const rightUp = new MouseEvent('mouseup', { button: 2, detail: 1, bubbles: true })
    Object.defineProperty(rightUp, 'target', { value: p })
    scheduler.handleMouseUp(rightUp, capture, host)
    expect(capture).not.toHaveBeenCalled()

    // Click inside button ignored even if selection exists
    const btnUp = new MouseEvent('mouseup', { button: 0, detail: 1, bubbles: true })
    Object.defineProperty(btnUp, 'target', { value: btn })
    scheduler.handleMouseUp(btnUp, capture, host)
    expect(capture).not.toHaveBeenCalled()

    // Selection contained entirely inside link ignored
    selectNodeText(link.firstChild!)
    const linkUp = new MouseEvent('mouseup', { button: 0, detail: 1, bubbles: true })
    Object.defineProperty(linkUp, 'target', { value: link })
    scheduler.handleMouseUp(linkUp, capture, host)
    expect(capture).not.toHaveBeenCalled()

    // Drag selection spanning prose onto link is allowed
    const range = document.createRange()
    range.setStart(p.firstChild!, 0)
    range.setEnd(link.firstChild!, link.textContent!.length)
    mockRangeRect(range, { left: 260, top: 240, width: 160, height: 22 })
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)
    scheduler.handleMouseUp(linkUp, capture, host)
    expect(capture).toHaveBeenCalledTimes(1)

    // Selection outside host container ignored
    selectNodeText(outside.firstChild!)
    const pUp = new MouseEvent('mouseup', { button: 0, detail: 1, bubbles: true })
    Object.defineProperty(pUp, 'target', { value: p })
    scheduler.handleMouseUp(pUp, capture, host)
    expect(capture).toHaveBeenCalledTimes(1)

    scheduler.cancel()
  })

  it('delays double-click selectionDraft in EventTurn and suppresses it inside whiteboards', async () => {
    const studio = useStudioStore()
    const turn: TurnView = {
      id: 'turn-sel',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'a',
      status: 'done',
      content: 'Double-clicking a concept should wait before popping the whiteboard bar.',
      createdAt: '2026-12-20T12:00:00Z',
    }

    const wrapper = mount(EventTurn, {
      attachTo: document.body,
      props: { turn, isLast: true },
      global: { stubs: { AgentIcon: true } },
    })

    const prose = wrapper.get('.prose').element
    selectNodeText(prose, { left: 300, top: 260, width: 100, height: 22 })

    await wrapper.get('.prose').trigger('mouseup', { button: 0, detail: 2 })
    expect(studio.selectionDraft).toBeNull()

    vi.advanceTimersByTime(MULTI_CLICK_CAPTURE_DELAY_MS)
    expect(studio.selectionDraft).toMatchObject({
      turnId: 'turn-sel',
      sourceKind: 'thread',
      x: 350,
      y: 252,
      bottom: 290,
    })

    wrapper.unmount()

    // Inside a whiteboard (whiteboardAskHandler set), EventTurn must not trigger outer ChatSelectionBar.
    studio.selectionDraft = null
    const wbWrapper = mount(EventTurn, {
      attachTo: document.body,
      props: { turn, isLast: true, whiteboardAskHandler: vi.fn() },
      global: { stubs: { AgentIcon: true } },
    })
    selectNodeText(wbWrapper.get('.prose').element, { left: 300, top: 260, width: 100, height: 22 })
    await wbWrapper.get('.prose').trigger('mouseup', { button: 0, detail: 1 })
    expect(studio.selectionDraft).toBeNull()
    wbWrapper.unmount()
  })

  it('blocks accidental immediate clicks on ChatSelectionBar and flips below near the top edge', async () => {
    const studio = useStudioStore()
    const openSpy = vi.spyOn(studio, 'openWhiteboardExplain').mockImplementation(() => {})

    const wrapper = mount(ChatSelectionBar, { attachTo: document.body })

    studio.selectionDraft = {
      quote: 'selected phrase',
      fullText: 'selected phrase',
      sourceKind: 'thread',
      sourceLabel: 'Thread',
      artifactId: 'thread:th-1',
      x: 360,
      y: 52,
      bottom: 92,
    }
    await nextTick()

    const bar = document.body.querySelector('.anchor-pop') as HTMLElement
    expect(bar).toBeTruthy()
    expect(bar.classList.contains('below')).toBe(true)
    expect(bar.style.top).toBe('104px')

    // Click immediately after appearing is ignored by the anti-click-through guard.
    const explainBtn = bar.querySelector('.pop-btn.accent') as HTMLButtonElement
    explainBtn.click()
    expect(openSpy).not.toHaveBeenCalled()

    // After the guard window elapses, clicking enters whiteboard explanation normally.
    vi.advanceTimersByTime(POPOVER_CLICK_GUARD_MS)
    explainBtn.click()
    expect(openSpy).toHaveBeenCalledOnce()

    // Close button still dismisses immediately with no guard delay.
    studio.selectionDraft = {
      quote: 'another phrase',
      sourceKind: 'thread',
      sourceLabel: 'Thread',
      artifactId: 'thread:th-1',
      x: 360,
      y: 260,
      bottom: 298,
    }
    await nextTick()
    const nextBar = document.body.querySelector('.anchor-pop') as HTMLElement
    expect(nextBar.classList.contains('below')).toBe(false)
    ;(nextBar.querySelector('.pop-close') as HTMLButtonElement).click()
    expect(studio.selectionDraft).toBeNull()

    wrapper.unmount()
  })

  it('keeps popIn-animated floating bars free of conflicting transform: translate rules', async () => {
    const fsMod: any = await import(/* @vite-ignore */ `${'node:'}fs`)
    const urlMod: any = await import(/* @vite-ignore */ `${'node:'}url`)
    const pathMod: any = await import(/* @vite-ignore */ `${'node:'}path`)
    const dir = pathMod.dirname(urlMod.fileURLToPath(import.meta.url))

    const files = [
      'chrome/ChatSelectionBar.vue',
      'pointing/SymbolActionBar.vue',
      'views/WhiteboardExplainView.vue',
      'surfaces/SurfaceHost.vue',
    ]

    for (const rel of files) {
      const raw: string = fsMod.readFileSync(pathMod.resolve(dir, '..', rel), 'utf8')
      const style = raw.match(/<style[^>]*>([\s\S]*?)<\/style>/i)?.[1] || ''
      const popInBlocks = style.match(/[^{}]*\{[^{}]*animation:\s*popIn[^{}]*\}/g) || []
      expect(popInBlocks.length, `${rel} should animate with popIn`).toBeGreaterThan(0)
      for (const block of popInBlocks) {
        expect(block, `${rel} must use individual translate instead of transform with popIn`).not.toMatch(/\btransform\s*:\s*translate/i)
      }
    }
  })
})
