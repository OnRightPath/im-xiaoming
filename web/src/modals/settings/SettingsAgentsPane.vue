<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { Bot, GripVertical, KeyRound, Link2, LogIn, LogOut, Pencil, Shield, Trash2 } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import type { Agent } from '@/kernel/types'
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
  toggleEnabled: [agent: Agent]
  delete: [id: string]
  authChanged: [id: string]
  reorder: [ids: string[]]
}>()

const authAgent = ref(props.agents.find((a) => a.id === props.loginAgentId))
const confirmDeleteId = ref('')
let confirmTimer: ReturnType<typeof setTimeout> | null = null

type RowAuthAction = 'none' | 'login' | 'logout' | 'relay' | 'manage'

function authActionFor(agent: Agent): RowAuthAction {
  if (agent.enabled === false) return 'none'
  const canManage = agent.canManageAuth !== undefined ? agent.canManageAuth : props.isAdmin
  if (!canManage) return 'none'
  const state = props.authNeededIds?.[agent.id] ? 'signedOut' : (agent.authState || '')
  if (state === 'signedOut' || state === 'needsReauth') return 'login'
  if (agent.authDetail) return 'relay'
  if (state === 'connected' || state === 'configured') return 'logout'
  if (state === 'noAuthRequired') return agent.backend === 'codex' ? 'relay' : 'none'
  if (state === 'unknown') return 'manage'
  return 'none'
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
  if (target?.closest('button, input, textarea, select, a, [role="switch"]')) return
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
    <div v-if="renderedAgents.length > 0" class="set-group" :class="{ 'is-reordering': Boolean(draggingId) }">
      <div
        v-for="a in renderedAgents"
        :key="a.id"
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
            <AgentIcon :backend="a.backend || a.id" :name="a.name" :size="20" />
          </span>
          <div class="set-row-body">
            <div class="set-row-title-line">
              <span class="set-row-title">{{ a.name }}</span>
              <span class="agent-id mono">{{ a.id }}</span>
              <span v-if="a.backend && a.backend !== a.id" class="set-tag">{{ a.backend }}</span>
              <span v-if="a.adminOnly" class="set-tag accent">
                <Shield :size="10.5" />
                <span>{{ tr("管理员专属") }}</span>
              </span>
              <span v-if="a.authDetail && a.enabled !== false" class="set-tag">
                <Link2 :size="10.5" />
                <span>{{ tr("中转") }} · {{ a.authDetail }}</span>
              </span>
              <span v-if="a.enabled === false" class="set-tag warn">{{ tr("已停用") }}</span>
            </div>
            <div class="set-row-sub mono">
              <span v-if="a.defaultModel">{{ a.defaultModel }}</span>
              <span v-if="a.defaultModel && a.command"> · </span>
              <span v-if="a.command">{{ a.command }}</span>
              <span v-if="!a.defaultModel && !a.command">{{ a.specialty || tr("ACP 协议代理") }}</span>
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
            <LogIn :size="14" /><span>{{ tr("登录") }}</span>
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
            :title="tr('编辑代理配置')"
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
            <span v-if="confirmDeleteId === a.id">{{ tr("确认删除") }}</span>
          </button>
          </template>
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <Bot :size="22" />
      <div class="set-empty-title">{{ tr("暂无可用代理") }}</div>
      <div class="set-empty-sub">{{ tr("注册自定义 ACP 可执行程序即可在对话中调用") }}</div>
    </div>
  </div>
</template>

<style scoped>
.agent-login-button { display: inline-flex; gap: 5px; align-items: center; width: auto; padding-inline: 7px; }

.agent-id {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.agent-off {
  opacity: 0.62;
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
