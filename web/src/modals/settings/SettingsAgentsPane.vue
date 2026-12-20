<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  AlertTriangle,
  Bot,
  CheckCircle2,
  Copy,
  GripVertical,
  KeyRound,
  Link2,
  Loader2,
  LogIn,
  LogOut,
  Pencil,
  Play,
  Plus,
  Radar,
  RefreshCw,
  RotateCw,
  Shield,
  Trash2,
  X,
} from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import {
  fetchAccountQuota,
  getQuotaSnapshot,
  resolveQuotaProvider,
} from '@/components/useAccountQuota'
import { dispatchCommand } from '@/kernel/protocol'
import type { Agent, AgentTestResult, DiscoveredAgent } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'
import SettingsAgentAuth from './SettingsAgentAuth.vue'

const props = defineProps<{
  agents: Agent[]
  isAdmin: boolean
  busyId?: string
  reordering?: boolean
  loginAgentId?: string
  authNeededIds?: Record<string, boolean>
}>()

const emit = defineEmits<{
  edit: [agent: Agent]
  clone: [agent: Agent]
  restart: [agent: Agent]
  registerDiscovered: [item: DiscoveredAgent]
  toggleEnabled: [agent: Agent]
  delete: [id: string]
  authChanged: [id: string]
  reorder: [ids: string[]]
}>()

const authAgent = ref(props.agents.find((a) => a.id === props.loginAgentId))
const confirmDeleteId = ref('')
let confirmTimer: ReturnType<typeof setTimeout> | null = null

// Host CLI discovery panel state
const scanning = ref(false)
const discoveredList = ref<DiscoveredAgent[] | null>(null)
const scanError = ref('')

// Inline quick test diagnostics per agent
const testingIds = reactive<Record<string, boolean>>({})
const testResults = reactive<Record<string, AgentTestResult>>({})
const refreshingQuotas = ref(false)

type RowAuthAction = 'none' | 'login' | 'logout' | 'relay' | 'manage'

function effectiveAuthState(agent: Agent): string {
  if (props.authNeededIds?.[agent.id]) return 'signedOut'
  return agent.authState || ''
}

function authActionFor(agent: Agent): RowAuthAction {
  if (agent.enabled === false && !props.isAdmin) return 'none'
  const canManage = agent.canManageAuth !== undefined ? agent.canManageAuth : props.isAdmin
  if (!canManage) return 'none'
  const state = effectiveAuthState(agent)
  if (state === 'signedOut' || state === 'needsReauth') return 'login'
  if (agent.authDetail) return 'relay'
  if (state === 'connected' || state === 'configured') return 'logout'
  if (state === 'noAuthRequired') return agent.backend === 'codex' ? 'relay' : 'none'
  if (state === 'unknown') return 'manage'
  return 'none'
}

function authBadgeFor(agent: Agent): { text: string; tone: string } | null {
  if (agent.authDetail) return null
  const state = effectiveAuthState(agent)
  switch (state) {
    case 'connected':
      return { text: tr('已连接'), tone: 'ok' }
    case 'configured':
      return { text: tr('密钥已配置'), tone: 'accent' }
    case 'signedOut':
    case 'needsReauth':
      return { text: tr('未登录'), tone: 'warn' }
    case 'noAuthRequired':
      return { text: tr('无需登录'), tone: '' }
    default:
      return null
  }
}

function quotaProviderFor(agent: Agent): string {
  if (agent.enabled === false || agent.authDetail || agent.backend === 'isolated') return ''
  return resolveQuotaProvider(agent.backend, agent.id, agent.name)
}

function quotaSummaryFor(agent: Agent): { fiveHour?: number; week?: number } | null {
  const provider = quotaProviderFor(agent)
  if (!provider) return null
  const snap = getQuotaSnapshot(provider, agent.id)
  if (!snap || !snap.groups?.length) return null
  let min5h: number | undefined
  let min7d: number | undefined
  for (const g of snap.groups) {
    if (g.fiveHour && Number.isFinite(g.fiveHour.remaining)) {
      const v = Math.round(g.fiveHour.remaining)
      min5h = min5h === undefined ? v : Math.min(min5h, v)
    }
    if (g.week && Number.isFinite(g.week.remaining)) {
      const v = Math.round(g.week.remaining)
      min7d = min7d === undefined ? v : Math.min(min7d, v)
    }
  }
  if (min5h === undefined && min7d === undefined) return null
  return { fiveHour: min5h, week: min7d }
}

function quotaTone(val?: number): string {
  if (val === undefined) return ''
  if (val <= 15) return 'danger'
  if (val <= 35) return 'warn'
  return 'ok'
}

const hasQuotaAgents = computed(() => props.agents.some((a) => Boolean(quotaProviderFor(a))))

async function loadAgentQuotas(force = false) {
  const targets = props.agents
    .map((a) => ({ agent: a, provider: quotaProviderFor(a) }))
    .filter((t) => Boolean(t.provider))
  if (targets.length === 0) return
  if (force) refreshingQuotas.value = true
  try {
    await Promise.allSettled(
      targets.map(({ agent, provider }) => fetchAccountQuota(provider, agent.id, force)),
    )
  } finally {
    refreshingQuotas.value = false
  }
}

async function scanHostAgents() {
  if (!props.isAdmin || scanning.value) return
  scanning.value = true
  scanError.value = ''
  try {
    const res = await dispatchCommand<{ discovered?: DiscoveredAgent[] }>('admin.agent.discover', {})
    discoveredList.value = Array.isArray(res?.discovered) ? res.discovered : []
  } catch (err: any) {
    scanError.value = err?.message || tr('扫描本机代理失败')
  } finally {
    scanning.value = false
  }
}

async function quickTestAgent(agent: Agent) {
  if (!props.isAdmin || testingIds[agent.id]) return
  testingIds[agent.id] = true
  try {
    const res = await dispatchCommand<{ result?: AgentTestResult }>('admin.agent.test', { id: agent.id })
    if (res?.result) {
      testResults[agent.id] = res.result
    }
  } catch (err: any) {
    testResults[agent.id] = {
      ok: false,
      commandFound: agent.commandFound !== false,
      reachable: false,
      latencyMs: 0,
      error: err?.message || tr('测试连接失败'),
    }
  } finally {
    testingIds[agent.id] = false
  }
}

function dismissTestResult(id: string) {
  delete testResults[id]
}

function commandSummary(agent: Agent): string {
  if (!agent.command) return ''
  const argsText = agent.args?.length ? ` ${agent.args.join(' ')}` : ''
  return `${agent.command}${argsText}`
}

const canReorder = computed(() => props.isAdmin && props.agents.length > 1 && !props.reordering)
const draftAgents = ref<Agent[] | null>(null)
const draggingId = ref('')
const dragOffsetY = ref(0)
const renderedAgents = computed(() => draftAgents.value ?? props.agents)

const rowEls = new Map<string, HTMLElement>()
const flipTimers = new Map<string, ReturnType<typeof setTimeout>>()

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

let drag: DragState | null = null

function setRowRef(id: string, el: unknown) {
  if (el instanceof HTMLElement) {
    rowEls.set(id, el)
  } else {
    rowEls.delete(id)
  }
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

  const finalList = draftAgents.value
  draggingId.value = ''
  dragOffsetY.value = 0
  draftAgents.value = null
  clearFlipStyles()

  if (commit && current.active && finalList) {
    const nextIds = finalList.map((a) => a.id)
    const prevIds = props.agents.map((a) => a.id)
    const changed =
      nextIds.length === prevIds.length && nextIds.some((id, idx) => id !== prevIds[idx])
    if (changed) {
      emit('reorder', nextIds)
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
    draftAgents.value = [...props.agents]
    draggingId.value = drag.sourceId
  }

  if (e.cancelable) e.preventDefault()
  const scrollDelta = drag.scrollEl ? drag.scrollEl.scrollTop - drag.startScrollTop : 0
  const effectiveSlotTop = drag.slotTop - scrollDelta
  dragOffsetY.value = e.clientY - effectiveSlotTop - drag.grabOffsetY

  const list = draftAgents.value
  if (!list || list.length < 2) return
  const curIdx = list.findIndex((a) => a.id === drag!.sourceId)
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
    draftAgents.value = next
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
  const idx = props.agents.findIndex((a) => a.id === id)
  const target = idx + delta
  if (idx < 0 || target < 0 || target >= props.agents.length) return
  const next = props.agents.map((a) => a.id)
  const [moved] = next.splice(idx, 1)
  next.splice(target, 0, moved)
  emit('reorder', next)
}

function requestDelete(id: string) {
  if (confirmDeleteId.value === id) {
    confirmDeleteId.value = ''
    if (confirmTimer) clearTimeout(confirmTimer)
    emit('delete', id)
    return
  }
  confirmDeleteId.value = id
  if (confirmTimer) clearTimeout(confirmTimer)
  confirmTimer = setTimeout(() => {
    confirmDeleteId.value = ''
    confirmTimer = null
  }, 3200)
}

onMounted(() => {
  void loadAgentQuotas(false)
})

watch(
  () => props.agents.map((a) => `${a.id}:${a.enabled}:${a.authDetail || ''}`).join(','),
  () => {
    void loadAgentQuotas(false)
    if (discoveredList.value) {
      const regSet = new Set(props.agents.map((a) => a.id.toLowerCase()))
      discoveredList.value = discoveredList.value.map((d) => ({
        ...d,
        alreadyRegistered: d.alreadyRegistered || regSet.has(d.id.toLowerCase()),
      }))
    }
  },
)

onBeforeUnmount(() => {
  if (confirmTimer) clearTimeout(confirmTimer)
  stopDrag(false)
  clearFlipStyles()
})
</script>

<template>
  <SettingsAgentAuth v-if="authAgent" :key="authAgent.id" :agent-id="authAgent.id" :name="authAgent.name"
    :is-admin="isAdmin" @close="authAgent = undefined" @changed="emit('authChanged', authAgent!.id)" />
  <div v-else class="set-stack">
    <!-- Admin Quick Action Bar: Scan host CLIs & Refresh Quotas -->
    <div v-if="isAdmin" class="agent-toolbar">
      <button type="button" class="btn btn-ghost btn-sm" :disabled="scanning" @click="scanHostAgents">
        <Loader2 v-if="scanning" :size="13" class="set-spin" />
        <Radar v-else :size="13.5" />
        <span>{{ scanning ? tr('正在扫描本机…') : tr('扫描本机代理') }}</span>
      </button>
      <button
        v-if="hasQuotaAgents"
        type="button"
        class="btn btn-ghost btn-sm"
        :disabled="refreshingQuotas"
        @click="loadAgentQuotas(true)"
      >
        <RefreshCw :size="13" :class="{ 'set-spin': refreshingQuotas }" />
        <span>{{ tr('刷新配额') }}</span>
      </button>
    </div>

    <!-- Inline Discovered Host CLIs Panel -->
    <div v-if="scanError" class="disc-panel danger">
      <div class="disc-head">
        <span>{{ scanError }}</span>
        <button type="button" class="icon-btn" @click="scanError = ''"><X :size="13" /></button>
      </div>
    </div>

    <div v-else-if="discoveredList" class="disc-panel">
      <div class="disc-head">
        <span class="set-sec-title">
          {{ tr('本机扫描结果 · 发现 {0} 个 ACP CLI', [discoveredList.length]) }}
        </span>
        <button type="button" class="icon-btn" :title="tr('收起扫描结果')" @click="discoveredList = null">
          <X :size="13" />
        </button>
      </div>
      <div v-if="discoveredList.length === 0" class="disc-empty">
        {{ tr('未在宿主机 PATH 或常见目录检测到已知 ACP CLI') }}
      </div>
      <div v-else class="disc-list">
        <div v-for="item in discoveredList" :key="item.id" class="disc-row">
          <div class="disc-left">
            <AgentIcon :backend="item.backend" :name="item.name" :icon="item.icon" :size="17" />
            <div class="disc-meta">
              <div class="set-row-title-line">
                <span class="set-row-title">{{ item.name }}</span>
                <span class="agent-id mono">{{ item.id }}</span>
                <span v-if="item.alreadyRegistered" class="set-tag ok">{{ tr('已注册') }}</span>
              </div>
              <div class="set-row-sub mono">{{ item.command }} {{ (item.args || []).join(' ') }}</div>
            </div>
          </div>
          <button
            v-if="!item.alreadyRegistered"
            type="button"
            class="btn btn-primary btn-sm"
            @click="emit('registerDiscovered', item)"
          >
            <Plus :size="12.5" />
            <span>{{ tr('一键添加') }}</span>
          </button>
        </div>
      </div>
    </div>

    <div v-if="renderedAgents.length > 0" class="set-group" :class="{ 'is-reordering': Boolean(draggingId) }">
      <div
        v-for="a in renderedAgents"
        :key="a.id"
        class="agent-item-wrap"
      >
        <div
          :ref="(el) => setRowRef(a.id, el)"
          class="set-row"
          :class="{
            'agent-off': a.enabled === false,
            'can-drag': canReorder,
            'is-dragging': draggingId === a.id,
          }"
          :style="draggingId === a.id ? { transform: `translate3d(0, ${dragOffsetY}px, 0)` } : undefined"
          :data-agent-id="a.id"
          @pointerdown="onRowPointerDown($event, a.id)"
        >
          <div class="set-row-left">
            <button
              v-if="isAdmin && agents.length > 1"
              type="button"
              class="agent-drag-handle"
              :disabled="reordering"
              :aria-label="tr('拖拽排序 {0}', [a.name])"
              :title="tr('拖拽调整顺序，或使用方向键排序')"
              @pointerdown.stop="startPointerDrag($event, a.id, true)"
              @keydown.up.prevent="moveByKeyboard(a.id, -1)"
              @keydown.down.prevent="moveByKeyboard(a.id, 1)"
            >
              <GripVertical :size="14" />
            </button>
            <span class="set-icon-plinth">
              <AgentIcon :backend="a.backend || a.id" :name="a.name" :icon="a.icon" :size="20" />
            </span>
            <div class="set-row-body">
              <div class="set-row-title-line">
                <span class="set-row-title">{{ a.name }}</span>
                <span class="agent-id mono">{{ a.id }}</span>
                <span v-if="a.backend === 'isolated'" class="set-tag">{{ tr('隔离沙箱') }}</span>
                <span v-else-if="a.backend && a.backend !== a.id" class="set-tag">{{ a.backend }}</span>
                <span v-if="a.adminOnly" class="set-tag accent">
                  <Shield :size="10.5" />
                  <span>{{ tr('管理员专属') }}</span>
                </span>
                <span v-if="a.hasIsolatedHome" class="set-tag">
                  <span>{{ tr('独立账号') }}</span>
                </span>
                <span v-if="a.commandFound === false" class="set-tag danger">
                  <AlertTriangle :size="10.5" />
                  <span>{{ tr('命令缺失') }}</span>
                </span>
                <span v-if="a.authDetail" class="set-tag">
                  <Link2 :size="10.5" />
                  <span>{{ tr('中转') }} · {{ a.authDetail }}</span>
                </span>
                <span v-else-if="authBadgeFor(a)" class="set-tag" :class="authBadgeFor(a)!.tone">
                  {{ authBadgeFor(a)!.text }}
                </span>
                <span v-if="(a.inFlightConns || 0) > 0" class="set-tag accent mono">
                  {{ tr('对话中 {0}', [a.inFlightConns]) }}
                </span>
                <span v-else-if="(a.activeConns || 0) > 0" class="set-tag mono">
                  {{ tr('常驻 {0}', [a.activeConns]) }}
                </span>
                <span v-if="a.enabled === false" class="set-tag warn">{{ tr('已停用') }}</span>
              </div>
              <div class="set-row-sub mono">
                <span v-if="a.defaultModel">{{ a.defaultModel }}</span>
                <span v-if="a.defaultModel && a.command"> · </span>
                <span v-if="a.command">{{ commandSummary(a) }}</span>
                <span v-if="!a.defaultModel && !a.command">{{ a.specialty || tr('ACP 协议代理') }}</span>
              </div>
              <div v-if="quotaSummaryFor(a)" class="agent-quota-line mono">
                <span
                  v-if="quotaSummaryFor(a)!.fiveHour !== undefined"
                  class="quota-pill"
                  :class="quotaTone(quotaSummaryFor(a)!.fiveHour)"
                >
                  5h {{ quotaSummaryFor(a)!.fiveHour }}%
                </span>
                <span
                  v-if="quotaSummaryFor(a)!.week !== undefined"
                  class="quota-pill"
                  :class="quotaTone(quotaSummaryFor(a)!.week)"
                >
                  7d {{ quotaSummaryFor(a)!.week }}%
                </span>
              </div>
              <div v-if="a.lastError" class="agent-err-line mono" :title="a.lastError">
                <AlertTriangle :size="11" />
                <span>{{ a.lastError }}</span>
              </div>
            </div>
          </div>

          <div v-if="isAdmin || authActionFor(a) !== 'none'" class="set-row-ops">
            <button
              v-if="authActionFor(a) === 'login'"
              type="button"
              class="icon-btn agent-login-button"
              :aria-label="tr('登录 {0}', [a.name])"
              @click="authAgent = a"
            >
              <LogIn :size="14" /><span>{{ tr('登录') }}</span>
            </button>
            <button
              v-else-if="authActionFor(a) === 'relay'"
              type="button"
              class="icon-btn"
              :title="tr('切换中转站或账号')"
              :aria-label="tr('管理 {0} 账号', [a.name])"
              @click="authAgent = a"
            >
              <Link2 :size="13.5" />
            </button>
            <button
              v-else-if="authActionFor(a) === 'logout'"
              type="button"
              class="icon-btn"
              :title="tr('账号与退出登录')"
              :aria-label="tr('管理 {0} 账号', [a.name])"
              @click="authAgent = a"
            >
              <LogOut :size="13.5" />
            </button>
            <button
              v-else-if="authActionFor(a) === 'manage'"
              type="button"
              class="icon-btn"
              :title="tr('账号认证')"
              :aria-label="tr('管理 {0} 账号', [a.name])"
              @click="authAgent = a"
            >
              <KeyRound :size="13.5" />
            </button>
            <template v-if="isAdmin">
              <button
                v-if="a.command"
                type="button"
                class="icon-btn"
                :disabled="Boolean(testingIds[a.id])"
                :title="tr('测试代理连接')"
                :aria-label="tr('测试 {0} 连接', [a.name])"
                @click="quickTestAgent(a)"
              >
                <Loader2 v-if="testingIds[a.id]" :size="13.5" class="set-spin" />
                <Play v-else :size="13" />
              </button>
              <button
                v-if="(a.activeConns || 0) > 0 || a.lastError"
                type="button"
                class="icon-btn"
                :disabled="busyId === a.id"
                :title="tr('回收/重启该代理进程')"
                :aria-label="tr('重启 {0}', [a.name])"
                @click="emit('restart', a)"
              >
                <RotateCw :size="13" />
              </button>
              <button
                v-if="a.command && a.backend !== 'isolated' && !a.relayId"
                type="button"
                class="icon-btn"
                :title="tr('克隆为独立账号或角色分身')"
                :aria-label="tr('克隆 {0}', [a.name])"
                @click="emit('clone', a)"
              >
                <Copy :size="13" />
              </button>
              <GlassSwitch
                v-if="a.command"
                :model-value="a.enabled !== false"
                :disabled="busyId === a.id"
                :label="tr('切换 {0} 启用状态', [a.name])"
                @update:model-value="emit('toggleEnabled', a)"
              />
              <button
                type="button"
                class="icon-btn"
                :title="a.backend === 'isolated' && a.builtin ? tr('隔离运行环境') : tr('编辑代理配置')"
                :aria-label="a.backend === 'isolated' && a.builtin ? tr('编辑 {0} 的隔离环境', [a.name]) : tr('编辑代理配置')"
                @click="emit('edit', a)"
              >
                <Pencil :size="13.5" />
              </button>
              <button
                v-if="!a.builtin"
                type="button"
                class="set-del-btn"
                :class="{ confirming: confirmDeleteId === a.id }"
                :title="confirmDeleteId === a.id ? tr('再次点击确认删除') : tr('删除代理')"
                @click="requestDelete(a.id)"
              >
                <Trash2 :size="13" />
                <span v-if="confirmDeleteId === a.id">{{ tr('确认删除') }}</span>
              </button>
            </template>
          </div>
        </div>

        <!-- Inline Quick Probe Result Strip -->
        <div
          v-if="testResults[a.id]"
          class="agent-test-strip"
          :class="testResults[a.id].ok ? 'ok' : (testResults[a.id].authRequired ? 'warn' : 'danger')"
        >
          <div class="agent-test-strip-head">
            <CheckCircle2 v-if="testResults[a.id].ok" :size="13.5" />
            <AlertTriangle v-else :size="13.5" />
            <span>
              {{
                testResults[a.id].ok
                  ? a.authDetail || a.backend === 'isolated'
                    ? tr('ACP 已启动，未验证模型回复')
                    : tr('连通正常 · 探测到 {0} 个模型', [testResults[a.id].models?.length || 0])
                  : testResults[a.id].authRequired
                    ? tr('进程已连通，需先登录授权')
                    : (testResults[a.id].error || tr('连接失败'))
              }}
            </span>
            <span class="set-tag mono">{{ testResults[a.id].latencyMs }}ms</span>
            <span v-if="testResults[a.id].protocolVersion" class="set-tag mono">
              ACP v{{ testResults[a.id].protocolVersion }}
            </span>
            <span v-if="testResults[a.id].supportsLoadSession" class="set-tag">loadSession</span>
            <button type="button" class="icon-btn strip-close" @click="dismissTestResult(a.id)">
              <X :size="12.5" />
            </button>
          </div>
          <details v-if="testResults[a.id].stderr" class="strip-stderr">
            <summary>{{ tr('stderr 诊断输出') }}</summary>
            <pre class="mono">{{ testResults[a.id].stderr }}</pre>
          </details>
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <Bot :size="22" />
      <div class="set-empty-title">{{ tr('暂无可用代理') }}</div>
      <div class="set-empty-sub">{{ tr('注册自定义 ACP 可执行程序或扫描本机 CLI 即可在对话中调用') }}</div>
    </div>
  </div>
</template>

<style scoped>
.agent-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.disc-panel {
  border-radius: 14px;
  padding: 12px 14px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.disc-panel.danger {
  border-color: color-mix(in srgb, var(--danger) 36%, transparent);
  color: var(--danger);
}

.disc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.disc-empty {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.disc-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.disc-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 10px;
  border-radius: 10px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.disc-left {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex: 1;
}

.disc-meta {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.agent-item-wrap {
  position: relative;
}

.agent-item-wrap + .agent-item-wrap::before {
  content: '';
  position: absolute;
  top: 0;
  left: 16px;
  right: 16px;
  height: 1px;
  background: var(--mon-grid-line);
}

.agent-login-button { display: inline-flex; gap: 5px; align-items: center; width: auto; padding-inline: 7px; }

.agent-id {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.agent-off {
  opacity: 0.62;
}

.agent-quota-line {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
  font-size: 10.5px;
}

.quota-pill {
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.quota-pill.ok {
  color: var(--success);
  border-color: color-mix(in srgb, var(--success) 28%, transparent);
}

.quota-pill.warn {
  color: var(--warn);
  border-color: color-mix(in srgb, var(--warn) 32%, transparent);
}

.quota-pill.danger {
  color: var(--danger);
  border-color: color-mix(in srgb, var(--danger) 32%, transparent);
}

.agent-err-line {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 2px;
  font-size: 11px;
  color: var(--danger);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.agent-test-strip {
  margin: 0 16px 12px;
  padding: 8px 11px;
  border-radius: 10px;
  font-size: 11.5px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.agent-test-strip.ok {
  border-color: color-mix(in srgb, var(--success) 34%, transparent);
  color: var(--success);
}

.agent-test-strip.warn {
  border-color: color-mix(in srgb, var(--warn) 36%, transparent);
  color: var(--warn);
}

.agent-test-strip.danger {
  border-color: color-mix(in srgb, var(--danger) 36%, transparent);
  color: var(--danger);
}

.agent-test-strip-head {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
}

.strip-close {
  margin-left: auto;
  width: 24px;
  height: 24px;
}

.strip-stderr summary {
  cursor: pointer;
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.strip-stderr pre {
  margin: 5px 0 0;
  padding: 7px;
  border-radius: 7px;
  background: var(--mon-card-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  max-height: 120px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 10.5px;
}

.agent-drag-handle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 30px;
  margin-left: -6px;
  margin-right: -2px;
  border-radius: 8px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.56;
  cursor: grab;
  touch-action: none;
  flex-shrink: 0;
  transition:
    opacity 130ms var(--ease-out),
    background 130ms var(--ease-out),
    color 130ms var(--ease-out);
}

.agent-drag-handle:hover,
.agent-drag-handle:focus-visible {
  opacity: 1;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--glass-seg-item-hover);
}

.agent-drag-handle:disabled {
  opacity: 0.3;
  cursor: default;
}

.set-row.can-drag {
  cursor: grab;
}

.set-row.can-drag .set-row-ops {
  cursor: default;
}

.set-group.is-reordering {
  user-select: none;
}

.set-row.is-dragging {
  z-index: 3;
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  border-radius: 12px;
  cursor: grabbing;
  transition: none;
}

.set-row.is-dragging .agent-drag-handle {
  opacity: 1;
  color: var(--accent-color);
  cursor: grabbing;
}

.set-row.is-dragging::before,
.set-row.is-dragging + .set-row::before {
  opacity: 0;
}
</style>
