import { computed, nextTick, onScopeDispose, ref, type Ref } from 'vue'

interface DragState {
  pointerId: number
  sourceId: string
  startX: number
  startY: number
  slotTop: number
  grabOffsetY: number
  scrollEl: HTMLElement | null
  startScrollTop: number
  fromHandle: boolean
  active: boolean
  prevBodyUserSelect: string
}

function findScrollParent(el: HTMLElement | null): HTMLElement | null {
  let cur = el?.parentElement || null
  while (cur) {
    const oy = getComputedStyle(cur).overflowY
    if (oy === 'auto' || oy === 'scroll') return cur
    cur = cur.parentElement
  }
  return null
}

/**
 * Reusable vertical pointer-drag + FLIP sibling reorder composable with keyboard fallback.
 * Automatically cleans up listeners and FLIP timers on scope disposal.
 */
export function usePointerListReorder<T extends { id: string }>(options: {
  items: () => T[]
  enabled: () => boolean
  onReorder: (ids: string[]) => void
}) {
  const canReorder = computed(() => options.enabled() && options.items().length > 1)
  const draftItems = ref<T[] | null>(null) as Ref<T[] | null>
  const draggingId = ref('')
  const dragOffsetY = ref(0)
  const renderedItems = computed(() => draftItems.value ?? options.items())

  const rowEls = new Map<string, HTMLElement>()
  const flipTimers = new Map<string, ReturnType<typeof setTimeout>>()
  let drag: DragState | null = null
  let disposed = false

  function setRowRef(id: string, el: unknown) {
    if (el instanceof HTMLElement) {
      rowEls.set(id, el)
    } else {
      rowEls.delete(id)
    }
  }

  function clearFlipStyles() {
    for (const timer of flipTimers.values()) clearTimeout(timer)
    flipTimers.clear()
    for (const el of rowEls.values()) {
      el.style.transition = ''
      el.style.transform = ''
    }
  }

  function animateSiblingFlip(prevTops: Map<string, number>, excludeId: string) {
    void nextTick(() => {
      if (disposed || !drag?.active) return
      for (const [id, prevTop] of prevTops) {
        if (id === excludeId) continue
        const el = rowEls.get(id)
        if (!el) continue
        const nextTop = el.getBoundingClientRect().top
        const dy = prevTop - nextTop
        if (Math.abs(dy) < 0.5) continue
        const prevTimer = flipTimers.get(id)
        if (prevTimer) clearTimeout(prevTimer)
        el.style.transition = 'none'
        el.style.transform = `translate3d(0, ${dy}px, 0)`
        void el.offsetHeight
        el.style.transition = 'transform 160ms var(--ease-out)'
        el.style.transform = ''
        flipTimers.set(
          id,
          setTimeout(() => {
            el.style.transition = ''
            flipTimers.delete(id)
          }, 180),
        )
      }
    })
  }

  function detachDragListeners() {
    window.removeEventListener('pointermove', onDragMove)
    window.removeEventListener('pointerup', onDragEnd)
    window.removeEventListener('pointercancel', onDragCancel)
    window.removeEventListener('keydown', onDragKeyDown, true)
  }

  function stopDrag(commit: boolean) {
    const current = drag
    if (!current) return
    drag = null
    detachDragListeners()

    if (current.active) {
      document.body.style.userSelect = current.prevBodyUserSelect
    }

    const finalList = draftItems.value
    draggingId.value = ''
    dragOffsetY.value = 0
    draftItems.value = null
    clearFlipStyles()

    if (commit && current.active && finalList) {
      const nextIds = finalList.map((item) => item.id)
      const prevIds = options.items().map((item) => item.id)
      const changed =
        nextIds.length === prevIds.length && nextIds.some((id, idx) => id !== prevIds[idx])
      if (changed) {
        options.onReorder(nextIds)
      }
    }
  }

  function onDragKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape' && drag?.active) {
      e.preventDefault()
      e.stopPropagation()
      stopDrag(false)
    }
  }

  function onDragMove(e: PointerEvent) {
    if (!drag || e.pointerId !== drag.pointerId) return
    if (!drag.active) {
      const dx = Math.abs(e.clientX - drag.startX)
      const dy = Math.abs(e.clientY - drag.startY)
      if (drag.fromHandle) {
        if (Math.hypot(dx, dy) < 4) return
      } else {
        if (dx >= 8 && dx > dy) {
          stopDrag(false)
          return
        }
        if (dy < 6 || dy <= dx * 1.2) return
      }
      const startEl = rowEls.get(drag.sourceId) || null
      const startRect = startEl?.getBoundingClientRect()
      drag.active = true
      drag.slotTop = startRect ? startRect.top : drag.startY
      drag.grabOffsetY = startRect ? drag.startY - startRect.top : 0
      drag.scrollEl = findScrollParent(startEl)
      drag.startScrollTop = drag.scrollEl?.scrollTop ?? 0
      drag.prevBodyUserSelect = document.body.style.userSelect
      document.body.style.userSelect = 'none'
      window.getSelection()?.removeAllRanges()
      draftItems.value = [...options.items()]
      draggingId.value = drag.sourceId
    }

    if (e.cancelable) e.preventDefault()
    const scrollDelta = drag.scrollEl ? drag.scrollEl.scrollTop - drag.startScrollTop : 0
    const effectiveSlotTop = drag.slotTop - scrollDelta
    dragOffsetY.value = e.clientY - effectiveSlotTop - drag.grabOffsetY

    const list = draftItems.value
    if (!list || list.length < 2) return
    const curIdx = list.findIndex((item) => item.id === drag!.sourceId)
    if (curIdx < 0) return

    let targetIdx = curIdx
    for (let i = 0; i < curIdx; i++) {
      const rect = rowEls.get(list[i].id)?.getBoundingClientRect()
      if (rect && rect.height > 0 && e.clientY < rect.top + rect.height / 2) {
        targetIdx = i
        break
      }
    }
    if (targetIdx === curIdx) {
      for (let i = list.length - 1; i > curIdx; i--) {
        const rect = rowEls.get(list[i].id)?.getBoundingClientRect()
        if (rect && rect.height > 0 && e.clientY > rect.top + rect.height / 2) {
          targetIdx = i
          break
        }
      }
    }

    if (targetIdx !== curIdx) {
      const prevTops = new Map<string, number>()
      for (const item of list) {
        const rect = rowEls.get(item.id)?.getBoundingClientRect()
        if (rect) prevTops.set(item.id, rect.top)
      }

      let delta = 0
      if (targetIdx < curIdx) {
        for (let k = targetIdx; k < curIdx; k++) {
          delta -= rowEls.get(list[k].id)?.getBoundingClientRect().height ?? 0
        }
      } else {
        for (let k = curIdx + 1; k <= targetIdx; k++) {
          delta += rowEls.get(list[k].id)?.getBoundingClientRect().height ?? 0
        }
      }

      const next = [...list]
      const [moved] = next.splice(curIdx, 1)
      next.splice(targetIdx, 0, moved)
      draftItems.value = next
      drag.slotTop += delta
      dragOffsetY.value = e.clientY - (drag.slotTop - scrollDelta) - drag.grabOffsetY
      animateSiblingFlip(prevTops, drag.sourceId)
    }
  }

  function onDragEnd(e: PointerEvent) {
    if (!drag || e.pointerId !== drag.pointerId) return
    stopDrag(true)
  }

  function onDragCancel(e: PointerEvent) {
    if (!drag || e.pointerId !== drag.pointerId) return
    stopDrag(false)
  }

  function startPointerDrag(e: PointerEvent, id: string, fromHandle: boolean) {
    if (!canReorder.value || e.button !== 0 || e.isPrimary === false) return
    if (drag) stopDrag(false)
    if (fromHandle) e.preventDefault()

    drag = {
      pointerId: e.pointerId,
      sourceId: id,
      startX: e.clientX,
      startY: e.clientY,
      slotTop: 0,
      grabOffsetY: 0,
      scrollEl: null,
      startScrollTop: 0,
      fromHandle,
      active: false,
      prevBodyUserSelect: '',
    }
    window.addEventListener('pointermove', onDragMove, { passive: false })
    window.addEventListener('pointerup', onDragEnd)
    window.addEventListener('pointercancel', onDragCancel)
    window.addEventListener('keydown', onDragKeyDown, true)
  }

  function onRowPointerDown(e: PointerEvent, id: string) {
    if (!canReorder.value || e.pointerType !== 'mouse' || e.button !== 0) return
    const target = e.target as HTMLElement | null
    if (target?.closest('button, input, textarea, select, a, details, [role="switch"]')) return
    startPointerDrag(e, id, false)
  }

  function moveByKeyboard(id: string, delta: -1 | 1) {
    if (!canReorder.value) return
    const current = options.items()
    const idx = current.findIndex((item) => item.id === id)
    const target = idx + delta
    if (idx < 0 || target < 0 || target >= current.length) return
    const next = current.map((item) => item.id)
    const [moved] = next.splice(idx, 1)
    next.splice(target, 0, moved)
    options.onReorder(next)
  }

  onScopeDispose(() => {
    disposed = true
    stopDrag(false)
    clearFlipStyles()
  })

  return {
    canReorder,
    draggingId,
    dragOffsetY,
    renderedItems,
    setRowRef,
    startPointerDrag,
    onRowPointerDown,
    moveByKeyboard,
  }
}
