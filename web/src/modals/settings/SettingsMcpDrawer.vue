<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { Eye, EyeOff, KeyRound, Plug, Plus, RotateCcw, Trash2, X } from 'lucide-vue-next'
import type { Agent, MCPServer } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'

export interface McpSavePayload {
  id: string
  name: string
  transport: 'stdio' | 'http' | 'sse'
  command: string
  args: string[]
  url: string
  envSet?: Record<string, string>
  envUnset?: string[]
  headerSet?: Record<string, string>
  headerUnset?: string[]
  enabled: boolean
  applyToAll: boolean
  agentIds: string[]
}

const props = defineProps<{
  mcp: MCPServer | null
  agents: Agent[]
  saving?: boolean
}>()

const emit = defineEmits<{
  close: []
  save: [payload: McpSavePayload]
}>()

const isEditing = computed(() => Boolean(props.mcp))

const id = ref('')
const name = ref('')
const transport = ref<'stdio' | 'http' | 'sse'>('stdio')
const command = ref('')
const args = ref<string[]>([])
const newArg = ref('')
const url = ref('')
const enabled = ref(true)
const applyToAll = ref(true)
const selectedAgents = ref<string[]>([])

const existingEnvKeys = ref<string[]>([])
const unsetEnvKeys = ref<string[]>([])
const envRows = ref<{ key: string; value: string; visible: boolean }[]>([])

const existingHeaderKeys = ref<string[]>([])
const unsetHeaderKeys = ref<string[]>([])
const headerRows = ref<{ key: string; value: string; visible: boolean }[]>([])

watch(
  () => props.mcp,
  (m) => {
    unsetEnvKeys.value = []
    envRows.value = []
    unsetHeaderKeys.value = []
    headerRows.value = []
    newArg.value = ''
    if (m) {
      id.value = m.id
      name.value = m.name || m.id
      transport.value = (m.transport === 'http' || m.transport === 'sse' ? m.transport : 'stdio')
      command.value = m.command || ''
      args.value = Array.isArray(m.args) ? [...m.args] : []
      url.value = m.url || ''
      enabled.value = m.enabled !== false
      applyToAll.value = m.applyToAll !== false
      selectedAgents.value = Array.isArray(m.agentIds) ? [...m.agentIds] : []
      existingEnvKeys.value = Array.isArray(m.envKeys) ? [...m.envKeys] : []
      existingHeaderKeys.value = Array.isArray(m.headerKeys) ? [...m.headerKeys] : []
    } else {
      id.value = ''
      name.value = ''
      transport.value = 'stdio'
      command.value = ''
      args.value = []
      url.value = ''
      enabled.value = true
      applyToAll.value = true
      selectedAgents.value = []
      existingEnvKeys.value = []
      existingHeaderKeys.value = []
    }
  },
  { immediate: true },
)

function addArg() {
  const raw = newArg.value.trim()
  if (!raw) return
  args.value = [...args.value, ...raw.split(/\s+/).filter(Boolean)]
  newArg.value = ''
}

function removeArg(idx: number) {
  args.value = args.value.filter((_, i) => i !== idx)
}

function toggleAgent(agentId: string) {
  if (selectedAgents.value.includes(agentId)) {
    selectedAgents.value = selectedAgents.value.filter((x) => x !== agentId)
  } else {
    selectedAgents.value = [...selectedAgents.value, agentId]
  }
}

function toggleUnset(kind: 'env' | 'header', key: string) {
  const list = kind === 'env' ? unsetEnvKeys : unsetHeaderKeys
  list.value = list.value.includes(key) ? list.value.filter((k) => k !== key) : [...list.value, key]
}

function addKVRow(kind: 'env' | 'header', presetKey = '') {
  const list = kind === 'env' ? envRows : headerRows
  list.value = [...list.value, { key: presetKey, value: '', visible: false }]
}

function removeKVRow(kind: 'env' | 'header', idx: number) {
  const list = kind === 'env' ? envRows : headerRows
  list.value = list.value.filter((_, i) => i !== idx)
}

const canSubmit = computed(() => {
  if (props.saving || !id.value.trim()) return false
  if (transport.value === 'stdio') return Boolean(command.value.trim())
  return /^https?:\/\//i.test(url.value.trim())
})

function handleSave() {
  if (!canSubmit.value) return
  if (newArg.value.trim()) addArg()

  const envSet: Record<string, string> = {}
  for (const r of envRows.value) {
    if (r.key.trim()) envSet[r.key.trim()] = r.value
  }
  const envUnset = unsetEnvKeys.value.filter((k) => !(k in envSet))

  const headerSet: Record<string, string> = {}
  for (const r of headerRows.value) {
    if (r.key.trim()) headerSet[r.key.trim()] = r.value
  }
  const headerUnset = unsetHeaderKeys.value.filter((k) => !(k in headerSet))

  emit('save', {
    id: id.value.trim(),
    name: name.value.trim(),
    transport: transport.value,
    command: command.value.trim(),
    args: [...args.value],
    url: url.value.trim(),
    ...(Object.keys(envSet).length > 0 ? { envSet } : {}),
    ...(envUnset.length > 0 ? { envUnset } : {}),
    ...(Object.keys(headerSet).length > 0 ? { headerSet } : {}),
    ...(headerUnset.length > 0 ? { headerUnset } : {}),
    enabled: enabled.value,
    applyToAll: applyToAll.value,
    agentIds: applyToAll.value ? [] : [...selectedAgents.value],
  })
}
</script>

<template>
  <div class="set-drawer wide">
    <div class="set-drawer-head">
      <div class="mcp-drawer-head-title">
        <Plug :size="15" />
        <h3 class="set-drawer-title">
          {{ isEditing ? tr('编辑 MCP 工具') : tr('新增 MCP 工具') }}
        </h3>
      </div>
      <button type="button" class="icon-btn set-close-btn" @click="emit('close')">
        <X :size="15" />
      </button>
    </div>

    <div class="set-drawer-body">
      <div class="set-field-grid2">
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('服务 ID') }}</span>
          <input v-model="id" class="field mono" :disabled="isEditing" :placeholder="tr('如 context7 / self-evolve')" />
        </label>
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('显示名称') }}</span>
          <input v-model="name" class="field" :placeholder="tr('如 Context7 Docs')" />
        </label>
      </div>

      <div class="set-field-group">
        <span class="set-field-label">{{ tr('传输协议') }}</span>
        <div class="set-seg-row">
          <button
            v-for="tp in (['stdio', 'http', 'sse'] as const)"
            :key="tp"
            type="button"
            class="set-seg-chip mono"
            :class="{ active: transport === tp }"
            @click="transport = tp"
          >
            {{ tp.toUpperCase() }}
          </button>
        </div>
      </div>

      <template v-if="transport === 'stdio'">
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('可执行命令') }}</span>
          <input v-model="command" class="field mono" :placeholder="tr('如 npx / node / uvx')" />
        </label>

        <div class="set-field-group">
          <span class="set-field-label">{{ tr('命令参数 (Args)') }}</span>
          <div v-if="args.length > 0" class="mcp-chip-list">
            <span v-for="(arg, idx) in args" :key="`${idx}-${arg}`" class="mcp-chip mono">
              <span>{{ arg }}</span>
              <button type="button" class="mcp-chip-del" @click="removeArg(idx)"><X :size="11" /></button>
            </span>
          </div>
          <div class="mcp-inline-add">
            <input
              v-model="newArg"
              class="field mono"
              :placeholder="tr('回车添加参数，如 -y @upstash/context7-mcp')"
              @keydown.enter.prevent="addArg"
            />
            <button type="button" class="btn btn-ghost btn-sm" :disabled="!newArg.trim()" @click="addArg">
              <Plus :size="12.5" /><span>{{ tr('添加') }}</span>
            </button>
          </div>
        </div>

        <div class="set-field-group">
          <div class="mcp-kv-head">
            <span class="set-field-label">{{ tr('环境变量 (只写不读)') }}</span>
            <button type="button" class="btn btn-ghost btn-sm" @click="addKVRow('env')">
              <Plus :size="12.5" /><span>{{ tr('新增变量') }}</span>
            </button>
          </div>
          <div v-if="existingEnvKeys.length > 0" class="mcp-chip-list">
            <span
              v-for="k in existingEnvKeys"
              :key="k"
              class="mcp-chip mono"
              :class="{ removing: unsetEnvKeys.includes(k) }"
            >
              <KeyRound :size="11" />
              <span>{{ k }}</span>
              <button type="button" class="mcp-chip-act" @click="addKVRow('env', k)">{{ tr('改写') }}</button>
              <button type="button" class="mcp-chip-act danger" @click="toggleUnset('env', k)">
                <RotateCcw v-if="unsetEnvKeys.includes(k)" :size="11" />
                <Trash2 v-else :size="11" />
              </button>
            </span>
          </div>
          <div v-for="(row, idx) in envRows" :key="idx" class="mcp-kv-row">
            <input v-model="row.key" class="field mono mcp-kv-key" :placeholder="tr('变量名')" />
            <div class="mcp-kv-val-wrap">
              <input v-model="row.value" :type="row.visible ? 'text' : 'password'" class="field mono" autocomplete="off" :placeholder="tr('变量值')" />
              <button type="button" class="icon-btn mcp-eye-btn" @click="row.visible = !row.visible">
                <EyeOff v-if="row.visible" :size="13" /><Eye v-else :size="13" />
              </button>
            </div>
            <button type="button" class="icon-btn" @click="removeKVRow('env', idx)"><Trash2 :size="13" /></button>
          </div>
        </div>
      </template>

      <template v-else>
        <label class="set-field-group">
          <span class="set-field-label">{{ tr('MCP 端点地址 (URL)') }}</span>
          <input v-model="url" type="url" class="field mono" :placeholder="tr('如 https://mcp.example.com/v1')" />
        </label>

        <div class="set-field-group">
          <div class="mcp-kv-head">
            <span class="set-field-label">{{ tr('HTTP 请求头 (Headers · 只写不读)') }}</span>
            <button type="button" class="btn btn-ghost btn-sm" @click="addKVRow('header')">
              <Plus :size="12.5" /><span>{{ tr('新增请求头') }}</span>
            </button>
          </div>
          <div v-if="existingHeaderKeys.length > 0" class="mcp-chip-list">
            <span
              v-for="k in existingHeaderKeys"
              :key="k"
              class="mcp-chip mono"
              :class="{ removing: unsetHeaderKeys.includes(k) }"
            >
              <KeyRound :size="11" />
              <span>{{ k }}</span>
              <button type="button" class="mcp-chip-act" @click="addKVRow('header', k)">{{ tr('改写') }}</button>
              <button type="button" class="mcp-chip-act danger" @click="toggleUnset('header', k)">
                <RotateCcw v-if="unsetHeaderKeys.includes(k)" :size="11" />
                <Trash2 v-else :size="11" />
              </button>
            </span>
          </div>
          <div v-for="(row, idx) in headerRows" :key="idx" class="mcp-kv-row">
            <input v-model="row.key" class="field mono mcp-kv-key" :placeholder="tr('如 Authorization')" />
            <div class="mcp-kv-val-wrap">
              <input v-model="row.value" :type="row.visible ? 'text' : 'password'" class="field mono" autocomplete="off" :placeholder="tr('如 Bearer sk-...')" />
              <button type="button" class="icon-btn mcp-eye-btn" @click="row.visible = !row.visible">
                <EyeOff v-if="row.visible" :size="13" /><Eye v-else :size="13" />
              </button>
            </div>
            <button type="button" class="icon-btn" @click="removeKVRow('header', idx)"><Trash2 :size="13" /></button>
          </div>
        </div>
      </template>

      <div class="set-switch-row">
        <div class="set-switch-meta">
          <span class="set-switch-title">{{ tr('应用于全部代理') }}</span>
          <span class="set-switch-sub">{{ tr('关闭后可勾选仅对特定 ACP 代理注入此 MCP') }}</span>
        </div>
        <GlassSwitch v-model="applyToAll" :label="tr('应用于全部代理')" />
      </div>

      <div v-if="!applyToAll" class="set-field-group">
        <span class="set-field-label">{{ tr('选择注入的目标代理') }}</span>
        <div class="mcp-agent-chips">
          <button
            v-for="ag in agents"
            :key="ag.id"
            type="button"
            class="set-seg-chip"
            :class="{ active: selectedAgents.includes(ag.id) }"
            @click="toggleAgent(ag.id)"
          >
            {{ ag.name }} ({{ ag.id }})
          </button>
        </div>
      </div>

      <div class="set-switch-row">
        <div class="set-switch-meta">
          <span class="set-switch-title">{{ tr('启用该 MCP 服务') }}</span>
          <span class="set-switch-sub">{{ tr('保存后将自动回收空闲代理连接以在下轮会话生效') }}</span>
        </div>
        <GlassSwitch v-model="enabled" :label="tr('启用该 MCP 服务')" />
      </div>
    </div>

    <div class="set-drawer-foot">
      <button type="button" class="btn btn-ghost" @click="emit('close')">{{ tr('取消') }}</button>
      <button type="button" class="btn btn-primary" :disabled="!canSubmit" @click="handleSave">
        {{ saving ? tr('保存中') : tr('保存 MCP') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.mcp-drawer-head-title {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mcp-chip-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.mcp-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 8px;
  border-radius: 8px;
  font-size: 11.5px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.mcp-chip.removing {
  opacity: 0.5;
  text-decoration: line-through;
}

.mcp-chip-del {
  display: inline-flex;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.mcp-chip-del:hover {
  color: var(--danger);
}

.mcp-chip-act {
  font-size: 10.5px;
  color: var(--accent-color);
  display: inline-flex;
}

.mcp-chip-act.danger {
  color: var(--danger);
}

.mcp-inline-add {
  display: flex;
  gap: 8px;
}

.mcp-inline-add .field {
  flex: 1;
}

.mcp-kv-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.mcp-kv-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.mcp-kv-key {
  width: 40%;
}

.mcp-kv-val-wrap {
  position: relative;
  flex: 1;
  display: flex;
  align-items: center;
}

.mcp-kv-val-wrap .field {
  width: 100%;
  padding-right: 32px;
}

.mcp-eye-btn {
  position: absolute;
  right: 3px;
  width: 26px;
  height: 26px;
}

.mcp-agent-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
</style>
