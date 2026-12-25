<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Lock, RefreshCw } from 'lucide-vue-next'
import { useStudioStore } from '@/stores/studio'

const studio = useStudioStore()
const hostEl = ref<HTMLElement | null>(null)
const connected = ref(false)

const canOpenTerminal = computed(() => studio.canOpenTerminal !== false)
const ownerUserId = computed(() => studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId)

let term: Terminal | null = null
let fit: FitAddon | null = null
let ws: WebSocket | null = null
let ro: ResizeObserver | null = null
let resizeRaf: number | null = null

let retryTimer: ReturnType<typeof setTimeout> | undefined

function connect(attempt = 0) {
  cleanupSocket()
  if (!canOpenTerminal.value) return
  const wsId = studio.activeWorkspace?.id
  if (!wsId) return
  const previousFocus = document.activeElement
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params = new URLSearchParams({ workspaceId: wsId })
  if (ownerUserId.value) params.set('ownerUserId', String(ownerUserId.value))
  const curWs = new WebSocket(`${proto}//${window.location.host}/api/pty?${params.toString()}`)
  ws = curWs
  curWs.binaryType = 'arraybuffer'

  curWs.onopen = () => {
    if (ws !== curWs) return
    connected.value = true
    sendResize()
    if (document.activeElement === previousFocus && window.innerWidth > 768 &&
        (previousFocus === document.body || previousFocus?.closest('.term-shell, button'))) {
      term?.focus()
    }
  }
  curWs.onmessage = (e) => {
    if (ws !== curWs || !term) return
    if (e.data instanceof ArrayBuffer) {
      term.write(new Uint8Array(e.data))
    } else {
      term.write(String(e.data))
    }
  }
  curWs.onclose = () => {
    if (ws !== curWs) return
    ws = null
    // Only retry failed handshakes. A closed shell may have exited intentionally.
    if (!connected.value && attempt < 2) {
      retryTimer = setTimeout(() => connect(attempt + 1), 500 * (attempt + 1))
      return
    }
    term?.writeln('\r\n' + tr(connected.value ? '终端已断开，请点击右上角重连' : '终端连接失败，请点击右上角重连'))
    connected.value = false
  }
}

function sendResize() {
  if (!fit || !term || !ws || ws.readyState !== WebSocket.OPEN) return
  fit.fit()
  ws.send(JSON.stringify({ type: 'resize', rows: term.rows, cols: term.cols }))
}

function scheduleResize() {
  if (resizeRaf !== null) return
  resizeRaf = requestAnimationFrame(() => {
    resizeRaf = null
    sendResize()
  })
}

function cleanupSocket() {
  clearTimeout(retryTimer)
  if (ws) {
    const prev = ws
    ws = null
    prev.onopen = null
    prev.onmessage = null
    prev.onclose = null
    prev.onerror = null
    try {
      prev.close()
    } catch {
      // ignore
    }
  }
  connected.value = false
}

const quickKeys = computed(() => [
  { label: 'Esc', seq: '\x1b' },
  { label: 'Tab', seq: '\t' },
  { label: 'Ctrl+C', seq: '\x03' },
  { label: '↑', seq: '\x1b[A' },
  { label: '↓', seq: '\x1b[B' },
  { label: '←', seq: '\x1b[D' },
  { label: '→', seq: '\x1b[C' },
  { label: tr("清屏"), seq: '\x0c' },
])

function sendKey(seq: string) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify({ type: 'input', data: seq }))
  }
  term?.focus()
}

function disposeTerminal() {
  if (resizeRaf !== null) {
    cancelAnimationFrame(resizeRaf)
    resizeRaf = null
  }
  ro?.disconnect()
  ro = null
  cleanupSocket()
  term?.dispose()
  term = null
  fit = null
}

function mountTerminal() {
  if (!canOpenTerminal.value || !hostEl.value) return
  if (term) {
    term.reset()
    connect()
    return
  }
  const compact = typeof window !== 'undefined' && window.innerWidth <= 768
  term = new Terminal({
    fontFamily: "'JetBrains Mono', 'Noto Sans SC', 'Noto Sans SC Ext', ui-monospace, monospace",
    fontSize: compact ? 11.5 : 12.5,
    cursorBlink: true,
    theme: {
      background: '#0f1116',
      foreground: '#e5e7eb',
      cursor: '#60a5fa',
    },
  })
  fit = new FitAddon()
  term.loadAddon(fit)
  term.open(hostEl.value)
  fit.fit()
  term.onData((data) => {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'input', data }))
    }
  })

  ro = new ResizeObserver(() => scheduleResize())
  ro.observe(hostEl.value)
  connect()
}

onMounted(() => {
  mountTerminal()
})

watch([() => studio.activeWorkspace?.id, ownerUserId, canOpenTerminal], async ([, , allowed]) => {
  if (!allowed) {
    disposeTerminal()
    return
  }
  await nextTick()
  mountTerminal()
})

onBeforeUnmount(() => {
  disposeTerminal()
})
</script>

<template>
  <div class="term-lens">
    <div v-if="!canOpenTerminal" class="term-readonly-stage">
      <div class="term-readonly-card">
        <span class="term-readonly-ic" aria-hidden="true">
          <Lock :size="18" />
        </span>
        <div class="term-readonly-title">{{ tr("仅查看权限不支持打开终端") }}</div>
      </div>
    </div>
    <div v-else class="term-shell">
      <div class="term-head">
        <span class="status-dot" :class="{ online: connected }" />
        <span class="mono term-cwd">{{ studio.activeWorkspace?.path || studio.activeWorkspace?.name || 'sandbox shell' }}</span>
        <button type="button" class="term-reconnect-btn" :title="tr('重连终端')" @click="connect()">
          <RefreshCw :size="12.5" />
        </button>
      </div>
      <div ref="hostEl" class="term-host" />
      <div class="term-quick-keys">
        <button
          v-for="k in quickKeys"
          :key="k.label"
          type="button"
          class="term-key-btn mono"
          @click="sendKey(k.seq)"
        >
          {{ k.label }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.term-lens {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  padding: 4px 18px calc(18px + var(--safe-bottom));
  background: transparent;
}
.term-readonly-stage {
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
}
.term-readonly-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  max-width: 380px;
  width: 100%;
  padding: 24px 28px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  text-align: center;
}
.term-readonly-ic {
  width: 40px;
  height: 40px;
  border-radius: 12px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-pill-bg);
  border: 1px solid var(--glass-border-strong);
}
.term-readonly-title {
  font-size: 13.5px;
  font-weight: 550;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.term-shell {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  border-radius: 16px;
  overflow: hidden;
  background: rgba(15, 17, 22, 0.94);
  border: 1px solid rgba(255, 255, 255, 0.14);
  box-shadow: var(--glass-shadow-lg);
}
.term-head {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 34px;
  padding: 0 10px 0 12px;
  background: rgba(255, 255, 255, 0.04);
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
  flex-shrink: 0;
}
.term-cwd {
  flex: 1;
  font-size: 11.5px;
  color: rgba(226, 232, 240, 0.68);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.term-reconnect-btn {
  width: 24px;
  height: 24px;
  border-radius: 6px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: rgba(226, 232, 240, 0.65);
  transition: background 140ms ease, color 140ms ease;
}
.term-reconnect-btn:hover {
  background: rgba(255, 255, 255, 0.1);
  color: #ffffff;
}
.term-host {
  flex: 1;
  min-height: 0;
  padding: 10px 12px;
  overflow: hidden;
}
.term-quick-keys {
  display: none;
  align-items: center;
  gap: 6px;
  padding: 7px 10px;
  background: rgba(22, 27, 34, 0.96);
  border-top: 1px solid rgba(255, 255, 255, 0.1);
  overflow-x: auto;
  scrollbar-width: none;
  flex-shrink: 0;
}
.term-quick-keys::-webkit-scrollbar {
  display: none;
}
.term-key-btn {
  height: 30px;
  padding: 0 10px;
  border-radius: 7px;
  background: rgba(255, 255, 255, 0.09);
  border: 1px solid rgba(255, 255, 255, 0.14);
  color: #e5e7eb;
  font-size: 11.5px;
  white-space: nowrap;
  flex-shrink: 0;
}
.term-key-btn:active {
  background: rgba(96, 165, 250, 0.28);
  border-color: rgba(96, 165, 250, 0.5);
}

@media (max-width: 768px), (pointer: coarse) {
  .term-lens {
    padding: 4px 10px calc(10px + var(--safe-bottom));
  }
  .term-quick-keys {
    display: flex;
  }
}
</style>
