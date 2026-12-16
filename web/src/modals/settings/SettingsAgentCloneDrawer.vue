<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { Copy, KeyRound, Sparkles, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import type { Agent } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'

export interface AgentClonePayload {
  sourceId: string
  newId: string
  name: string
  mode: 'isolated' | 'persona'
  specialty: string
  defaultModel: string
  defaultEffort: string
  systemPrompt: string
  adminOnly: boolean
  enabled: boolean
}

const props = defineProps<{
  source: Agent
  saving?: boolean
}>()

const emit = defineEmits<{
  close: []
  clone: [payload: AgentClonePayload]
}>()

const mode = ref<'isolated' | 'persona'>('isolated')
const newId = ref('')
const name = ref('')
const specialty = ref('')
const defaultModel = ref('')
const defaultEffort = ref('')
const systemPrompt = ref('')
const adminOnly = ref(true)
const enabled = ref(true)

watch(
  () => props.source,
  (src) => {
    const suffix = Math.random().toString(36).slice(2, 6)
    mode.value = src.backend === 'codex' ? 'isolated' : 'persona'
    newId.value = `${src.id}-${suffix}`
    name.value = `${src.name || src.id} (${suffix})`
    specialty.value = src.specialty || ''
    defaultModel.value = src.defaultModel || ''
    defaultEffort.value = src.defaultEffort || ''
    systemPrompt.value = src.systemPrompt || ''
    adminOnly.value = mode.value === 'isolated' ? true : Boolean(src.adminOnly)
    enabled.value = true
  },
  { immediate: true },
)

function selectMode(next: 'isolated' | 'persona') {
  mode.value = next
  if (next === 'isolated') {
    adminOnly.value = true
  } else {
    adminOnly.value = Boolean(props.source.adminOnly)
  }
}

const canSubmit = computed(() => Boolean(newId.value.trim() && !props.saving))

function submitClone() {
  if (!canSubmit.value) return
  emit('clone', {
    sourceId: props.source.id,
    newId: newId.value.trim(),
    name: name.value.trim(),
    mode: mode.value,
    specialty: specialty.value.trim(),
    defaultModel: defaultModel.value.trim(),
    defaultEffort: defaultEffort.value.trim(),
    systemPrompt: systemPrompt.value,
    adminOnly: adminOnly.value,
    enabled: enabled.value,
  })
}
</script>

<template>
  <div class="set-drawer">
    <div class="set-drawer-head">
      <div class="clone-head-title">
        <Copy :size="15" />
        <h3 class="set-drawer-title">{{ tr('克隆代理实例') }}</h3>
      </div>
      <button type="button" class="icon-btn set-close-btn" @click="emit('close')">
        <X :size="15" />
      </button>
    </div>

    <div class="set-drawer-body">
      <div class="clone-src-card">
        <AgentIcon :backend="source.backend || source.id" :name="source.name" :icon="source.icon" :size="20" />
        <div class="clone-src-meta">
          <div class="set-row-title">{{ source.name }}</div>
          <div class="set-row-sub mono">{{ source.id }} · {{ source.backend }}</div>
        </div>
      </div>

      <div class="set-field-group">
        <span class="set-field-label">{{ tr('克隆模式') }}</span>
        <div class="clone-mode-grid">
          <button
            type="button"
            class="clone-mode-card"
            :class="{ active: mode === 'isolated' }"
            @click="selectMode('isolated')"
          >
            <div class="clone-mode-head">
              <KeyRound :size="14" />
              <span>{{ tr('独立账号实例') }}</span>
            </div>
            <p>{{ tr('自动分配隔离凭据目录，不复制原密钥，可直接独立登录或绑定中转站') }}</p>
          </button>

          <button
            type="button"
            class="clone-mode-card"
            :class="{ active: mode === 'persona' }"
            @click="selectMode('persona')"
          >
            <div class="clone-mode-head">
              <Sparkles :size="14" />
              <span>{{ tr('角色分身') }}</span>
            </div>
            <p>{{ tr('复用源代理账号凭据，自定义专长、默认模型与系统提示词用于协作分工') }}</p>
          </button>
        </div>
      </div>

      <div class="set-field-grid2">
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('新代理 ID') }}</span>
          <input v-model="newId" class="field mono" :placeholder="tr('字母数字._-')" />
        </label>
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('显示名称') }}</span>
          <input v-model="name" class="field" :placeholder="tr('如 Codex 审查官 / Codex 备用号')" />
        </label>
      </div>

      <label class="set-field-group">
        <span class="set-field-label">{{ tr('定位与专长') }}</span>
        <input v-model="specialty" class="field" :placeholder="tr('描述该实例擅长承接的任务')" />
      </label>

      <div class="set-field-grid2">
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('默认模型') }}</span>
          <input v-model="defaultModel" class="field mono" :placeholder="tr('可选')" />
        </label>
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('默认思考强度') }}</span>
          <input v-model="defaultEffort" class="field mono" :placeholder="tr('可选')" />
        </label>
      </div>

      <label class="set-field-group">
        <span class="set-field-label">{{ tr('专属系统提示词 (System Prompt)') }}</span>
        <textarea
          v-model="systemPrompt"
          rows="4"
          class="field mono clone-prompt"
          :placeholder="tr('可选：为该分身定制专属指令与输出风格')"
        />
      </label>

      <div class="set-switch-row">
        <div class="set-switch-meta">
          <span class="set-switch-title">{{ tr('仅管理员可见') }}</span>
          <span class="set-switch-sub">{{ tr('独立账号实例建议保持仅管理员可见') }}</span>
        </div>
        <GlassSwitch v-model="adminOnly" :label="tr('仅管理员可见')" />
      </div>

      <div class="set-switch-row">
        <div class="set-switch-meta">
          <span class="set-switch-title">{{ tr('创建后立即启用') }}</span>
          <span class="set-switch-sub">{{ tr('关闭则先停用，待完成登录测试后再启用') }}</span>
        </div>
        <GlassSwitch v-model="enabled" :label="tr('创建后立即启用')" />
      </div>
    </div>

    <div class="set-drawer-foot">
      <button type="button" class="btn btn-ghost" @click="emit('close')">{{ tr('取消') }}</button>
      <button type="button" class="btn btn-primary" :disabled="!canSubmit" @click="submitClone">
        {{ saving ? tr('克隆中…') : tr('创建实例') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.clone-head-title {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.clone-src-card {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.clone-src-meta {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.clone-mode-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.clone-mode-card {
  text-align: left;
  padding: 10px 11px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  display: flex;
  flex-direction: column;
  gap: 5px;
  transition: border-color 140ms var(--ease-out), background 140ms var(--ease-out);
}

.clone-mode-card.active {
  border-color: color-mix(in srgb, var(--accent-color) 48%, transparent);
  background: color-mix(in srgb, var(--accent-color) 10%, var(--mon-subcard-bg));
}

.clone-mode-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.clone-mode-card.active .clone-mode-head {
  color: var(--accent-color);
}

.clone-mode-card p {
  margin: 0;
  font-size: 11px;
  line-height: 1.45;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.clone-prompt {
  min-height: 84px;
  line-height: 1.5;
  font-size: 12px;
  resize: vertical;
}
</style>
