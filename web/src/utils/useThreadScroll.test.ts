import { computed, defineComponent, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import type { TurnView } from '@/kernel/types'
import {
  computeManualEdgeBounceVelocity,
  createJumpPlan,
  evalCrouchOffset,
  evalDampedSpring,
  evalGlideProgress,
} from './threadScrollPhysics'
import { useThreadScroll } from './useThreadScroll'
import ThreadScrollControls from '@/thread/ThreadScrollControls.vue'

function makeTurn(partial: Partial<TurnView> & { id: string }): TurnView {
  return {
    threadId: 'th-1',
    role: 'assistant',
    actorId: 'agent-1',
    content: '',
    status: 'done',
    createdAt: '2026-12-06T00:00:00Z',
    ...partial,
  }
}

function createMockScrollContainer(opts: {
  clientHeight: number
  scrollHeight: number
  scrollTop?: number
  allowOverscroll?: boolean
}) {
  const el = document.createElement('div')
  let _clientHeight = opts.clientHeight
  let _scrollHeight = opts.scrollHeight
  let _scrollTop = opts.scrollTop ?? 0
  const allowOverscroll = Boolean(opts.allowOverscroll)

  Object.defineProperty(el, 'clientHeight', {
    configurable: true,
    get: () => _clientHeight,
  })
  Object.defineProperty(el, 'scrollHeight', {
    configurable: true,
    get: () => _scrollHeight,
  })
  Object.defineProperty(el, 'scrollTop', {
    configurable: true,
    get: () => _scrollTop,
    set: (v: number) => {
      if (allowOverscroll) {
        _scrollTop = v
        return
      }
      const max = Math.max(0, _scrollHeight - _clientHeight)
      _scrollTop = Math.max(0, Math.min(v, max))
    },
  })

  // Simulate scrollTo immediately updating scrollTop in jsdom
  el.scrollTo = ((arg?: ScrollToOptions | number, y?: number) => {
    if (typeof arg === 'number') {
      el.scrollTop = y ?? 0
    } else if (arg && typeof arg.top === 'number') {
      el.scrollTop = arg.top
    }
    el.dispatchEvent(new Event('scroll'))
  }) as HTMLElement['scrollTo']

  return {
    el,
    setScrollHeight(h: number) {
      _scrollHeight = h
    },
    setClientHeight(h: number) {
      _clientHeight = h
    },
  }
}

function mountComposable(initialTurns: TurnView[], running = false) {
  const threadId = ref('th-1')
  const turns = ref<TurnView[]>(initialTurns)
  const isRunning = ref(running)
  const scrollEl = ref<HTMLElement | null>(null)
  const contentEl = ref<HTMLElement | null>(null)
  let api!: ReturnType<typeof useThreadScroll>

  const Host = defineComponent({
    setup() {
      api = useThreadScroll({
        scrollEl,
        contentEl,
        threadId: computed(() => threadId.value),
        turns: computed(() => turns.value),
        isRunning: computed(() => isRunning.value),
      })
      return () => null
    },
  })

  const wrapper = mount(Host)
  return { wrapper, threadId, turns, isRunning, scrollEl, contentEl, api }
}

function parseTranslateY(el: HTMLElement): number {
  const m = el.style.transform.match(/translate3d\(0(?:px)?,\s*([-\d.]+)px,\s*0(?:px)?\)/)
  return m ? Number(m[1]) : 0
}

describe('threadScrollPhysics', () => {
  it('maintains C1-continuous unimodal glide and bounded playful overshoot from tiny to huge threads', () => {
    for (const dist of [5, 50, 140, 450, 2400, 12000, 40000]) {
      const plan = createJumpPlan(dist)
      expect(plan.glideMs).toBeGreaterThanOrEqual(260)
      expect(plan.glideMs).toBeLessThanOrEqual(840)
      expect(plan.peakOvershootPx).toBeGreaterThan(0)
      expect(plan.peakOvershootPx).toBeLessThanOrEqual(22)

      // Glide endpoints exact
      expect(evalGlideProgress(0, plan.m0, plan.m1)).toBeCloseTo(0, 6)
      expect(evalGlideProgress(1, plan.m0, plan.m1)).toBeCloseTo(1, 6)

      // Strictly increasing progress and unimodal velocity
      const steps = 40
      let prev = 0
      const speeds: number[] = []
      for (let i = 1; i <= steps; i++) {
        const cur = evalGlideProgress(i / steps, plan.m0, plan.m1)
        expect(cur).toBeGreaterThan(prev)
        speeds.push(cur - prev)
        prev = cur
      }
      const peakIdx = speeds.indexOf(Math.max(...speeds))
      for (let i = 1; i <= peakIdx; i++) {
        expect(speeds[i]).toBeGreaterThanOrEqual(speeds[i - 1] - 1e-6)
      }
      for (let i = peakIdx + 1; i < speeds.length; i++) {
        expect(speeds[i]).toBeLessThanOrEqual(speeds[i - 1] + 1e-6)
      }

      // Crouch peaks cleanly at -prePx and exits at 0
      if (plan.prePx > 0) {
        expect(evalCrouchOffset(0, plan.prePx)).toBe(0)
        expect(evalCrouchOffset(2 / 3, plan.prePx)).toBeCloseTo(-plan.prePx, 3)
        expect(evalCrouchOffset(1, plan.prePx)).toBeCloseTo(0, 6)
      }

      // Spring overshoots positively, rebounds slightly negative on visible jumps, and settles cleanly
      const peakSample = evalDampedSpring(80, plan.landingVelocity, plan.omega0, plan.zeta)
      expect(peakSample.displacement).toBeGreaterThan(0)
      if (dist >= 50) {
        const reboundSample = evalDampedSpring(315, plan.landingVelocity, plan.omega0, plan.zeta)
        expect(reboundSample.displacement).toBeLessThan(0)
      }
      const settledSample = evalDampedSpring(800, plan.landingVelocity, plan.omega0, plan.zeta)
      expect(settledSample.settled).toBe(true)
      expect(settledSample.displacement).toBe(0)
    }

    expect(computeManualEdgeBounceVelocity(120)).toBeNull()
    expect(computeManualEdgeBounceVelocity(1600)).not.toBeNull()
  })
})

describe('useThreadScroll', () => {
  it('keeps a selected turn below the plan while new output arrives', async () => {
    const host = mountComposable([makeTurn({ id: 'old' })], true)
    const viewport = createMockScrollContainer({ clientHeight: 400, scrollHeight: 1400 })
    viewport.el.style.paddingTop = '100px'
    const content = document.createElement('div')
    const row = document.createElement('article')
    row.dataset.turnId = 'old'
    row.getBoundingClientRect = () => new DOMRect(0, 350 - viewport.el.scrollTop, 100, 40)
    content.append(row)
    viewport.el.append(content)
    host.scrollEl.value = viewport.el
    host.contentEl.value = content
    await nextTick()
    host.api.scrollToTurn('old')
    host.turns.value.push(makeTurn({ id: 'new', status: 'streaming' }))
    await nextTick()
    expect(viewport.el.scrollTop).toBe(250)
    expect(host.api.autoFollow.value).toBe(false)
    host.wrapper.unmount()
  })

  it('glides smoothly to top and bottom with playful crouch and spring cushion, then clears transform', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 2400 })
      const content = document.createElement('div')
      mock.el.appendChild(content)
      const { wrapper, scrollEl, contentEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hello' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long answer' }),
      ])

      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()

      expect(api.canScroll.value).toBe(true)
      expect(api.atBottom.value).toBe(true)
      expect(api.atTop.value).toBe(false)
      expect(api.scrollIntent.value).toBeNull()

      // Jump top -> brief playful crouch, smooth glide, elastic top cushion, then clean rest
      api.scrollToTop()
      expect(api.autoFollow.value).toBe(false)
      expect(api.scrollIntent.value).toBeNull()
      expect(api.jumpingDirection.value).toBe('top')

      const crouchOffsets: number[] = []
      const glideScrollTops: number[] = []
      const springOffsets: number[] = []
      for (let t = 0; t < 1500; t += 16) {
        vi.advanceTimersByTime(16)
        const ty = parseTranslateY(content)
        if (t < 84) crouchOffsets.push(ty)
        else if (mock.el.scrollTop > 0) glideScrollTops.push(mock.el.scrollTop)
        else if (ty !== 0) springOffsets.push(ty)
      }

      // Saw subtle upward anticipation crouch (< 0), smooth glide, positive downward top cushion (> 0), and playful negative rebound
      expect(Math.min(...crouchOffsets)).toBeLessThan(-1)
      expect(glideScrollTops.length).toBeGreaterThan(10)
      expect(Math.max(...springOffsets)).toBeGreaterThan(8)
      expect(Math.min(...springOffsets)).toBeLessThan(-0.5)
      expect(mock.el.scrollTop).toBe(0)
      expect(content.style.transform).toBe('')
      expect(content.style.willChange).toBe('')
      expect(api.atTop.value).toBe(true)
      expect(api.atBottom.value).toBe(false)
      expect(api.jumpingDirection.value).toBeNull()

      // Jump bottom -> smooth glide back down, elastic bottom cushion (< 0), then clean rest
      api.scrollToBottom()
      expect(api.autoFollow.value).toBe(true)
      expect(api.scrollIntent.value).toBeNull()
      const bottomSpringOffsets: number[] = []
      for (let t = 0; t < 1500; t += 16) {
        vi.advanceTimersByTime(16)
        if (mock.el.scrollTop === 2400) {
          const ty = parseTranslateY(content)
          if (ty !== 0) bottomSpringOffsets.push(ty)
        }
      }
      expect(Math.min(...bottomSpringOffsets)).toBeLessThan(-8)
      expect(Math.max(...bottomSpringOffsets)).toBeGreaterThan(0.5)
      expect(mock.el.scrollTop).toBe(2400)
      expect(content.style.transform).toBe('')
      expect(api.atBottom.value).toBe(true)
      expect(api.jumpingDirection.value).toBeNull()

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('tracks live streaming growth smoothly during scrollToBottom without abrupt mid-flight snap', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 200 })
      const content = document.createElement('div')
      mock.el.appendChild(content)
      const { wrapper, scrollEl, contentEl, turns, api } = mountComposable(
        [
          makeTurn({ id: 'u1', role: 'user', content: 'write essay' }),
          makeTurn({ id: 'a1', role: 'assistant', content: 'part 1', status: 'streaming' }),
        ],
        true,
      )

      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()
      mock.el.scrollTop = 200
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.autoFollow.value).toBe(false)

      api.scrollToBottom()
      vi.advanceTimersByTime(240)
      const midTop = mock.el.scrollTop
      expect(midTop).toBeGreaterThan(200)
      expect(midTop).toBeLessThan(2400)

      // Streaming content grows mid-glide: should NOT snap instantly to 2800
      mock.setScrollHeight(3400)
      turns.value = [
        turns.value[0],
        makeTurn({ id: 'a1', role: 'assistant', content: 'part 1 + more tokens', status: 'streaming' }),
      ]
      await nextTick()
      expect(mock.el.scrollTop).toBeLessThan(2600)
      expect(api.jumpingDirection.value).toBe('bottom')

      // Finish glide + settle smoothly onto the newly grown bottom (2800)
      vi.advanceTimersByTime(1400)
      expect(mock.el.scrollTop).toBe(2800)
      expect(content.style.transform).toBe('')
      expect(api.atBottom.value).toBe(true)
      expect(api.hasUnreadBelow.value).toBe(false)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('yields immediately when user wheels mid-jump and settles transform cleanly', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 2400 })
      const content = document.createElement('div')
      mock.el.appendChild(content)
      const { wrapper, scrollEl, contentEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hello' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long answer' }),
      ])

      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()

      api.scrollToTop()
      vi.advanceTimersByTime(220)
      const stoppedAt = mock.el.scrollTop
      expect(stoppedAt).toBeGreaterThan(100)
      expect(stoppedAt).toBeLessThan(2300)

      mock.el.dispatchEvent(new WheelEvent('wheel', { deltaY: 40 }))
      expect(api.jumpingDirection.value).toBeNull()

      vi.advanceTimersByTime(600)
      expect(mock.el.scrollTop).toBe(stoppedAt)
      expect(content.style.transform).toBe('')

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('respects prefers-reduced-motion by jumping immediately with zero transform', async () => {
    const matchMediaSpy = vi.spyOn(window, 'matchMedia').mockReturnValue({
      matches: true,
      media: '(prefers-reduced-motion: reduce)',
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    } as unknown as MediaQueryList)

    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 2400 })
      const content = document.createElement('div')
      mock.el.appendChild(content)
      const { wrapper, scrollEl, contentEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hello' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long answer' }),
      ])

      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()

      api.scrollToTop()
      expect(mock.el.scrollTop).toBe(0)
      expect(content.style.transform).toBe('')
      expect(api.atTop.value).toBe(true)

      wrapper.unmount()
    } finally {
      matchMediaSpy.mockRestore()
    }
  })

  it('adds a soft landing cushion on brisk manual wheel arrival at top edge', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 300 })
      const content = document.createElement('div')
      mock.el.appendChild(content)
      const { wrapper, scrollEl, contentEl } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hello' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long answer' }),
      ])

      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()
      vi.advanceTimersByTime(200)

      // Move off bottom first, then briskly wheel into top edge
      mock.el.scrollTop = 260
      mock.el.dispatchEvent(new Event('scroll'))
      vi.advanceTimersByTime(16)
      mock.el.dispatchEvent(new WheelEvent('wheel', { deltaY: -140 }))
      mock.el.scrollTop = 120
      mock.el.dispatchEvent(new Event('scroll'))
      vi.advanceTimersByTime(16)
      mock.el.dispatchEvent(new WheelEvent('wheel', { deltaY: -140 }))
      mock.el.scrollTop = 0
      mock.el.dispatchEvent(new Event('scroll'))

      let maxOffset = 0
      for (let t = 0; t < 700; t += 16) {
        vi.advanceTimersByTime(16)
        maxOffset = Math.max(maxOffset, parseTranslateY(content))
      }
      expect(maxOffset).toBeGreaterThan(3)
      expect(maxOffset).toBeLessThanOrEqual(16)
      expect(content.style.transform).toBe('')

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('reveals directional scrollIntent strictly on demand and auto-hides after idle while respecting hover', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 3000, scrollTop: 2400 })
      const { wrapper, scrollEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hello' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long answer' }),
      ])

      scrollEl.value = mock.el
      await nextTick()
      vi.advanceTimersByTime(200)

      // Idle initially -> no button
      expect(api.scrollIntent.value).toBeNull()

      // Scroll up -> shows top intent
      mock.el.scrollTop = 2200
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.scrollIntent.value).toBe('up')

      // Reaches top edge while scrolling up -> clears redundant top intent
      mock.el.scrollTop = 10
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.atTop.value).toBe(true)
      expect(api.scrollIntent.value).toBeNull()

      // Scroll down from top -> shows bottom intent
      mock.el.scrollTop = 300
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.scrollIntent.value).toBe('down')

      // Hovering keeps the button alive beyond normal idle timeout
      api.setControlHovered(true)
      vi.advanceTimersByTime(5000)
      expect(api.scrollIntent.value).toBe('down')

      // Leaving schedules graceful hide
      api.setControlHovered(false)
      vi.advanceTimersByTime(1000)
      expect(api.scrollIntent.value).toBeNull()

      // Scroll down again, then hit bottom -> clears redundant bottom intent
      mock.el.scrollTop = 900
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.scrollIntent.value).toBe('down')

      mock.el.scrollTop = 2390
      mock.el.dispatchEvent(new Event('scroll'))
      expect(api.atBottom.value).toBe(true)
      expect(api.scrollIntent.value).toBeNull()

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('infers upward reading intent even on a tiny upward scroll near bottom during streaming and resumes cleanly on downward scroll', async () => {
    const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 2000, scrollTop: 1400 })
    const { wrapper, scrollEl, turns, api } = mountComposable(
      [
        makeTurn({ id: 'u1', role: 'user', content: 'go' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'part 1', status: 'streaming' }),
      ],
      true,
    )

    scrollEl.value = mock.el
    await nextTick()
    expect(api.autoFollow.value).toBe(true)

    // User wheels up slightly (only 12px away from bottom, within REENGAGE_THRESHOLD!)
    mock.el.dispatchEvent(new WheelEvent('wheel', { deltaY: -20 }))
    mock.el.scrollTop = 1388
    mock.el.dispatchEvent(new Event('scroll'))
    expect(api.autoFollow.value).toBe(false)

    // Waterfall keeps streaming -> viewport stays rock-steady at 1388, never fights user
    mock.setScrollHeight(2600)
    turns.value = [
      turns.value[0],
      makeTurn({ id: 'a1', role: 'assistant', content: 'part 1 + part 2', status: 'streaming' }),
    ]
    await nextTick()
    expect(mock.el.scrollTop).toBe(1388)
    expect(api.hasUnreadBelow.value).toBe(true)

    // User manually scrolls down to the very bottom -> autoFollow seamlessly resumes
    mock.el.scrollTop = 2000
    mock.el.dispatchEvent(new Event('scroll'))
    expect(api.autoFollow.value).toBe(true)
    expect(api.hasUnreadBelow.value).toBe(false)

    mock.setScrollHeight(3000)
    turns.value = [
      turns.value[0],
      makeTurn({ id: 'a1', role: 'assistant', content: 'part 1 + part 2 + part 3', status: 'streaming' }),
    ]
    await nextTick()
    expect(mock.el.scrollTop).toBe(2400)

    wrapper.unmount()
  })

  it('ignores elastic overscroll bounce at bottom edge without false triggers', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({
        clientHeight: 600,
        scrollHeight: 2000,
        scrollTop: 1400,
        allowOverscroll: true,
      })
      const { wrapper, scrollEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'hi' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'reply' }),
      ])

      scrollEl.value = mock.el
      await nextTick()
      vi.advanceTimersByTime(200)

      // Overscroll past maxScroll and bounce back to maxScroll (1425 -> 1400)
      mock.el.scrollTop = 1425
      mock.el.dispatchEvent(new Event('scroll'))
      mock.el.scrollTop = 1400
      mock.el.dispatchEvent(new Event('scroll'))

      expect(api.autoFollow.value).toBe(true)
      expect(api.scrollIntent.value).toBeNull()

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('holds viewport steady while user selects text inside the thread during streaming', async () => {
    const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 1800, scrollTop: 1200 })
    const textNode = document.createTextNode('selected streaming text')
    mock.el.appendChild(textNode)

    const { wrapper, scrollEl, turns, api } = mountComposable(
      [
        makeTurn({ id: 'u1', role: 'user', content: 'explain' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'chunk 1', status: 'streaming' }),
      ],
      true,
    )

    scrollEl.value = mock.el
    await nextTick()
    expect(api.autoFollow.value).toBe(true)

    const getSelectionSpy = vi.spyOn(window, 'getSelection').mockReturnValue({
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: textNode,
      focusNode: textNode,
      toString: () => 'streaming text',
    } as unknown as Selection)

    try {
      mock.setScrollHeight(2300)
      turns.value = [
        turns.value[0],
        makeTurn({ id: 'a1', role: 'assistant', content: 'chunk 1 + chunk 2', status: 'streaming' }),
      ]
      await nextTick()

      // Viewport did NOT yank away from the active text selection
      expect(mock.el.scrollTop).toBe(1200)
      expect(api.autoFollow.value).toBe(false)
      expect(api.hasUnreadBelow.value).toBe(true)
    } finally {
      getSelectionSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('resets auto-follow and clears scroll intent on new user message and thread switch', async () => {
    const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 2000, scrollTop: 1400 })
    const { wrapper, scrollEl, threadId, turns, api } = mountComposable([
      makeTurn({ id: 'u1', role: 'user', content: 'q1' }),
      makeTurn({ id: 'a1', role: 'assistant', content: 'ans1' }),
    ])

    scrollEl.value = mock.el
    await nextTick()

    // Scroll up manually
    mock.el.scrollTop = 600
    mock.el.dispatchEvent(new Event('scroll'))
    expect(api.autoFollow.value).toBe(false)
    expect(api.scrollIntent.value).toBe('up')

    // Sending a new user message restores auto-follow and jumps to bottom
    mock.setScrollHeight(2400)
    turns.value = [...turns.value, makeTurn({ id: 'u2', role: 'user', content: 'q2' })]
    await nextTick()
    expect(api.autoFollow.value).toBe(true)
    expect(api.scrollIntent.value).toBeNull()
    expect(mock.el.scrollTop).toBe(1800)

    // Scroll up again, then switch thread -> resets cleanly
    mock.el.scrollTop = 500
    mock.el.dispatchEvent(new Event('scroll'))
    expect(api.autoFollow.value).toBe(false)
    threadId.value = 'th-2'
    await nextTick()
    expect(api.autoFollow.value).toBe(true)
    expect(api.scrollIntent.value).toBeNull()

    wrapper.unmount()
  })

  it('glides smoothly to top without abrupt teleporting even on ultra-long 40,000px threads', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 40000, scrollTop: 39400 })
      const content = document.createElement('div')
      mock.el.appendChild(content)

      const { wrapper, scrollEl, contentEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'huge thread' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'very long output' }),
      ])
      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()

      api.scrollToTop()
      vi.advanceTimersByTime(420)
      // Mid-glide: smoothly progressing, not stuck or abruptly teleported
      expect(mock.el.scrollTop).toBeGreaterThan(1000)
      expect(mock.el.scrollTop).toBeLessThan(35000)

      vi.advanceTimersByTime(1400)
      expect(mock.el.scrollTop).toBe(0)
      expect(content.style.transform).toBe('')
      expect(api.atTop.value).toBe(true)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('compensates seamlessly when content-visibility scroll-anchoring shifts scrollTop mid-glide', async () => {
    vi.useFakeTimers()
    try {
      const mock = createMockScrollContainer({ clientHeight: 600, scrollHeight: 4000, scrollTop: 3400 })
      const content = document.createElement('div')
      mock.el.appendChild(content)

      const { wrapper, scrollEl, contentEl, api } = mountComposable([
        makeTurn({ id: 'u1', role: 'user', content: 'early turn' }),
        makeTurn({ id: 'a1', role: 'assistant', content: 'long reply' }),
      ])
      scrollEl.value = mock.el
      contentEl.value = content
      await nextTick()

      api.scrollToTop()
      vi.advanceTimersByTime(260)
      const midTop = mock.el.scrollTop
      expect(midTop).toBeGreaterThan(200)
      expect(midTop).toBeLessThan(3200)

      // Simulate browser expanding offscreen `content-visibility: auto` turns above viewport
      // and scroll-anchoring scrollTop upward by +360px
      mock.setScrollHeight(4360)
      mock.el.scrollTop = midTop + 360
      mock.el.dispatchEvent(new Event('scroll'))

      // Jump must NOT abort; it re-anchors smoothly and finishes cleanly at 0
      expect(api.jumpingDirection.value).toBe('top')
      vi.advanceTimersByTime(1500)
      expect(mock.el.scrollTop).toBe(0)
      expect(content.style.transform).toBe('')
      expect(api.atTop.value).toBe(true)
      expect(api.jumpingDirection.value).toBeNull()

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('ThreadScrollControls', () => {
  it('stays hidden at rest and renders only the single directional jump orb on demand', async () => {
    const onTop = vi.fn()
    const onBottom = vi.fn()
    const onHoverChange = vi.fn()

    const wrapper = mount(ThreadScrollControls, {
      props: {
        canScroll: true,
        atTop: false,
        atBottom: true,
        scrollIntent: null,
        hasUnreadBelow: false,
        isStreaming: false,
        onTop,
        onBottom,
        'onHover-change': onHoverChange,
      },
    })

    // Idle -> completely clean canvas (zero buttons)
    expect(wrapper.find('button.dock-btn').exists()).toBe(false)

    // Scrolling up -> single jump-to-top button
    await wrapper.setProps({ atBottom: false, scrollIntent: 'up' })
    expect(wrapper.findAll('button.dock-btn')).toHaveLength(1)
    expect(wrapper.find('button.dock-btn').attributes('aria-label')).toBe('直达最顶端')
    await wrapper.find('button.dock-btn').trigger('click')
    expect(onTop).toHaveBeenCalledTimes(1)

    // Already at top while scrolling up -> hidden
    await wrapper.setProps({ atTop: true, scrollIntent: 'up' })
    expect(wrapper.find('button.dock-btn').exists()).toBe(false)

    // Scrolling down -> single jump-to-bottom button
    await wrapper.setProps({ atTop: false, atBottom: false, scrollIntent: 'down' })
    expect(wrapper.findAll('button.dock-btn')).toHaveLength(1)
    expect(wrapper.find('button.dock-btn').attributes('aria-label')).toBe('直达最底端')
    await wrapper.find('button.dock-btn').trigger('click')
    expect(onBottom).toHaveBeenCalledTimes(1)

    // Already at bottom while scrolling down -> hidden
    await wrapper.setProps({ atBottom: true, scrollIntent: 'down' })
    expect(wrapper.find('button.dock-btn').exists()).toBe(false)

    // Idle with unread streaming content below -> quiet bottom orb with unread pip, zero text banners
    await wrapper.setProps({ atBottom: false, scrollIntent: null, hasUnreadBelow: true, isStreaming: true })
    expect(wrapper.findAll('button.dock-btn')).toHaveLength(1)
    expect(wrapper.find('.unread-pip').exists()).toBe(true)
    expect(wrapper.text()).toBe('')

    wrapper.unmount()
  })
})
