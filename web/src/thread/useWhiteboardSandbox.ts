import { t as tr } from '@/i18n'
import { computed, nextTick, onMounted, onScopeDispose, ref, watch, type Ref } from 'vue'
import { MAX_WHITEBOARD_HTML_CHARS, type WhiteboardData } from '@/kernel/whiteboard'

// Single shared theme MutationObserver across all interactive WhiteboardCard instances
// (observes only data-theme/data-theme-base, avoiding per-card observers & class-attr churn).
const wbThemeSubscribers = new Set<() => void>()
let wbSharedThemeObserver: MutationObserver | null = null

function subscribeWbTheme(cb: () => void): () => void {
  wbThemeSubscribers.add(cb)
  if (
    !wbSharedThemeObserver &&
    typeof MutationObserver !== 'undefined' &&
    typeof document !== 'undefined'
  ) {
    wbSharedThemeObserver = new MutationObserver(() => {
      for (const fn of wbThemeSubscribers) fn()
    })
    wbSharedThemeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-theme-base'],
    })
  }
  return () => {
    wbThemeSubscribers.delete(cb)
    if (wbThemeSubscribers.size === 0 && wbSharedThemeObserver) {
      wbSharedThemeObserver.disconnect()
      wbSharedThemeObserver = null
    }
  }
}

const WB_THEME_VARS = [
  '--ink',
  '--ink-2',
  '--ink-3',
  '--rule',
  '--sheet',
  '--paper',
  '--code-bg',
  '--accent',
  '--accent-solid',
  '--accent-soft',
  '--marker',
  '--ok',
  '--r-causes',
  '--r-contrast',
  '--font-sans',
  '--font-mono',
] as const

export function useWhiteboardSandbox(options: {
  getData: () => WhiteboardData
  cardEl: Ref<HTMLElement | null>
  zoomed: Ref<boolean>
  onAsk: (prompt: string) => void
}) {
  const sandboxFrameEl = ref<HTMLIFrameElement | null>(null)
  const zoomSandboxFrameEl = ref<HTMLIFrameElement | null>(null)
  const sandboxKey = ref(0)
  const zoomSandboxKey = ref(0)
  const sandboxHeight = ref(options.getData().height || 440)
  const sandboxReady = ref(false)
  const sandboxError = ref('')
  const iframeMounted = ref(typeof IntersectionObserver === 'undefined')

  const inlineNonce = `wb-in-${Math.random().toString(36).slice(2, 10)}`
  const zoomNonce = `wb-zm-${Math.random().toString(36).slice(2, 10)}`
  let lastSandboxState: Record<string, unknown> | null = null
  let unsubscribeTheme: (() => void) | null = null
  let visibilityObserver: IntersectionObserver | null = null
  let sandboxBound = false

  const isHtmlOversized = computed(() => {
    const data = options.getData()
    return data.kind === 'interactive' && (data.html?.length || 0) > MAX_WHITEBOARD_HTML_CHARS
  })

  function readThemePayload(): { themeVars: Record<string, string>; dark: boolean } {
    const root = document.documentElement
    const dark =
      root.getAttribute('data-theme') === 'dark' ||
      root.getAttribute('data-theme-base') === 'dark'
    const themeVars: Record<string, string> = {}
    const target = options.cardEl.value || root
    const cs = window.getComputedStyle(target)
    for (const name of WB_THEME_VARS) {
      const val = cs.getPropertyValue(name).trim()
      if (val) themeVars[name] = val
    }
    return { themeVars, dark }
  }

  function sendRenderToSandbox(frame: HTMLIFrameElement | null, nonce: string) {
    const data = options.getData()
    if (!frame?.contentWindow || data.kind !== 'interactive' || !data.html || isHtmlOversized.value) return
    const { themeVars, dark } = readThemePayload()
    frame.contentWindow.postMessage(
      {
        type: 'wb:render',
        nonce,
        html: data.html,
        themeVars,
        dark,
        initialState: lastSandboxState,
      },
      '*',
    )
  }

  function broadcastThemeToSandboxes() {
    if (options.getData().kind !== 'interactive') return
    const { themeVars, dark } = readThemePayload()
    if (sandboxFrameEl.value?.contentWindow) {
      sandboxFrameEl.value.contentWindow.postMessage(
        { type: 'wb:theme', nonce: inlineNonce, themeVars, dark },
        '*',
      )
    }
    if (zoomSandboxFrameEl.value?.contentWindow) {
      zoomSandboxFrameEl.value.contentWindow.postMessage(
        { type: 'wb:theme', nonce: zoomNonce, themeVars, dark },
        '*',
      )
    }
  }

  function syncZoomStateToInline() {
    if (options.getData().kind === 'interactive' && lastSandboxState && sandboxFrameEl.value?.contentWindow) {
      sandboxFrameEl.value.contentWindow.postMessage(
        { type: 'wb:apply-state', nonce: inlineNonce, state: lastSandboxState },
        '*',
      )
    }
  }

  function onSandboxMessage(ev: MessageEvent) {
    if (options.getData().kind !== 'interactive') return
    const d = ev.data
    if (!d || typeof d !== 'object') return

    const isInline = Boolean(sandboxFrameEl.value && ev.source === sandboxFrameEl.value.contentWindow)
    const isZoom = Boolean(zoomSandboxFrameEl.value && ev.source === zoomSandboxFrameEl.value.contentWindow)
    if (!isInline && !isZoom) return

    if (d.type === 'wb:ready') {
      if (isInline) {
        sandboxReady.value = true
        sendRenderToSandbox(sandboxFrameEl.value, inlineNonce)
      } else if (isZoom) {
        sendRenderToSandbox(zoomSandboxFrameEl.value, zoomNonce)
      }
      return
    }

    const expectedNonce = isInline ? inlineNonce : zoomNonce
    if (d.nonce !== expectedNonce) return

    if (d.type === 'wb:resize' && isInline) {
      const h = Number(d.height)
      if (Number.isFinite(h) && h >= 180) {
        sandboxHeight.value = Math.max(220, Math.min(920, Math.round(h)))
      }
    } else if (d.type === 'wb:state' && d.state && typeof d.state === 'object') {
      lastSandboxState = d.state as Record<string, unknown>
    } else if (d.type === 'wb:error') {
      sandboxError.value = String(d.message || tr('交互实验脚本运行出错')).slice(0, 260)
    } else if (d.type === 'wb:ask' && typeof d.prompt === 'string' && d.prompt.trim()) {
      options.onAsk(d.prompt.trim().slice(0, 600))
    }
  }

  function resetInteractive() {
    lastSandboxState = null
    sandboxError.value = ''
    sandboxReady.value = false
    sandboxHeight.value = options.getData().height || 440
    sandboxKey.value++
    if (options.zoomed.value) {
      zoomSandboxKey.value++
    }
  }

  function bindInteractiveListeners() {
    if (sandboxBound || typeof window === 'undefined') return
    sandboxBound = true
    window.addEventListener('message', onSandboxMessage)
    unsubscribeTheme = subscribeWbTheme(() => {
      void nextTick(broadcastThemeToSandboxes)
    })
    if (typeof IntersectionObserver !== 'undefined' && options.cardEl.value) {
      visibilityObserver = new IntersectionObserver(
        (entries) => {
          const visible = entries.some((e) => e.isIntersecting)
          if (visible && !iframeMounted.value) {
            iframeMounted.value = true
          }
          if (sandboxReady.value && sandboxFrameEl.value?.contentWindow) {
            sandboxFrameEl.value.contentWindow.postMessage(
              { type: 'wb:visibility', nonce: inlineNonce, visible },
              '*',
            )
          }
        },
        { rootMargin: '240px 0px' },
      )
      visibilityObserver.observe(options.cardEl.value)
    } else {
      iframeMounted.value = true
    }
  }

  function unbindInteractiveListeners() {
    if (!sandboxBound) return
    sandboxBound = false
    if (typeof window !== 'undefined') {
      window.removeEventListener('message', onSandboxMessage)
    }
    unsubscribeTheme?.()
    unsubscribeTheme = null
    visibilityObserver?.disconnect()
    visibilityObserver = null
  }

  watch(
    () => options.getData().html,
    () => {
      if (options.getData().kind === 'interactive') {
        resetInteractive()
      }
    },
  )

  watch(
    () => options.getData().kind === 'interactive',
    (isInteractive) => {
      if (isInteractive) bindInteractiveListeners()
      else unbindInteractiveListeners()
    },
  )

  onMounted(() => {
    if (options.getData().kind === 'interactive') {
      bindInteractiveListeners()
    }
  })

  onScopeDispose(unbindInteractiveListeners)

  return {
    sandboxFrameEl,
    zoomSandboxFrameEl,
    sandboxKey,
    zoomSandboxKey,
    sandboxHeight,
    sandboxReady,
    sandboxError,
    iframeMounted,
    isHtmlOversized,
    resetInteractive,
    syncZoomStateToInline,
  }
}
