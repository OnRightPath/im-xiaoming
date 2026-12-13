<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onMounted, ref } from 'vue'
import { Check, Crown, Loader2, Sparkles, Users, X, Zap } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey } from '@/utils/imeGuard'
import { useModalDialog } from '@/utils/useModalDialog'

const emit = defineEmits<{ close: [] }>()
const studio = useStudioStore()
const dialogEl = ref<HTMLElement | null>(null)
const titleInputEl = ref<HTMLInputElement | null>(null)

useModalDialog({
  containerRef: dialogEl,
  autoFocus: false,
  onDismiss: () => {
    emit('close')
    return true
  },
})

const title = ref(tr("架构评审与实现协作组"))
const mode = ref<'host' | 'free'>('free')
const selected = ref<string[]>(studio.agents.slice(0, 2).map((a) => a.id))
const creating = ref(false)

const hostId = computed(() => selected.value[0] || '')

const selectedAgents = computed(() =>
  selected.value
    .map((id) => studio.agents.find((a) => a.id === id))
    .filter((a): a is (typeof studio.agents)[number] => Boolean(a)),
)

const hostAgent = computed(() => selectedAgents.value[0] || null)

const allSelected = computed(
  () => studio.agents.length > 0 && selected.value.length === studio.agents.length,
)

function toggle(id: string) {
  selected.value = selected.value.includes(id)
    ? selected.value.filter((x) => x !== id)
    : [...selected.value, id]
}

function setHost(id: string) {
  const rest = selected.value.filter((x) => x !== id)
  selected.value = [id, ...rest]
}

function toggleSelectAll() {
  if (allSelected.value) {
    selected.value = studio.agents.slice(0, Math.min(2, studio.agents.length)).map((a) => a.id)
  } else {
    selected.value = studio.agents.map((a) => a.id)
  }
}

async function create() {
  if (!selected.value.length || creating.value) return
  creating.value = true
  try {
    const id = await studio.createThread({
      kind: 'group',
      title: title.value.trim() || tr("多智能体协作组"),
      groupMode: mode.value,
      groupHostId: selected.value[0],
      groupMembers: selected.value,
    })
    if (id) emit('close')
  } finally {
    creating.value = false
  }
}

onMounted(() => {
  if (!studio.isMobile) {
    void nextTick(() => titleInputEl.value?.focus())
  }
})
</script>

<template>
  <div
    ref="dialogEl"
    class="grp-backdrop"
    role="dialog"
    aria-modal="true"
    :aria-label="tr('创建多智能体群聊')"
    tabindex="-1"
    @mousedown.self="emit('close')"
  >
    <div class="grp-stack">
      <!-- Island 1: Detached Floating Identity Capsule -->
      <div class="crystal-island grp-title-island" data-kyant-glass="card">
        <span class="grp-hero-badge" aria-hidden="true">
          <Users :size="17" />
        </span>
        <div class="grp-title-field">
          <span class="grp-title-kicker">{{ tr("多智能体群聊") }}</span>
          <input
            ref="titleInputEl"
            v-model="title"
            type="text"
            class="grp-title-input"
            :aria-label="tr('群聊名称')"
            :placeholder="tr('输入协作组名称，如：架构评审与实现协作组')"
            autocomplete="off"
            @keydown.enter="handleEnterKey($event, create)"
          />
        </div>
        <button
          type="button"
          class="icon-btn grp-close-btn"
          :title="tr('关闭')"
          :aria-label="tr('关闭')"
          @click="emit('close')"
        >
          <X :size="16" />
        </button>
      </div>

      <!-- Island 2: Detached Configuration Crystal Sheet -->
      <div class="crystal-island grp-sheet" data-kyant-glass="card">
        <div class="grp-body">
          <!-- Section 1: Routing Strategy Optical Topology Cards -->
          <section class="grp-section">
            <div class="grp-sec-head">
              <span class="grp-sec-title">{{ tr("协作路由策略") }}</span>
              <span class="grp-sec-hint">
                {{ mode === 'free' ? tr("全员并行响应 · 支持 @ 指定") : tr("主持人统筹并按需调度成员") }}
              </span>
            </div>

            <div class="mode-grid" role="radiogroup" :aria-label="tr('协作路由策略')">
              <button
                type="button"
                role="radio"
                :aria-checked="mode === 'free'"
                class="mode-card"
                :class="{ active: mode === 'free' }"
                @click="mode = 'free'"
              >
                <div class="mode-preview" aria-hidden="true">
                  <svg class="mode-topo-svg" viewBox="0 0 180 56" fill="none">
                    <path d="M36 28 C64 28, 72 13, 108 13" class="topo-wire" />
                    <path d="M36 28 L108 28" class="topo-wire strong" />
                    <path d="M36 28 C64 28, 72 43, 108 43" class="topo-wire" />
                    <circle cx="32" cy="28" r="7.5" class="topo-node origin" />
                    <circle cx="32" cy="28" r="3" class="topo-core" />
                    <circle cx="114" cy="13" r="6" class="topo-node peer" />
                    <circle cx="114" cy="28" r="6" class="topo-node peer active" />
                    <circle cx="114" cy="43" r="6" class="topo-node peer" />
                    <rect x="130" y="9" width="28" height="8" rx="4" class="topo-pill" />
                    <rect x="130" y="24" width="36" height="8" rx="4" class="topo-pill accent" />
                    <rect x="130" y="39" width="24" height="8" rx="4" class="topo-pill" />
                  </svg>
                </div>
                <div class="mode-meta">
                  <div class="mode-meta-left">
                    <Zap :size="14" class="mode-ic" />
                    <span class="mode-name">{{ tr("自由并行") }}</span>
                  </div>
                  <span class="check-disc" :class="{ on: mode === 'free' }">
                    <Check v-if="mode === 'free'" :size="11" />
                  </span>
                </div>
                <p class="mode-desc">{{ tr("所有成员同步响应，或通过 @ 精确点名") }}</p>
              </button>

              <button
                type="button"
                role="radio"
                :aria-checked="mode === 'host'"
                class="mode-card"
                :class="{ active: mode === 'host' }"
                @click="mode = 'host'"
              >
                <div class="mode-preview" aria-hidden="true">
                  <svg class="mode-topo-svg" viewBox="0 0 180 56" fill="none">
                    <path d="M34 28 L76 28" class="topo-wire strong" />
                    <path d="M90 28 C110 28, 114 14, 138 14" class="topo-wire" />
                    <path d="M90 28 C110 28, 114 42, 138 42" class="topo-wire" />
                    <circle cx="28" cy="28" r="6.5" class="topo-node origin" />
                    <circle cx="83" cy="28" r="10.5" class="topo-node host-halo" />
                    <circle cx="83" cy="28" r="7" class="topo-node peer active" />
                    <circle cx="144" cy="14" r="6" class="topo-node peer" />
                    <circle cx="144" cy="42" r="6" class="topo-node peer" />
                    <rect x="156" y="10" width="14" height="8" rx="4" class="topo-pill" />
                    <rect x="156" y="38" width="14" height="8" rx="4" class="topo-pill" />
                  </svg>
                </div>
                <div class="mode-meta">
                  <div class="mode-meta-left">
                    <Crown :size="14" class="mode-ic" />
                    <span class="mode-name">{{ tr("主持人主导") }}</span>
                  </div>
                  <span class="check-disc" :class="{ on: mode === 'host' }">
                    <Check v-if="mode === 'host'" :size="11" />
                  </span>
                </div>
                <p class="mode-desc">{{ tr("首选主持人统筹分工，按需指派下一发言人") }}</p>
              </button>
            </div>
          </section>

          <!-- Section 2: Participating Agents Grid -->
          <section class="grp-section">
            <div class="grp-sec-head">
              <div class="grp-sec-left">
                <span class="grp-sec-title">{{ tr("参与成员") }}</span>
                <span class="grp-count-pill mono">{{ selected.length }} / {{ studio.agents.length }}</span>
              </div>
              <div class="grp-sec-ops">
                <span v-if="mode === 'host' && selected.length > 1" class="grp-sec-hint">{{ tr("点击皇冠切换主持人") }}</span>
                <button
                  v-if="studio.agents.length > 1"
                  type="button"
                  class="grp-link-btn"
                  @click="toggleSelectAll"
                >
                  {{ allSelected ? tr("恢复默认") : tr("全部加入") }}
                </button>
              </div>
            </div>

            <div v-if="studio.agents.length > 0" class="member-grid">
              <div
                v-for="ag in studio.agents"
                :key="ag.id"
                role="checkbox"
                :aria-checked="selected.includes(ag.id)"
                tabindex="0"
                class="member-card"
                :class="{
                  picked: selected.includes(ag.id),
                  'is-host': mode === 'host' && hostId === ag.id,
                }"
                @click="toggle(ag.id)"
                @keydown.enter.prevent="toggle(ag.id)"
                @keydown.space.prevent="toggle(ag.id)"
              >
                <span class="grp-icon-plinth">
                  <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="20" />
                </span>

                <div class="m-info">
                  <div class="m-title-row">
                    <span class="m-name">{{ ag.name }}</span>
                    <span v-if="mode === 'host' && hostId === ag.id" class="host-pill">
                      <Crown :size="10" />
                      <span>{{ tr("主持人") }}</span>
                    </span>
                  </div>
                  <div class="m-spec">{{ ag.specialty || ag.backend }}</div>
                </div>

                <div class="m-trailing">
                  <button
                    v-if="mode === 'host' && selected.includes(ag.id) && hostId !== ag.id"
                    type="button"
                    class="host-promote-btn"
                    :title="tr('将 {0} 设为主持人', [ag.name])"
                    :aria-label="tr('将 {0} 设为主持人', [ag.name])"
                    @click.stop="setHost(ag.id)"
                  >
                    <Crown :size="12" />
                  </button>
                  <span class="check-disc" :class="{ on: selected.includes(ag.id) }" aria-hidden="true">
                    <Check v-if="selected.includes(ag.id)" :size="11" />
                  </span>
                </div>
              </div>
            </div>

            <div v-else class="grp-empty">
              <Users :size="20" />
              <span>{{ tr("暂无可用智能体，请先在设置中启用 ACP 代理") }}</span>
            </div>
          </section>
        </div>

        <!-- Borderless Luminous Footer Strip -->
        <footer class="grp-foot">
          <div class="grp-foot-summary">
            <template v-if="selectedAgents.length > 0">
              <div class="avatar-stack" aria-hidden="true">
                <span
                  v-for="ag in selectedAgents.slice(0, 4)"
                  :key="ag.id"
                  class="stack-orb"
                  :class="{ host: mode === 'host' && hostId === ag.id }"
                  :title="ag.name"
                >
                  <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="14" />
                </span>
                <span v-if="selectedAgents.length > 4" class="stack-orb more mono">
                  +{{ selectedAgents.length - 4 }}
                </span>
              </div>
              <span class="summary-text">
                <template v-if="mode === 'host' && hostAgent"> {{ tr("由") }} <b>{{ hostAgent.name }}</b> {{ tr("主持 · 共") }} {{ selectedAgents.length }} {{ tr("位成员") }} </template>
                <template v-else> {{ tr("已选") }} {{ selectedAgents.length }} {{ tr("位成员 · 自由并行协作") }} </template>
              </span>
            </template>
            <span v-else class="summary-warn">{{ tr("请至少选择 1 位智能体成员") }}</span>
          </div>

          <div class="grp-foot-actions">
            <button type="button" class="btn btn-ghost grp-pill-act" @click="emit('close')"> {{ tr("取消") }} </button>
            <button
              type="button"
              class="btn btn-primary grp-pill-act grp-submit-btn"
              :disabled="!selected.length || creating"
              @click="create"
            >
              <Loader2 v-if="creating" :size="13.5" class="cb-spin" />
              <Sparkles v-else :size="13.5" />
              <span>{{ creating ? tr("创建中…") : tr("创建协作组") }}</span>
            </button>
          </div>
        </footer>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Full-viewport luminous backdrop veil matching SearchPalette & SettingsModal */
.grp-backdrop {
  position: fixed;
  inset: 0;
  z-index: 84;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px 18px;
  background: var(--glass-search-backdrop);
  animation: grpBackdropIn 160ms var(--ease-out);
}

@keyframes grpBackdropIn {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

.grp-stack {
  width: min(588px, 100%);
  max-height: min(84dvh, 668px);
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}

/* Kyant Refractive Liquid Glass Detached Islands */
.crystal-island {
  border: none;
  background: var(--glass-search-island-bg);
  box-shadow: var(--glass-search-island-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
}

/* Transform-only entrance keeps opacity=1 so liquid glass never flashes unblurred */
@keyframes grpFloatIn {
  from {
    transform: translate3d(0, 8px, 0) scale(0.988);
  }
  to {
    transform: translate3d(0, 0, 0) scale(1);
  }
}

/* ── Island 1: Floating Identity Capsule ── */
.grp-title-island {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 62px;
  padding: 10px 12px 10px 16px;
  border-radius: 20px;
  flex-shrink: 0;
  animation: grpFloatIn 170ms var(--ease-liquid);
}

.grp-hero-badge {
  width: 36px;
  height: 36px;
  border-radius: 12px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, var(--mon-subcard-bg));
  border: 1px solid color-mix(in srgb, var(--accent-color) 24%, var(--mon-card-border));
  box-shadow: inset 0 1px 0 var(--glass-light-diffuse);
}

.grp-title-field {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.grp-title-kicker {
  font-size: 10.5px;
  font-weight: 600;
  letter-spacing: 0.03em;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  line-height: 1.2;
}

.grp-title-input {
  width: 100%;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  padding: 0;
  font-family: var(--font-sans);
  font-size: 16px;
  font-weight: 560;
  letter-spacing: -0.014em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  line-height: 1.35;
}

.grp-title-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  font-weight: 430;
  opacity: 0.78;
}

.grp-close-btn {
  width: 30px;
  height: 30px;
  border-radius: 50%;
  flex-shrink: 0;
}

/* ── Island 2: Detached Configuration Sheet ── */
.grp-sheet {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  border-radius: 22px;
  overflow: hidden;
  animation: grpFloatIn 200ms var(--ease-liquid);
}

.grp-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  padding: 18px 20px 22px;
  display: flex;
  flex-direction: column;
  gap: 18px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 16px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 16px), transparent 100%);
}

.grp-section {
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.grp-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 0 2px;
}

.grp-sec-left,
.grp-sec-ops {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.grp-sec-title {
  font-size: 11.5px;
  font-weight: 600;
  letter-spacing: 0.025em;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.grp-sec-hint {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.84;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.grp-count-pill {
  display: inline-flex;
  align-items: center;
  height: 19px;
  padding: 0 7px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.grp-link-btn {
  font-size: 11.5px;
  font-weight: 550;
  color: var(--accent-color);
  padding: 2px 7px;
  border-radius: 999px;
  transition: background 130ms var(--ease-out);
}

.grp-link-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}

/* ── Routing Strategy Optical Topology Cards ── */
.mode-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.mode-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 11px 11px;
  border-radius: 16px;
  text-align: left;
  background: var(--mon-card-bg);
  border: 1.5px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  transition:
    border-color 160ms var(--ease-out),
    box-shadow 180ms var(--ease-liquid),
    background 150ms var(--ease-out);
}

.mode-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--mon-card-border));
}

.mode-card.active {
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 7%, var(--mon-card-bg));
  box-shadow:
    var(--mon-card-shadow),
    0 0 0 3px color-mix(in srgb, var(--accent-color) 15%, transparent);
}

.mode-preview {
  height: 58px;
  border-radius: 10px;
  background: var(--mon-subcard-bg);
  border: 1px solid color-mix(in srgb, var(--mon-card-border) 82%, transparent);
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  padding: 4px 8px;
}

.mode-topo-svg {
  width: 100%;
  height: 100%;
  max-width: 184px;
}

.topo-wire {
  stroke: color-mix(in srgb, var(--vibrancy-text-muted, var(--ink-muted)) 42%, transparent);
  stroke-width: 1.4;
  stroke-linecap: round;
  transition: stroke 160ms var(--ease-out);
}

.topo-wire.strong {
  stroke: color-mix(in srgb, var(--accent-color) 55%, var(--vibrancy-text-muted, var(--ink-muted)));
  stroke-width: 1.7;
}

.mode-card.active .topo-wire {
  stroke: color-mix(in srgb, var(--accent-color) 48%, transparent);
}

.mode-card.active .topo-wire.strong {
  stroke: var(--accent-color);
}

.topo-node.origin {
  fill: var(--mon-card-bg);
  stroke: color-mix(in srgb, var(--vibrancy-text-secondary, var(--ink-secondary)) 46%, transparent);
  stroke-width: 1.4;
}

.topo-core {
  fill: var(--accent-color);
  opacity: 0.78;
}

.topo-node.peer {
  fill: var(--mon-card-bg);
  stroke: var(--mon-card-border);
  stroke-width: 1.4;
}

.topo-node.peer.active {
  fill: color-mix(in srgb, var(--accent-color) 20%, var(--mon-card-bg));
  stroke: var(--accent-color);
}

.topo-node.host-halo {
  fill: color-mix(in srgb, var(--accent-color) 12%, transparent);
  stroke: color-mix(in srgb, var(--accent-color) 32%, transparent);
  stroke-width: 1;
}

.topo-pill {
  fill: color-mix(in srgb, var(--vibrancy-text-muted, var(--ink-muted)) 20%, transparent);
}

.topo-pill.accent {
  fill: color-mix(in srgb, var(--accent-color) 26%, transparent);
}

.mode-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 2px;
}

.mode-meta-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.mode-ic {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
  transition: color 140ms var(--ease-out);
}

.mode-card.active .mode-ic {
  color: var(--accent-color);
}

.mode-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.mode-desc {
  margin: 0;
  padding: 0 2px;
  font-size: 11.5px;
  line-height: 1.42;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

/* Shared circular selection indicator (mirrors SettingsAccountPane .theme-check) */
.check-disc {
  width: 19px;
  height: 19px;
  border-radius: 50%;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1.5px solid color-mix(in srgb, var(--vibrancy-text-muted, var(--ink-muted)) 38%, transparent);
  background: transparent;
  color: #ffffff;
  transition:
    background 150ms var(--ease-out),
    border-color 150ms var(--ease-out),
    box-shadow 150ms var(--ease-out);
}

.check-disc.on {
  border-color: var(--accent-solid);
  background: var(--accent-solid);
  box-shadow: 0 2px 7px -2px color-mix(in srgb, var(--accent-solid) 55%, transparent);
}

/* ── Member Selection Grid ── */
.member-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 9px;
}

.member-card {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 11px;
  border-radius: 14px;
  cursor: pointer;
  user-select: none;
  background: var(--mon-card-bg);
  border: 1.5px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  transition:
    border-color 150ms var(--ease-out),
    background 150ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid);
}

.member-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--mon-card-border));
}

.member-card:focus-visible {
  outline: none;
  box-shadow:
    var(--mon-card-shadow),
    0 0 0 3px color-mix(in srgb, var(--accent-color) 24%, transparent);
}

.member-card.picked {
  border-color: color-mix(in srgb, var(--accent-color) 78%, var(--mon-card-border));
  background: color-mix(in srgb, var(--accent-color) 8.5%, var(--mon-card-bg));
}

.member-card.is-host {
  border-color: var(--accent-color);
  box-shadow:
    var(--mon-card-shadow),
    0 0 0 2.5px color-mix(in srgb, var(--accent-color) 16%, transparent);
}

.grp-icon-plinth {
  width: 36px;
  height: 36px;
  border-radius: 11px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: inset 0 1px 0 var(--glass-light-diffuse);
}

.m-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.m-title-row {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.m-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.host-pill {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 18px;
  padding: 0 6px;
  border-radius: 999px;
  flex-shrink: 0;
  font-size: 10px;
  font-weight: 600;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, transparent);
}

.m-spec {
  font-size: 11.2px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.m-trailing {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}

.host-promote-btn {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  transition: color 130ms ease, border-color 130ms ease, background 130ms ease;
}

.host-promote-btn:hover {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--mon-card-border));
  background: color-mix(in srgb, var(--accent-color) 12%, var(--mon-subcard-bg));
}

.grp-empty {
  padding: 32px 16px;
  border-radius: 16px;
  background: var(--mon-subcard-bg);
  border: 1px dashed var(--mon-card-border);
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

/* ── Borderless Floating Footer ── */
.grp-foot {
  padding: 12px 18px 14px;
  border-top: 1px solid var(--mon-grid-line);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-shrink: 0;
}

.grp-foot-summary {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
  flex: 1;
}

.avatar-stack {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.stack-orb {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-card-bg);
  border: 1.5px solid var(--glass-rim-border-top);
  box-shadow: 0 2px 6px rgba(15, 23, 42, 0.12);
}

.stack-orb + .stack-orb {
  margin-left: -7px;
}

.stack-orb.host {
  border-color: var(--accent-color);
}

.stack-orb.more {
  font-size: 10px;
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--mon-subcard-bg);
}

.summary-text {
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.summary-text b {
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.summary-warn {
  font-size: 12px;
  color: var(--warn);
}

.grp-foot-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.grp-pill-act {
  height: 34px;
  padding: 0 15px;
  border-radius: 999px;
}

.grp-submit-btn {
  padding: 0 17px;
  font-weight: 560;
}

@media (max-width: 640px) {
  .grp-backdrop {
    align-items: flex-end;
    padding: max(12px, var(--safe-top)) 10px max(10px, var(--safe-bottom));
  }

  .grp-stack {
    max-height: calc(100dvh - 20px - var(--safe-top) - var(--safe-bottom));
    gap: 8px;
  }

  .grp-title-island {
    min-height: 56px;
    padding: 8px 10px 8px 14px;
    border-radius: 18px;
  }

  .grp-title-input {
    font-size: 16px;
  }

  .grp-sheet {
    border-radius: 20px;
  }

  .grp-body {
    padding: 14px 14px 18px;
    gap: 15px;
  }

  .mode-grid,
  .member-grid {
    grid-template-columns: 1fr;
  }

  .mode-preview {
    height: 48px;
  }

  .grp-foot {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    padding: 12px 14px 14px;
  }

  .grp-foot-actions {
    justify-content: flex-end;
  }
}
</style>
