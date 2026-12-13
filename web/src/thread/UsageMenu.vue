<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, CircleGauge, Paperclip, PieChart, SlidersHorizontal, X } from 'lucide-vue-next'
import { useStudioStore } from '@/stores/studio'
import type { Agent } from '@/kernel/types'
import { t as tr } from '@/i18n'
import AccountQuotaDetail from '@/components/AccountQuotaDetail.vue'
import { fetchAccountQuota, resolveQuotaProvider } from '@/components/useAccountQuota'

const props = defineProps<{ agent: Agent | null; model?: string; mobile?: boolean }>()
defineEmits<{ close: []; upload: [] }>()
const studio = useStudioStore()
const panel = ref<'context' | 'quota' | 'settings' | null>(null)
const title = computed(() => {
  if (panel.value === 'context') return tr('会话上下文')
  if (panel.value === 'quota') return tr('账号额度')
  if (panel.value === 'settings') return tr('执行模式与审批策略')
  return tr('会话用量与设置')
})
const menu = ref<HTMLElement>()
const selected = ref('')
const members = computed(() => {
  const thread = studio.activeThread
  if (thread?.kind !== 'group') return props.agent ? [props.agent] : []
  return (thread.groupMembers || []).map(id => studio.agentById.get(id)).filter((agent): agent is Agent => !!agent)
})
const member = computed(() => members.value.find(agent => agent.id === selected.value) || members.value[0])
const provider = computed(() => resolveQuotaProvider(member.value?.backend, member.value?.id, member.value?.name))
const reading = computed(() => {
  if (!member.value) return null
  const turns = studio.activeTurns
  let previous = false
  for (let index = turns.length - 1; index >= 0; index--) {
    const turn = turns[index]
    if (turn.role !== 'assistant' || turn.actorId !== member.value.id) continue
    const size = turn.contextSize || 0
    const used = turn.contextUsed ?? 0
    if (size > 0 || used > 0) {
      return { used, size, previous, percent: size > 0 ? Math.min(100, Math.round(100 * used / size)) : null }
    }
    previous = true
  }
  return null
})

watch(() => studio.activeThread?.lastCompletedSeq, () => {
  if (panel.value === 'quota' && member.value && provider.value) {
    void fetchAccountQuota(provider.value, member.value.id, true).catch(() => {})
  }
})
function focusMenu() {
  menu.value?.querySelector('button')?.focus({ preventScroll: true })
}
onMounted(() => {
  if (!props.mobile) focusMenu()
})
watch(panel, () => nextTick(focusMenu))
</script>

<template>
  <div ref="menu" class="usage-menu popover-menu" :class="{ expanded: panel, 'is-mobile': mobile }" role="dialog"
    :aria-label="title">
    <template v-if="!panel">
      <template v-if="mobile">
        <slot name="top" />
        <div class="popover-sep" />
      </template>
      <button type="button" class="popover-item" @click="panel = 'context'">
        <PieChart :size="15" />{{ tr('会话上下文') }}<ChevronRight :size="14" />
      </button>
      <button type="button" class="popover-item" @click="panel = 'quota'">
        <CircleGauge :size="15" />{{ tr('账号额度') }}<ChevronRight :size="14" />
      </button>
      <button v-if="!mobile" type="button" class="popover-item" @click="$emit('upload')">
        <Paperclip :size="15" />{{ tr('上传文件') }}<span class="item-grow" />
      </button>
      <div v-if="!mobile" class="popover-sep" />
      <button type="button" class="popover-item" @click="panel = 'settings'">
        <SlidersHorizontal :size="15" />{{ tr('执行模式与审批策略') }}<ChevronRight :size="14" />
      </button>
    </template>
    <template v-else>
      <header>
        <button type="button" :aria-label="tr('返回')" @click="panel = null"><ChevronLeft :size="16" /></button>
        {{ title }}
        <button type="button" :aria-label="tr('关闭')" @click="$emit('close')"><X :size="15" /></button>
      </header>
      <div v-if="panel !== 'settings' && members.length > 1" class="usage-members">
        <button v-for="item in members" :key="item.id" type="button" :aria-pressed="member?.id === item.id"
          @click="selected = item.id">{{ item.name }}</button>
      </div>
      <slot v-if="panel === 'settings'" />
      <template v-else-if="panel === 'context'">
        <div v-if="reading" class="context-reading">
          <div v-if="reading.percent !== null" class="ring" :class="{ high: reading.percent >= 85 }">
            <svg viewBox="0 0 80 80" fill="none" stroke="currentColor" stroke-width="4" aria-hidden="true">
              <circle cx="40" cy="40" r="36" opacity=".13" />
              <circle cx="40" cy="40" r="36" pathLength="100" :stroke-dasharray="`${reading.percent} 100`" />
            </svg>
            {{ reading.percent }}%
          </div>
          <dl>
            <dt>{{ tr('已用') }}</dt><dd>{{ reading.used.toLocaleString() }} tokens</dd>
            <template v-if="reading.size > 0">
              <dt>{{ tr('剩余') }}</dt><dd>{{ Math.max(0, reading.size - reading.used).toLocaleString() }}</dd>
              <dt>{{ tr('总容量') }}</dt><dd>{{ reading.size.toLocaleString() }}</dd>
            </template>
            <dt v-else>{{ tr('暂未报告总容量') }}</dt>
          </dl>
        </div>
        <p v-else>{{ tr('尚未收到上下文读数') }}</p>
        <small v-if="reading?.previous">{{ tr('显示此前最近一次上报的用量') }}</small>
      </template>
      <AccountQuotaDetail v-else-if="member && provider" :key="member.id" :agent-id="member.id"
        :backend="member.backend" :agent-name="member.name" :model="agent?.id === member.id ? model : member.defaultModel" />
      <p v-else>{{ tr('暂不可用') }}</p>
    </template>
  </div>
</template>

<style scoped>
.usage-menu {
  position: absolute;
  bottom: calc(100% + 8px);
  right: 0;
  z-index: 60;
  width: min(calc(248px * var(--ui-scale)), 100%);
  max-height: min(460px, 50vh);
  max-height: min(460px, 50dvh);
  overflow-y: auto;
  overscroll-behavior: contain;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: var(--ui-font-menu);
  font-variant-numeric: tabular-nums;
}
.expanded { width: min(calc(364px * var(--ui-scale)), 100%); padding: 9px 13px 13px; }
.usage-menu.is-mobile {
  left: 0;
  right: 0;
  width: auto;
  max-width: 100%;
  max-height: min(500px, 62dvh);
  padding: 10px;
}
.usage-menu.is-mobile.expanded {
  width: auto;
  padding: 9px 13px 13px;
}
.popover-item { min-height: var(--ui-menu-item-h); }
.popover-item svg:last-child { margin-left: auto; opacity: .55; }
header, .usage-members, .context-reading { display: flex; align-items: center; gap: 10px; }
header { justify-content: space-between; font-weight: 600; font-size: var(--ui-font-title); }
header button { display: grid; place-items: center; width: calc(36px * var(--ui-scale)); height: calc(36px * var(--ui-scale)); border-radius: 50%; }
header button:hover { background: var(--bg-hover); }
.usage-members { overflow-x: auto; padding: 0 4px 6px; gap: 16px; }
.usage-members button { white-space: nowrap; min-height: calc(36px * var(--ui-scale)); font-size: var(--ui-font-control); opacity: .7; }
.usage-members button[aria-pressed=true] { opacity: 1; border-bottom: 1.5px solid currentColor; }
.context-reading { padding: 12px 4px; gap: 16px; flex-wrap: wrap; }
.ring { position: relative; width: 78px; height: 78px; display: grid; place-items: center; font-weight: 600; font-size: calc(18px * var(--ui-scale)); }
.ring svg { position: absolute; inset: 0; transform: rotate(-90deg); color: var(--accent-color); }
.high svg { color: var(--warn); }
dl { flex: 1; display: grid; grid-template-columns: auto 1fr; margin: 0; gap: 7px; font-size: var(--ui-font-sub); }
dd { margin: 0; text-align: right; }
dt, p, small { color: var(--vibrancy-text-secondary, var(--ink-secondary)); }
small { display: block; text-align: center; font-size: var(--ui-font-meta); }
p { text-align: center; padding: 18px 0; font-size: var(--ui-font-control); }
</style>
