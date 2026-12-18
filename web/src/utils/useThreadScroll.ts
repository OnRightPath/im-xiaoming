import {
  computed,
  onBeforeUnmount,
  ref,
  watch,
  type ComputedRef,
  type Ref,
} from 'vue'
import type { TurnView } from '@/kernel/types'
import {
  computeManualEdgeBounceVelocity,
  createJumpPlan,
  evalCrouchOffset,
  evalDampedSpring,
  evalGlideProgress,
  overshootToTranslateY,
  type JumpDirection,
} from './threadScrollPhysics'

export type ScrollIntent = 'up' | 'down' | null

export interface UseThreadScrollOptions {
  scrollEl: Ref<HTMLElement | null>
  contentEl: Ref<HTMLElement | null>
  threadId: ComputedRef<string>
  turns: ComputedRef<TurnView[]>
  isRunning: ComputedRef<boolean>
}

const CAN_SCROLL_THRESHOLD = 80
const EDGE_THRESHOLD = 36
const DISENGAGE_THRESHOLD = 48
const REENGAGE_THRESHOLD = 24
const PROGRAMMATIC_SUPPRESS_MS = 120
const UPWARD_INTENT_GRACE_MS = 400
const WHEEL_EDGE_CUSHION_WINDOW_MS = 450
const SCROLL_IDLE_DEBOUNCE_MS = 160
const REVEAL_DELTA_THRESHOLD = 14
const REVERSE_DELTA_THRESHOLD = 24
const INTENT_HIDE_DELAY_MS = 2200
const HOVER_LEAVE_HIDE_DELAY_MS = 850

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  )
}

function hasActiveSelectionInside(el: HTMLElement | null): boolean {
  if (!el || typeof window === 'undefined' || typeof window.getSelection !== 'function') {
    return false
  }
  const sel = window.getSelection()
  if (!sel || sel.isCollapsed || !sel.rangeCount) {
    return false
  }
  const anchor = sel.anchorNode
  const focus = sel.focusNode
  return Boolean((anchor && el.contains(anchor)) || (focus && el.contains(focus)))
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  const node = target as Element | null
  if (!node || typeof node.closest !== 'function') return false
  return Boolean(node.closest('button, a, input, textarea, select, [role="button"]'))
}

function buildSingleTurnSig(t: TurnView): string {
  // Intentionally omit `thinking.length` and `tool.rawOutput.length` because ThoughtBlock
  // and ToolTree are collapsed by default; when expanded, ResizeObserver on `contentEl`
  // captures actual height growth without 60Hz layout reads while collapsed.
  const toolsSig = t.tools?.length
    ? t.tools.map((tool) => `${tool.toolCallId}:${tool.status}`).join(',')
    : ''
  return [
    t.id,
    t.role,
    t.status,
    t.content?.length || 0,
    t.hasThinking || Boolean(t.thinking) ? 1 : 0,
    t.plan?.length || 0,
    t.permissions?.length || 0,
    t.askCards?.length || 0,
    toolsSig,
  ].join(':')
}

function buildTurnSignature(turns: TurnView[]): string {
  const len = turns.length
  if (len === 0) return '0'
  const parts: string[] = [String(len)]
  const tailStart = Math.max(0, len - 2)
  for (let i = 0; i < tailStart; i++) {
    if (turns[i].status === 'streaming') {
      parts.push(buildSingleTurnSig(turns[i]))
    }
  }
  for (let i = tailStart; i < len; i++) {
    parts.push(buildSingleTurnSig(turns[i]))
  }
  return parts.join('|')
}

export function useThreadScroll(options: UseThreadScrollOptions) {
  const { scrollEl, contentEl, threadId, turns, isRunning } = options

  const autoFollow = ref(true)
  const canScroll = ref(false)
  const atTop = ref(true)
  const atBottom = ref(true)
  const hasUnreadBelow = ref(false)
  const isScrolling = ref(false)
  const scrollIntent = ref<ScrollIntent>(null)
  const jumpingDirection = ref<JumpDirection | null>(null)

  const isStreaming = computed(
    () => isRunning.value || turns.value.some((t) => t.status === 'streaming'),
  )

  let programmaticJump: JumpDirection | null = null
  let programmaticPhase: 'crouch' | 'glide' | 'spring' | null = null
  let jumpRafId: number | null = null
  let edgeSpringRafId: number | null = null
  let edgeSpringDir: JumpDirection | null = null
  let decayRafId: number | null = null
  let activeTransformEl: HTMLElement | null = null
  let currentVisualOffsetY = 0
  let prevWrittenScrollTop = 0
  let lastWrittenScrollTop = 0
  let lastJumpScrollHeight = 0
  let lastManualScrollAt = 0
  let manualVelocityPxPerSec = 0
  let lastWheelAt = 0
  let lastWheelDir: 'up' | 'down' | null = null
  let scrollIdleTimer: ReturnType<typeof setTimeout> | null = null
  let lastScrollEventAt = 0
  let intentHideTimer: ReturnType<typeof setTimeout> | null = null
  let intentHideDeadline = 0
  let pendingContentGrowthRafId: number | null = null
  let pendingFromNewContent = false
  let windowResizeRafId: number | null = null
  let lastObservedContentHeight = -1
  let suppressScrollUntil = 0
  let upwardIntentUntil = 0
  let lastClampedScrollTop = 0
  let lastScrollHeight = 0
  let accumDir: 'up' | 'down' | null = null
  let accumDelta = 0
  let controlHovered = false
  let isPointerDownInScroll = false
  let touchStartY: number | null = null
  let touchLastY: number | null = null
  let resizeObserver: ResizeObserver | null = null
  let boundScrollEl: HTMLElement | null = null
  let prevThreadId = threadId.value
  let prevLastTurnId = turns.value[turns.value.length - 1]?.id || ''

  interface ScrollMetrics {
    scrollHeight: number
    clientHeight: number
    maxScroll: number
    clamped: number
    distFromBottom: number
  }

  function readMetrics(el: HTMLElement): ScrollMetrics {
    const scrollHeight = el.scrollHeight
    const clientHeight = el.clientHeight
    const maxScroll = Math.max(0, scrollHeight - clientHeight)
    const clamped = Math.max(0, Math.min(maxScroll, el.scrollTop))
    const distFromBottom = Math.max(0, maxScroll - clamped)
    return { scrollHeight, clientHeight, maxScroll, clamped, distFromBottom }
  }

  function applyMetrics(m: ScrollMetrics) {
    canScroll.value = m.maxScroll > CAN_SCROLL_THRESHOLD
    atTop.value = m.clamped <= EDGE_THRESHOLD
    atBottom.value = m.distFromBottom <= EDGE_THRESHOLD
    lastScrollHeight = m.scrollHeight
  }

  function applyContentOffset(offsetY: number) {
    const el = contentEl.value
    if (!el) return
    if (activeTransformEl && activeTransformEl !== el) {
      activeTransformEl.style.transform = ''
      activeTransformEl.style.willChange = ''
    }
    activeTransformEl = el
    currentVisualOffsetY = offsetY
    if (Math.abs(offsetY) < 0.05) {
      el.style.transform = ''
      return
    }
    if (el.style.willChange !== 'transform') {
      el.style.willChange = 'transform'
    }
    el.style.transform = `translate3d(0, ${offsetY.toFixed(2)}px, 0)`
  }

  function clearContentOffset() {
    if (decayRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(decayRafId)
      decayRafId = null
    }
    currentVisualOffsetY = 0
    const el = activeTransformEl ?? contentEl.value
    if (el) {
      el.style.transform = ''
      el.style.willChange = ''
    }
    activeTransformEl = null
  }

  function releaseContentOffsetSmoothly() {
    if (Math.abs(currentVisualOffsetY) < 0.8 || typeof requestAnimationFrame !== 'function') {
      clearContentOffset()
      return
    }
    if (decayRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(decayRafId)
      decayRafId = null
    }
    let lastAt = performance.now()
    const stepDecay = () => {
      const now = performance.now()
      const dt = Math.min(48, Math.max(4, now - lastAt))
      lastAt = now
      const next = currentVisualOffsetY * Math.exp(-dt / 38)
      if (Math.abs(next) < 0.2) {
        decayRafId = null
        clearContentOffset()
        return
      }
      applyContentOffset(next)
      decayRafId = requestAnimationFrame(stepDecay)
    }
    decayRafId = requestAnimationFrame(stepDecay)
  }

  function clearEdgeSpring(immediate = true) {
    edgeSpringDir = null
    if (edgeSpringRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(edgeSpringRafId)
      edgeSpringRafId = null
    }
    if (immediate) {
      clearContentOffset()
    } else {
      releaseContentOffsetSmoothly()
    }
  }

  function startEdgeSpring(
    direction: JumpDirection,
    initialVelocity: number,
    omega0: number,
    zeta: number,
  ) {
    if (!contentEl.value || prefersReducedMotion() || typeof requestAnimationFrame !== 'function') {
      return
    }
    clearEdgeSpring(true)
    edgeSpringDir = direction
    const originAt = performance.now()
    const stepSpring = () => {
      if (edgeSpringDir !== direction) return
      const elapsed = Math.max(0, performance.now() - originAt)
      const state = evalDampedSpring(elapsed, initialVelocity, omega0, zeta)
      if (state.settled) {
        clearEdgeSpring(true)
        return
      }
      applyContentOffset(overshootToTranslateY(direction, state.displacement))
      edgeSpringRafId = requestAnimationFrame(stepSpring)
    }
    edgeSpringRafId = requestAnimationFrame(stepSpring)
  }

  function clearProgrammaticJump(releaseSmooth = false) {
    programmaticJump = null
    programmaticPhase = null
    jumpingDirection.value = null
    if (jumpRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(jumpRafId)
      jumpRafId = null
    }
    if (releaseSmooth) {
      releaseContentOffsetSmoothly()
    } else {
      clearContentOffset()
    }
  }

  function clearIntentHideTimer() {
    if (intentHideTimer !== null) {
      clearTimeout(intentHideTimer)
      intentHideTimer = null
    }
    intentHideDeadline = 0
  }

  function clearScrollIntent() {
    clearIntentHideTimer()
    scrollIntent.value = null
    accumDir = null
    accumDelta = 0
  }

  function scheduleIntentHide(delay = INTENT_HIDE_DELAY_MS) {
    if (controlHovered || scrollIntent.value === null) {
      clearIntentHideTimer()
      return
    }
    const now = performance.now()
    const nextDeadline = now + delay
    // Avoid clearing/recreating timers on every scroll tick when extending the deadline.
    if (intentHideTimer !== null && nextDeadline >= intentHideDeadline) {
      intentHideDeadline = nextDeadline
      return
    }
    clearIntentHideTimer()
    intentHideDeadline = nextDeadline
    const onTimer = () => {
      intentHideTimer = null
      if (controlHovered || scrollIntent.value === null) {
        intentHideDeadline = 0
        return
      }
      const remaining = intentHideDeadline - performance.now()
      if (remaining > 4) {
        intentHideTimer = setTimeout(onTimer, remaining)
        return
      }
      intentHideDeadline = 0
      scrollIntent.value = null
      accumDir = null
      accumDelta = 0
    }
    intentHideTimer = setTimeout(onTimer, delay)
  }

  function markScrollingActivity() {
    lastScrollEventAt = performance.now()
    if (!isScrolling.value) {
      isScrolling.value = true
    }
    if (scrollIdleTimer !== null) return
    const checkIdle = () => {
      scrollIdleTimer = null
      const remaining = SCROLL_IDLE_DEBOUNCE_MS - (performance.now() - lastScrollEventAt)
      if (remaining > 4) {
        scrollIdleTimer = setTimeout(checkIdle, remaining)
      } else {
        isScrolling.value = false
      }
    }
    scrollIdleTimer = setTimeout(checkIdle, SCROLL_IDLE_DEBOUNCE_MS)
  }

  function setControlHovered(hovered: boolean) {
    controlHovered = hovered
    if (hovered) {
      clearIntentHideTimer()
    } else if (scrollIntent.value !== null) {
      scheduleIntentHide(HOVER_LEAVE_HIDE_DELAY_MS)
    }
  }

  function updateMetrics(): ScrollMetrics | null {
    const el = scrollEl.value
    if (!el) {
      canScroll.value = false
      atTop.value = true
      atBottom.value = true
      return null
    }
    const m = readMetrics(el)
    applyMetrics(m)
    return m
  }

  function pinToBottomInstant(existingMetrics?: ScrollMetrics) {
    const el = scrollEl.value
    if (!el) return
    const m = existingMetrics ?? readMetrics(el)
    suppressScrollUntil = performance.now() + PROGRAMMATIC_SUPPRESS_MS
    if (m.distFromBottom > 0.5) {
      el.scrollTop = m.scrollHeight
    }
    lastClampedScrollTop = m.maxScroll
    hasUnreadBelow.value = false
    canScroll.value = m.maxScroll > CAN_SCROLL_THRESHOLD
    atTop.value = m.maxScroll <= EDGE_THRESHOLD
    atBottom.value = true
    lastScrollHeight = m.scrollHeight
  }

  function startSmoothJump(direction: JumpDirection) {
    const el = scrollEl.value
    if (!el) return
    clearEdgeSpring(true)
    clearProgrammaticJump(false)
    const m0 = readMetrics(el)
    const startTop = m0.clamped
    const initialTarget = direction === 'top' ? 0 : m0.maxScroll
    const distance = Math.abs(initialTarget - startTop)

    if (prefersReducedMotion() || typeof requestAnimationFrame !== 'function') {
      suppressScrollUntil = performance.now() + PROGRAMMATIC_SUPPRESS_MS
      el.scrollTop = initialTarget
      const m = readMetrics(el)
      lastClampedScrollTop = m.clamped
      if (direction === 'bottom') {
        hasUnreadBelow.value = false
      }
      applyMetrics(m)
      return
    }

    const plan = createJumpPlan(distance)
    const hasContentTransform = Boolean(contentEl.value)
    const preMs = hasContentTransform ? plan.preMs : 0
    const prePx = hasContentTransform ? plan.prePx : 0
    const glideMs = plan.glideMs
    let effectiveStartTop = startTop
    let prevProgress = 0

    programmaticJump = direction
    jumpingDirection.value = direction
    programmaticPhase = preMs > 0 ? 'crouch' : glideMs > 0 ? 'glide' : hasContentTransform ? 'spring' : null
    prevWrittenScrollTop = startTop
    lastWrittenScrollTop = startTop
    lastJumpScrollHeight = m0.scrollHeight

    const originAt = performance.now()

    const step = () => {
      if (programmaticJump !== direction) return
      const targetEl = scrollEl.value
      if (!targetEl) {
        clearProgrammaticJump(false)
        return
      }
      const now = performance.now()
      const elapsed = Math.max(0, now - originAt)
      const currentMetrics = readMetrics(targetEl)
      const liveTarget = direction === 'top' ? 0 : currentMetrics.maxScroll

      // Compensate seamlessly if offscreen `content-visibility: auto` turns expanded
      // and browser scroll-anchoring shifted `scrollTop` mid-glide (zero visual snap!)
      const heightChanged = Math.abs(currentMetrics.scrollHeight - lastJumpScrollHeight) > 2
      if (heightChanged) {
        lastJumpScrollHeight = currentMetrics.scrollHeight
        if (programmaticPhase === 'glide' && prevProgress < 0.96) {
          const anchorShift = currentMetrics.clamped - lastWrittenScrollTop
          if (Math.abs(anchorShift) > 2) {
            const remaining = Math.max(0.04, 1 - prevProgress)
            effectiveStartTop =
              direction === 'top'
                ? currentMetrics.clamped / remaining
                : (currentMetrics.clamped - liveTarget * prevProgress) / remaining
            prevWrittenScrollTop = currentMetrics.clamped
            lastWrittenScrollTop = currentMetrics.clamped
          }
        } else if (programmaticPhase === 'crouch') {
          effectiveStartTop = currentMetrics.clamped
          prevWrittenScrollTop = currentMetrics.clamped
          lastWrittenScrollTop = currentMetrics.clamped
        }
      }

      // Stage 1: Playful micro-anticipation crouch (GPU translate3d only)
      if (preMs > 0 && elapsed < preMs) {
        programmaticPhase = 'crouch'
        const crouchDisp = evalCrouchOffset(elapsed / preMs, prePx)
        applyContentOffset(overshootToTranslateY(direction, crouchDisp))
        jumpRafId = requestAnimationFrame(step)
        return
      }

      // Stage 2: Silky front-loaded unimodal glide tracking live bottom & content-visibility layout
      const glideElapsed = elapsed - preMs
      if (glideMs > 0 && glideElapsed < glideMs) {
        if (programmaticPhase === 'crouch') {
          applyContentOffset(0)
        }
        programmaticPhase = 'glide'
        const progress = evalGlideProgress(glideElapsed / glideMs, plan.m0, plan.m1)
        prevProgress = progress
        const nextTop = effectiveStartTop + (liveTarget - effectiveStartTop) * progress
        prevWrittenScrollTop = lastWrittenScrollTop
        lastWrittenScrollTop = nextTop
        suppressScrollUntil = now + PROGRAMMATIC_SUPPRESS_MS
        targetEl.scrollTop = nextTop
        const updated = readMetrics(targetEl)
        lastJumpScrollHeight = updated.scrollHeight
        lastClampedScrollTop = updated.clamped
        applyMetrics(updated)
        jumpRafId = requestAnimationFrame(step)
        return
      }

      // Exact boundary arrival before/during spring cushion
      if (programmaticPhase !== 'spring') {
        prevWrittenScrollTop = lastWrittenScrollTop
        lastWrittenScrollTop = liveTarget
        suppressScrollUntil = now + PROGRAMMATIC_SUPPRESS_MS
        targetEl.scrollTop = liveTarget
        const arrived = readMetrics(targetEl)
        lastJumpScrollHeight = arrived.scrollHeight
        lastClampedScrollTop = arrived.clamped
        applyMetrics(arrived)
        if (direction === 'bottom') {
          hasUnreadBelow.value = false
        }
        if (!hasContentTransform) {
          clearProgrammaticJump(false)
          return
        }
        programmaticPhase = 'spring'
      } else if (direction === 'bottom' && currentMetrics.distFromBottom > 0.5) {
        prevWrittenScrollTop = lastWrittenScrollTop
        lastWrittenScrollTop = currentMetrics.maxScroll
        suppressScrollUntil = now + PROGRAMMATIC_SUPPRESS_MS
        targetEl.scrollTop = currentMetrics.maxScroll
        const pinned = readMetrics(targetEl)
        lastJumpScrollHeight = pinned.scrollHeight
        lastClampedScrollTop = pinned.clamped
        applyMetrics(pinned)
      } else if (direction === 'top' && currentMetrics.clamped > 1) {
        // Offscreen turn near top finished expanding during spring settle: keep top anchored cleanly
        prevWrittenScrollTop = lastWrittenScrollTop
        lastWrittenScrollTop = 0
        suppressScrollUntil = now + PROGRAMMATIC_SUPPRESS_MS
        targetEl.scrollTop = 0
        const pinned = readMetrics(targetEl)
        lastJumpScrollHeight = pinned.scrollHeight
        lastClampedScrollTop = pinned.clamped
        applyMetrics(pinned)
      }

      // Stage 3: Damped harmonic spring cushion with exact C1 arrival velocity
      const springElapsed = Math.max(0, elapsed - preMs - glideMs)
      const spring = evalDampedSpring(
        springElapsed,
        plan.landingVelocity,
        plan.omega0,
        plan.zeta,
      )
      if (spring.settled) {
        clearProgrammaticJump(false)
        updateMetrics()
        return
      }
      applyContentOffset(overshootToTranslateY(direction, spring.displacement))
      jumpRafId = requestAnimationFrame(step)
    }

    jumpRafId = requestAnimationFrame(step)
  }

  function scrollToTurn(id: string) {
    const viewport = scrollEl.value
    const row = Array.from(contentEl.value?.querySelectorAll<HTMLElement>('[data-turn-id]') ?? [])
      .find(element => element.dataset.turnId === id)
    if (!viewport || !row) return
    onUserUpwardIntent()
    clearScrollIntent()
    viewport.scrollTop += row.getBoundingClientRect().top - viewport.getBoundingClientRect().top
      - parseFloat(getComputedStyle(viewport).paddingTop || '0')
    updateMetrics()
    autoFollow.value = atBottom.value
  }

  function scrollToTop() {
    controlHovered = false
    clearScrollIntent()
    upwardIntentUntil = performance.now() + UPWARD_INTENT_GRACE_MS
    autoFollow.value = false
    startSmoothJump('top')
  }

  function scrollToBottom() {
    controlHovered = false
    clearScrollIntent()
    upwardIntentUntil = 0
    autoFollow.value = true
    hasUnreadBelow.value = false
    startSmoothJump('bottom')
  }

  function onUserUpwardIntent() {
    if (programmaticJump !== null) {
      clearProgrammaticJump(true)
    }
    suppressScrollUntil = 0
    upwardIntentUntil = performance.now() + UPWARD_INTENT_GRACE_MS
    if (autoFollow.value) {
      autoFollow.value = false
    }
  }

  function onWheel(e: WheelEvent) {
    if (e.deltaY !== 0) {
      lastWheelAt = performance.now()
      lastWheelDir = e.deltaY < 0 ? 'up' : 'down'
    }
    if (programmaticJump !== null && e.deltaY !== 0) {
      clearProgrammaticJump(true)
    }
    if (e.deltaY < 0) {
      onUserUpwardIntent()
    } else if (e.deltaY > 0) {
      upwardIntentUntil = 0
      const el = scrollEl.value
      if (el && !autoFollow.value && readMetrics(el).distFromBottom <= REENGAGE_THRESHOLD) {
        autoFollow.value = true
        hasUnreadBelow.value = false
      }
    }
  }

  function onPointerDown(e: PointerEvent) {
    if (e.button !== 0 && e.pointerType === 'mouse') return
    if (isInteractiveTarget(e.target)) return
    isPointerDownInScroll = true
    if (programmaticJump !== null) {
      clearProgrammaticJump(true)
    }
  }

  function onPointerRelease() {
    isPointerDownInScroll = false
  }

  function onTouchStart(e: TouchEvent) {
    if (programmaticJump !== null) {
      clearProgrammaticJump(true)
    }
    const y = e.touches[0]?.clientY ?? null
    touchStartY = y
    touchLastY = y
  }

  function onTouchMove(e: TouchEvent) {
    if (touchStartY === null) return
    const currentY = e.touches[0]?.clientY
    if (currentY === undefined) return
    const totalDelta = currentY - touchStartY
    const stepDelta = touchLastY !== null ? currentY - touchLastY : totalDelta
    touchLastY = currentY

    // Finger dragging downward scrolls viewport upward toward older messages
    if (totalDelta > 6 || stepDelta > 4) {
      onUserUpwardIntent()
    } else if (totalDelta < -6 || stepDelta < -4) {
      upwardIntentUntil = 0
      if (programmaticJump === 'top') {
        clearProgrammaticJump(true)
      }
    }
  }

  function onTouchEnd() {
    touchStartY = null
    touchLastY = null
  }

  const positions = new Map<string, number>()
  let restoreId = ''
  function restorePosition() {
    const el = scrollEl.value
    if (!el || !restoreId || restoreId !== threadId.value || !turns.value.length) return
    const position = positions.get(restoreId)
    if (position === undefined) return
    if (el.scrollHeight <= el.clientHeight && position > 0) return
    restoreId = ''
    autoFollow.value = false
    el.scrollTop = position
    applyMetrics(readMetrics(el))
  }

  function onScroll() {
    const el = scrollEl.value
    if (!el) return

    // Fast-exit synthetic scroll events triggered by our own pinToBottomInstant() during
    // streaming: avoids layout reads, avoids setting `isScrolling = true`, and avoids timer churn.
    if (programmaticJump === null && performance.now() < suppressScrollUntil) {
      const rawTop = el.scrollTop
      if (Math.abs(rawTop - lastClampedScrollTop) <= 2) {
        return
      }
      suppressScrollUntil = 0
    }

    const m = readMetrics(el)
    if (!restoreId && threadId.value && programmaticJump === null) {
      if (m.distFromBottom > REENGAGE_THRESHOLD) positions.set(threadId.value, m.clamped)
      else positions.delete(threadId.value)
    }
    applyMetrics(m)
    const { clamped, distFromBottom } = m

    if (programmaticJump !== null) {
      // Ignore layout-driven scroll anchoring shifts (e.g. `content-visibility: auto` turns
      // expanding offscreen during upward glide); the rAF loop smoothly re-anchors to them.
      const heightShifted = Math.abs(m.scrollHeight - lastJumpScrollHeight) > 2
      const bandMin = Math.min(prevWrittenScrollTop, lastWrittenScrollTop) - 24
      const bandMax = Math.max(prevWrittenScrollTop, lastWrittenScrollTop) + 24
      const clampedAtTargetEdge =
        (programmaticJump === 'bottom' && distFromBottom <= 1) ||
        (programmaticJump === 'top' && clamped <= 1)
      const outsideBand =
        !heightShifted && !clampedAtTargetEdge && (clamped < bandMin || clamped > bandMax)
      if (!isPointerDownInScroll && !outsideBand) {
        lastClampedScrollTop = clamped
        return
      }
      // User grabbed the scrollbar or scrolled via keyboard mid-jump: yield immediately
      clearProgrammaticJump(true)
    }

    markScrollingActivity()

    const now = performance.now()
    const prevClamped = lastClampedScrollTop
    const delta = clamped - prevClamped
    lastClampedScrollTop = clamped

    const dt = now - lastManualScrollAt
    lastManualScrollAt = now
    if (dt > 120 || dt <= 0) {
      manualVelocityPxPerSec = delta !== 0 ? (delta / 55) * 1000 : 0
    } else {
      const inst = (delta / Math.max(dt, 8)) * 1000
      manualVelocityPxPerSec = manualVelocityPxPerSec * 0.45 + inst * 0.55
    }

    // Playful impact cushion when briskly wheel-scrolling into the top or bottom edge
    const nativeOverscrolled = el.scrollTop < -0.5 || el.scrollTop > m.maxScroll + 0.5
    if (nativeOverscrolled) {
      if (edgeSpringDir !== null) clearEdgeSpring(true)
    } else if (
      edgeSpringDir === 'top' && clamped > 1 ||
      edgeSpringDir === 'bottom' && distFromBottom > 1
    ) {
      clearEdgeSpring(false)
    } else if (
      canScroll.value &&
      Math.abs(delta) >= 1 &&
      !isPointerDownInScroll &&
      !hasActiveSelectionInside(el) &&
      now - lastWheelAt < WHEEL_EDGE_CUSHION_WINDOW_MS
    ) {
      if (prevClamped > 0.5 && clamped <= 0.5 && lastWheelDir === 'up') {
        const bounce = computeManualEdgeBounceVelocity(manualVelocityPxPerSec)
        if (bounce) {
          startEdgeSpring('top', bounce.initialVelocity, bounce.omega0, bounce.zeta)
        }
      } else if (
        prevClamped < m.maxScroll - 0.5 &&
        clamped >= m.maxScroll - 0.5 &&
        lastWheelDir === 'down'
      ) {
        const bounce = computeManualEdgeBounceVelocity(manualVelocityPxPerSec)
        if (bounce) {
          startEdgeSpring('bottom', bounce.initialVelocity, bounce.omega0, bounce.zeta)
        }
      }
    }

    // 1. Infer reading vs following intent automatically
    if (delta < -1) {
      upwardIntentUntil = performance.now() + UPWARD_INTENT_GRACE_MS
      autoFollow.value = false
    } else {
      if (delta > 1) {
        upwardIntentUntil = 0
      }
      if (distFromBottom > DISENGAGE_THRESHOLD) {
        autoFollow.value = false
      } else if (distFromBottom <= REENGAGE_THRESHOLD && performance.now() >= upwardIntentUntil) {
        hasUnreadBelow.value = false
        autoFollow.value = true
      }
    }

    // 2. Expose directional jump affordance strictly on demand
    if (!canScroll.value) {
      clearScrollIntent()
      return
    }

    if (Math.abs(delta) >= 1) {
      const dir: 'up' | 'down' = delta < 0 ? 'up' : 'down'
      if (dir === accumDir) {
        accumDelta += Math.abs(delta)
      } else {
        accumDir = dir
        accumDelta = Math.abs(delta)
      }

      if ((dir === 'up' && atTop.value) || (dir === 'down' && atBottom.value)) {
        clearScrollIntent()
        return
      }

      const threshold =
        scrollIntent.value !== null && scrollIntent.value !== dir
          ? REVERSE_DELTA_THRESHOLD
          : REVEAL_DELTA_THRESHOLD

      if (accumDelta >= threshold) {
        scrollIntent.value = dir
        scheduleIntentHide()
      } else if (scrollIntent.value === dir) {
        scheduleIntentHide()
      }
    } else if (
      (scrollIntent.value === 'up' && atTop.value) ||
      (scrollIntent.value === 'down' && atBottom.value)
    ) {
      clearScrollIntent()
    }
  }

  function handleContentGrowth(fromNewContent: boolean) {
    const el = scrollEl.value
    if (!el) return
    const prevHeight = lastScrollHeight
    const m = readMetrics(el)
    const grew = m.scrollHeight > prevHeight + 2
    const userHoldingViewport = isPointerDownInScroll || hasActiveSelectionInside(el)

    if (autoFollow.value && !userHoldingViewport) {
      if (programmaticJump === 'bottom') {
        // Keep the smooth bottom glide / spring settle alive; rAF tracks live maxScroll
        applyMetrics(m)
        return
      }
      pinToBottomInstant(m)
      return
    }

    // User scrolled up or is actively selecting/holding text: keep viewport steady
    applyMetrics(m)
    const { distFromBottom } = m

    if (userHoldingViewport && grew && distFromBottom > EDGE_THRESHOLD) {
      autoFollow.value = false
    }

    const hasFreshStreamOrReply = isStreaming.value || fromNewContent
    if (
      hasFreshStreamOrReply &&
      (grew || (fromNewContent && isStreaming.value)) &&
      distFromBottom > EDGE_THRESHOLD
    ) {
      hasUnreadBelow.value = true
    }
  }

  function cancelPendingContentGrowth() {
    if (pendingContentGrowthRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(pendingContentGrowthRafId)
    }
    pendingContentGrowthRafId = null
  }

  function scheduleFallbackContentGrowth() {
    pendingFromNewContent = true
    if (typeof requestAnimationFrame !== 'function') {
      const fromNew = pendingFromNewContent
      pendingFromNewContent = false
      handleContentGrowth(fromNew)
      return
    }
    if (pendingContentGrowthRafId !== null) return
    pendingContentGrowthRafId = requestAnimationFrame(() => {
      pendingContentGrowthRafId = null
      const fromNew = pendingFromNewContent
      pendingFromNewContent = false
      handleContentGrowth(fromNew)
    })
  }

  function bindScrollListeners(el: HTMLElement | null) {
    if (boundScrollEl) {
      boundScrollEl.removeEventListener('scroll', onScroll)
      boundScrollEl.removeEventListener('wheel', onWheel)
      boundScrollEl.removeEventListener('pointerdown', onPointerDown)
      boundScrollEl.removeEventListener('touchstart', onTouchStart)
      boundScrollEl.removeEventListener('touchmove', onTouchMove)
      boundScrollEl.removeEventListener('touchend', onTouchEnd)
      boundScrollEl = null
    }
    if (!el) return
    el.addEventListener('scroll', onScroll, { passive: true })
    el.addEventListener('wheel', onWheel, { passive: true })
    el.addEventListener('pointerdown', onPointerDown, { passive: true })
    el.addEventListener('touchstart', onTouchStart, { passive: true })
    el.addEventListener('touchmove', onTouchMove, { passive: true })
    el.addEventListener('touchend', onTouchEnd, { passive: true })
    boundScrollEl = el
    const m = readMetrics(el)
    lastClampedScrollTop = m.clamped
    applyMetrics(m)
  }

  function bindResizeObserver(el: HTMLElement | null) {
    if (resizeObserver) {
      resizeObserver.disconnect()
      resizeObserver = null
    }
    lastObservedContentHeight = -1
    if (!el || typeof ResizeObserver === 'undefined') return
    resizeObserver = new ResizeObserver((entries) => {
      const h = entries[entries.length - 1]?.contentRect?.height
      if (typeof h === 'number') {
        if (Math.abs(h - lastObservedContentHeight) < 1 && !pendingFromNewContent) return
        lastObservedContentHeight = h
      }
      // ResizeObserver runs right after the browser's natural layout pass (before paint),
      // so reading scroll metrics here incurs zero forced synchronous reflow and paints
      // already-pinned scrollTop in the same frame.
      cancelPendingContentGrowth()
      const fromNew = pendingFromNewContent
      pendingFromNewContent = false
      handleContentGrowth(fromNew)
    })
    resizeObserver.observe(el)
  }

  function onWindowResize() {
    if (typeof requestAnimationFrame !== 'function') {
      if (autoFollow.value && !isPointerDownInScroll && !hasActiveSelectionInside(scrollEl.value)) {
        pinToBottomInstant()
      } else {
        updateMetrics()
      }
      return
    }
    if (windowResizeRafId !== null) return
    windowResizeRafId = requestAnimationFrame(() => {
      windowResizeRafId = null
      if (autoFollow.value && !isPointerDownInScroll && !hasActiveSelectionInside(scrollEl.value)) {
        pinToBottomInstant()
      } else {
        updateMetrics()
      }
    })
  }

  if (typeof window !== 'undefined') {
    window.addEventListener('resize', onWindowResize, { passive: true })
    window.addEventListener('pointerup', onPointerRelease, { passive: true })
    window.addEventListener('pointercancel', onPointerRelease, { passive: true })
  }

  watch(
    scrollEl,
    (el) => {
      bindScrollListeners(el)
      if (el && autoFollow.value) {
        pinToBottomInstant()
      }
    },
    { immediate: true, flush: 'post' },
  )

  watch(
    contentEl,
    (el) => {
      if (activeTransformEl && activeTransformEl !== el) {
        clearContentOffset()
      }
      bindResizeObserver(el)
    },
    { immediate: true, flush: 'post' },
  )

  // Reset scroll state cleanly when switching threads
  watch(
    threadId,
    (nextId) => {
      prevThreadId = nextId
      prevLastTurnId = turns.value[turns.value.length - 1]?.id || ''
      clearEdgeSpring(true)
      clearProgrammaticJump(false)
      controlHovered = false
      clearScrollIntent()
      upwardIntentUntil = 0
      restoreId = positions.has(nextId) ? nextId : ''
      autoFollow.value = !restoreId
      hasUnreadBelow.value = false
      if (restoreId) requestAnimationFrame(restorePosition)
      else pinToBottomInstant()
    },
    { flush: 'post' },
  )

  // Track waterfall updates across text, thinking, tools, plans, permissions, and new user turns
  watch(
    () => buildTurnSignature(turns.value),
    () => {
      const currentThreadId = threadId.value
      if (restoreId) requestAnimationFrame(restorePosition)
      const lastTurn = turns.value[turns.value.length - 1]
      const lastId = lastTurn?.id || ''

      const newUserTurnInSameThread =
        currentThreadId === prevThreadId &&
        Boolean(lastTurn) &&
        lastTurn.role === 'user' &&
        lastId !== prevLastTurnId

      prevThreadId = currentThreadId
      prevLastTurnId = lastId

      if (newUserTurnInSameThread) {
        clearEdgeSpring(true)
        clearProgrammaticJump(false)
        controlHovered = false
        clearScrollIntent()
        upwardIntentUntil = 0
        autoFollow.value = true
        hasUnreadBelow.value = false
        pinToBottomInstant()
        return
      }

      if (resizeObserver) {
        // Defer to ResizeObserver (fires after natural layout in this same frame) with rAF fallback
        // for non-height-changing updates, avoiding forced synchronous reflow inside Vue's post-flush.
        scheduleFallbackContentGrowth()
        return
      }
      handleContentGrowth(true)
    },
    { flush: 'post' },
  )

  onBeforeUnmount(() => {
    clearEdgeSpring(true)
    clearProgrammaticJump(false)
    clearIntentHideTimer()
    if (scrollIdleTimer !== null) {
      clearTimeout(scrollIdleTimer)
      scrollIdleTimer = null
    }
    cancelPendingContentGrowth()
    if (windowResizeRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(windowResizeRafId)
      windowResizeRafId = null
    }
    bindScrollListeners(null)
    if (resizeObserver) {
      resizeObserver.disconnect()
      resizeObserver = null
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('resize', onWindowResize)
      window.removeEventListener('pointerup', onPointerRelease)
      window.removeEventListener('pointercancel', onPointerRelease)
    }
  })

  return {
    autoFollow,
    isStreaming,
    isScrolling,
    canScroll,
    atTop,
    atBottom,
    hasUnreadBelow,
    scrollIntent,
    jumpingDirection,
    scrollToTop,
    scrollToTurn,
    scrollToBottom,
    setControlHovered,
    updateMetrics,
  }
}
