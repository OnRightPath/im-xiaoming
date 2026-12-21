<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import {
  CheckCircle2,
  Eye,
  EyeOff,
  Loader2,
  Play,
  Plus,
  RotateCcw,
  Trash2,
  X,
  AlertTriangle,
  KeyRound,
} from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import { dispatchCommand } from '@/kernel/protocol'
import type { Agent, AgentTestResult, IsolatedProfile, ProviderTemplate, RelayProfile } from '@/kernel/types'
import { AGENT_ICON_CHOICES } from '@/utils/agentIcons'
import { extractErrorMessage } from '@/utils/errorMessage'
import AgentRelaySelect from './AgentRelaySelect.vue'
import GlassSwitch from './GlassSwitch.vue'

export interface AgentSavePayload {
  sandboxId?: string
  relayId?: string
  id: string
  name: string
  backend: string
  command: string
  args: string[]
  envSet?: Record<string, string>
  envUnset?: string[]
  icon: string
  specialty: string
  defaultModel: string
  defaultEffort: string
  models?: string[]
  systemPrompt: string
  adminOnly: boolean
  enabled: boolean
}

const props = defineProps<{
  agent: Agent | null
  templates: ProviderTemplate[]
  profiles?: IsolatedProfile[]
  agents?: Agent[]
  relays?: RelayProfile[]
  saving?: boolean
}>()

const emit = defineEmits<{
  close: []
  relays: [items: RelayProfile[]]
  save: [payload: AgentSavePayload]
}>()

const isEditing = computed(() => Boolean(props.agent))

const id = ref('')
const name = ref('')
const backend = ref('acp')
const sandboxId = ref('')
const relayId = ref('')
const editingRelay = ref(false)
const command = ref('')
const args = ref<string[]>([])
const newArgInput = ref('')
const icon = ref('')
const specialty = ref('')
const defaultModel = ref('')
const defaultEffort = ref('')
const systemPrompt = ref('')
const adminOnly = ref(false)
const enabled = ref(true)
const existingEnvKeys = ref<string[]>([])
const unsetEnvKeys = ref<string[]>([])
const envEntries = ref<{ key: string; value: string; visible: boolean }[]>([])

const testing = ref(false)
const testResult = ref<AgentTestResult | null>(null)
const testError = ref('')

const template = computed(() => props.templates.find(t => t.id === backend.value))
const sandboxes = computed(() => (props.profiles || []).filter(p => template.value?.sandboxIds?.includes(p.id)))
const sandbox = computed(() => props.profiles?.find(p => p.id === sandboxId.value))
const isSandbox = computed(() => !!sandboxId.value || props.agent?.backend === 'isolated')
const provider = computed(() => isSandbox.value
  ? props.templates.find(t => t.sandboxIds?.includes(sandboxId.value))?.id
  : backend.value)
const showRelay = computed(() => props.templates.some(t => t.id === provider.value && t.supportsRelay)
  && (provider.value === 'claude' || !isEditing.value && !isSandbox.value))
const relay = computed(() => props.relays?.find(p => p.id === relayId.value && p.provider === provider.value && p.hasKey))
const restricted = computed(() => isSandbox.value || !!relayId.value)
const custom = computed(() => !template.value || template.value.id === 'custom-acp')
const backendOverride = ref('')
const proposedName = computed(() => {
  const agent = template.value?.name || sandbox.value?.name || backend.value
  const preset = relay.value?.name
  if (!preset) return sandbox.value?.name || agent
  return preset.toLowerCase().includes(provider.value || '') ? preset : agent + ' · ' + preset
})
function sandboxLabel(p: IsolatedProfile) {
  const runtime = p.kvm ? 'KVM' : p.ssh ? tr('远程容器') : 'Docker'
  return tr('隔离沙箱') + ' · ' + (sandboxes.value.length > 1 || isEditing.value ? p.name : runtime)
}
const proposedID = computed(() => {
  const base = (sandboxId.value || backend.value || 'acp').slice(0, 56)
  const used = new Set([...(props.agents || []), ...(props.profiles || [])].map(item => item.id))
  if (!used.has(base)) return base
  let n = 2
  while (used.has(base + '-' + n)) n++
  return base + '-' + n
})
const agentID = computed(() => id.value.trim() || proposedID.value)
const validation = computed(() => {
  if (!isEditing.value && (props.agents?.some(a => a.id === agentID.value) || props.profiles?.some(p => p.id === agentID.value))) return tr('代理 ID 已存在，请换一个')
  if (!isEditing.value && !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(agentID.value)) return tr('请检查代理 ID')
  if (!isEditing.value && (agentID.value.startsWith('isolated-') !== isSandbox.value || agentID.value.includes('..'))) return tr('请检查代理 ID')
  if (isSandbox.value && !sandbox.value) return tr('隔离环境不可用')
  if (relayId.value && !relay.value) return tr('中转站不可用')
  if (sandbox.value && relay.value) {
    const host = relay.value.baseUrl.replace(/^https:\/\//, '')
    if (!sandbox.value.socks || !['ANTHROPIC_API_KEY', 'CLAUDE_API_KEY'].includes(sandbox.value.credential || '') || !sandbox.value.hosts?.includes(host)) {
      return tr('请先在隔离环境中启用 Claude 密钥和网络，并允许 {0}', [host])
    }
  }
  return ''
})

const effortPresets = ['', 'low', 'medium', 'high', 'xhigh', 'on', 'off']

function hydrateFromAgent(ag: Agent | null) {
  testResult.value = null
  testError.value = ''
  unsetEnvKeys.value = []
  envEntries.value = []
  newArgInput.value = ''
  relayId.value = ag?.relayId || ''
  sandboxId.value = ag?.sandboxId || ''
  editingRelay.value = false
  if (ag) {
    id.value = ag.id
    name.value = ag.name || ag.id
    backend.value = ag.backend || 'custom-acp'
    command.value = ag.command || ''
    args.value = Array.isArray(ag.args) ? [...ag.args] : []
    icon.value = ag.icon || ''
    specialty.value = ag.specialty || ''
    defaultModel.value = ag.defaultModel || ''
    defaultEffort.value = ag.defaultEffort || ''
    systemPrompt.value = ag.systemPrompt || ''
    adminOnly.value = Boolean(ag.adminOnly)
    enabled.value = ag.enabled !== false
    existingEnvKeys.value = Array.isArray(ag.envKeys) ? [...ag.envKeys] : []
  } else {
    const first = props.templates.find(t => t.id === 'claude') || props.templates[0]
    applyTemplate(first?.id || 'custom-acp')
    enabled.value = true
    adminOnly.value = false
    existingEnvKeys.value = []
  }
}

watch(() => props.agent, hydrateFromAgent, { immediate: true })

function applyTemplate(next: string) {
  backendOverride.value = ''
  backend.value = next
  const tpl = template.value
  id.value = ''
  name.value = ''
  command.value = tpl?.defaultCommand || ''
  args.value = [...(tpl?.defaultArgs || [])]
  newArgInput.value = ''
  icon.value = tpl?.icon || ''
  specialty.value = tpl?.specialty || ''
  defaultEffort.value = tpl?.defaultEffort || ''
  defaultModel.value = ''
  envEntries.value = []
  relayId.value = ''
  sandboxId.value = ''
  testResult.value = null
  testError.value = ''
}

function selectSandbox(next: string) {
  sandboxId.value = next
  id.value = ''
  if (!showRelay.value) relayId.value = ''
  testResult.value = null
  testError.value = ''
}

function splitArgLine(raw: string): string[] {
  const tokens: string[] = []
  let cur = ''
  let quote: '"' | "'" | null = null
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i]
    if (quote) {
      if (ch === quote) {
        quote = null
      } else {
        cur += ch
      }
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      continue
    }
    if (/\s/.test(ch)) {
      if (cur) {
        tokens.push(cur)
        cur = ''
      }
      continue
    }
    cur += ch
  }
  if (cur) tokens.push(cur)
  return tokens
}

function addArgFromInput() {
  const raw = newArgInput.value.trim()
  if (!raw) return
  const parts = splitArgLine(raw)
  if (parts.length > 0) {
    args.value = [...args.value, ...parts]
  }
  newArgInput.value = ''
}

function removeArg(idx: number) {
  args.value = args.value.filter((_, i) => i !== idx)
}

function toggleUnsetEnvKey(key: string) {
  if (unsetEnvKeys.value.includes(key)) {
    unsetEnvKeys.value = unsetEnvKeys.value.filter((k) => k !== key)
  } else {
    unsetEnvKeys.value = [...unsetEnvKeys.value, key]
  }
}

function addEnvRow(presetKey = '') {
  envEntries.value = [...envEntries.value, { key: presetKey, value: '', visible: false }]
}

function removeEnvRow(idx: number) {
  envEntries.value = envEntries.value.filter((_, i) => i !== idx)
}

function collectEnvPatch(): { envSet?: Record<string, string>; envUnset?: string[] } {
  const setMap: Record<string, string> = {}
  for (const row of envEntries.value) {
    const k = row.key.trim()
    if (!k) continue
    setMap[k] = row.value
  }
  const unset = unsetEnvKeys.value.filter((k) => !(k in setMap))
  return {
    ...(Object.keys(setMap).length > 0 ? { envSet: setMap } : {}),
    ...(unset.length > 0 ? { envUnset: unset } : {}),
  }
}

const canSubmit = computed(() => !props.saving && !editingRelay.value && !validation.value &&
  (isSandbox.value || !!command.value.trim()))

function handleSave() {
  if (!canSubmit.value) return
  if (newArgInput.value.trim()) addArgFromInput()
  const { envSet, envUnset } = collectEnvPatch()
  emit('save', {
    id: agentID.value,
    name: name.value.trim() || proposedName.value,
    backend: backendOverride.value.trim() || backend.value,
    ...(showRelay.value ? { relayId: relayId.value } : {}),
    ...(isSandbox.value
      ? { sandboxId: sandboxId.value, command: props.agent?.command || '', args: [] }
      : { command: command.value.trim(), args: [...args.value], envSet, envUnset }),
    icon: icon.value.trim(),
    specialty: specialty.value.trim(),
    defaultModel: defaultModel.value.trim(),
    defaultEffort: defaultEffort.value.trim(),
    models: props.agent?.models,
    systemPrompt: systemPrompt.value,
    adminOnly: restricted.value || adminOnly.value,
    enabled: enabled.value,
  })
}

async function runConnectionTest() {
  if (!command.value.trim() || testing.value) return
  if (newArgInput.value.trim()) addArgFromInput()
  testing.value = true
  testError.value = ''
  testResult.value = null
  try {
    const { envSet, envUnset } = collectEnvPatch()
    const res = await dispatchCommand<{ result?: AgentTestResult }>('admin.agent.test', {
      id: agentID.value,
      name: name.value.trim(),
      backend: backendOverride.value.trim() || backend.value,
      command: command.value.trim(),
      args: [...args.value],
      envSet,
      envUnset,
    })
    testResult.value = res?.result || null
  } catch (err: unknown) {
    testError.value = extractErrorMessage(err, tr('测试连接失败'))
  } finally {
    testing.value = false
  }
}
</script>

<template>
  <div class="set-drawer wide">
    <div class="set-drawer-head">
      <div class="drawer-title-wrap">
        <span class="drawer-icon-preview">
          <AgentIcon :backend="backend || id" :name="name || id" :icon="icon" :size="18" />
        </span>
        <h3 class="set-drawer-title">
          {{ isEditing ? tr('编辑 ACP 代理') : tr('新建 ACP 代理') }}
        </h3>
      </div>
      <button type="button" class="icon-btn set-close-btn" @click="emit('close')">
        <X :size="15" />
      </button>
    </div>

    <div class="set-drawer-body">
      <div class="set-field-grid2">
        <label v-if="!isEditing" class="set-field-group">
          <span class="set-field-label">{{ tr('代理类型') }}</span>
          <select name="provider" class="field" :value="backend" :disabled="editingRelay" @change="applyTemplate(($event.target as HTMLSelectElement).value)">
            <option v-for="tpl in templates" :key="tpl.id" :value="tpl.id">{{ tpl.name }}</option>
            <option v-if="!templates.length" value="custom-acp">{{ tr('自定义 ACP') }}</option>
          </select>
        </label>
        <label class="set-field-group" :class="{ 'full-field': isEditing && !isSandbox }">
          <span class="set-field-label">{{ tr('显示名称') }}</span>
          <input v-model="name" name="name" class="field" :placeholder="proposedName" />
        </label>
        <label v-if="isEditing ? isSandbox : sandboxes.length" class="set-field-group" :class="{ 'full-field': !isEditing }">
          <span class="set-field-label">{{ tr('运行位置') }}</span>
          <select name="sandbox" class="field" :value="sandboxId" :disabled="isEditing || editingRelay" @change="selectSandbox(($event.target as HTMLSelectElement).value)">
            <option value="">{{ tr('本机') }}</option>
            <option v-for="p in isEditing ? profiles : sandboxes" :key="p.id" :value="p.id">
              {{ sandboxLabel(p) }}
            </option>
          </select>
        </label>
      </div>

      <AgentRelaySelect v-if="showRelay && provider" v-model="relayId" v-model:editing="editingRelay"
        :provider="provider" :sandbox="isSandbox" :relays="relays || []" @relays="emit('relays', $event)" />
      <span v-if="validation" class="agent-hint" role="alert">{{ validation }}</span>
      <span v-else-if="restricted" class="agent-hint">
        {{ tr('仅管理员可见') }} · {{ isSandbox
          ? relayId ? tr('沙箱只接收临时令牌') : tr('凭据独立，创建后可配置')
          : provider === 'codex' ? tr('使用独立账号目录') : tr('本机代理将使用中转密钥') }}
      </span>

      <details class="agent-advanced" :open="custom && !isSandbox">
        <summary>{{ tr('高级设置') }}</summary>
        <div class="advanced-fields">
          <div class="set-field-grid2">
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('代理 ID') }}</span>
              <input v-model="id" name="id" class="field mono" :disabled="isEditing" :placeholder="proposedID" />
            </label>
            <label v-if="custom && !isSandbox" class="set-field-group">
              <span class="set-field-label">{{ tr('协议后端') }}</span>
              <input v-model="backendOverride" :placeholder="backend" class="field mono" />
            </label>
          </div>
          <div class="set-field-group">
            <span class="set-field-label">{{ tr('图标标识') }}</span>
            <div class="icon-picker-row">
              <button
                v-for="ic in AGENT_ICON_CHOICES"
                :key="ic"
                type="button"
                class="icon-pick-btn"
                :class="{ active: icon === ic }"
                :title="ic"
                @click="icon = icon === ic ? '' : ic"
              >
                <AgentIcon :backend="ic" :icon="ic" :size="15" />
              </button>
            </div>
          </div>
          <template v-if="!isSandbox">
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('ACP 可执行命令路径') }}</span>
              <input
                v-model="command"
                class="field mono"
                :placeholder="tr('如 /usr/local/bin/claude-code-acp 或 kimi')"
              />
            </label>

            <!-- Launch Args Editor -->
            <div class="set-field-group">
              <span class="set-field-label">{{ tr('启动参数 (Args)') }}</span>
              <div v-if="args.length > 0" class="arg-chip-list">
                <span v-for="(arg, idx) in args" :key="`${idx}-${arg}`" class="arg-chip mono">
                  <span>{{ arg }}</span>
                  <button type="button" class="arg-chip-del" :aria-label="tr('移除参数')" @click="removeArg(idx)">
                    <X :size="11" />
                  </button>
                </span>
              </div>
              <div class="arg-add-row">
                <input
                  v-model="newArgInput"
                  class="field mono"
                  :placeholder="tr('输入参数后回车添加，如 acp 或 -y pkg@latest')"
                  @keydown.enter.prevent="addArgFromInput"
                />
                <button type="button" class="btn btn-ghost btn-sm" :disabled="!newArgInput.trim()" @click="addArgFromInput">
                  <Plus :size="13" />
                  <span>{{ tr('添加') }}</span>
                </button>
              </div>
            </div>

            <!-- Write-only Env Editor -->
            <div class="set-field-group">
              <div class="env-head-row">
                <span class="set-field-label">{{ tr('环境变量 (Env · 只写不读)') }}</span>
                <button type="button" class="btn btn-ghost btn-sm" @click="addEnvRow()">
                  <Plus :size="12.5" />
                  <span>{{ tr('新增变量') }}</span>
                </button>
              </div>

              <div v-if="existingEnvKeys.length > 0" class="env-existing-list">
                <div
                  v-for="k in existingEnvKeys"
                  :key="k"
                  class="env-existing-chip mono"
                  :class="{ removing: unsetEnvKeys.includes(k) }"
                >
                  <KeyRound :size="11" />
                  <span>{{ k }}</span>
                  <button
                    type="button"
                    class="env-chip-act"
                    :title="tr('覆盖该变量值')"
                    @click="addEnvRow(k)"
                  >
                    {{ tr('改写') }}
                  </button>
                  <button
                    type="button"
                    class="env-chip-act danger"
                    :title="unsetEnvKeys.includes(k) ? tr('撤销删除') : tr('删除变量')"
                    @click="toggleUnsetEnvKey(k)"
                  >
                    <RotateCcw v-if="unsetEnvKeys.includes(k)" :size="11" />
                    <Trash2 v-else :size="11" />
                  </button>
                </div>
              </div>

              <div v-for="(entry, idx) in envEntries" :key="idx" class="env-edit-row">
                <input
                  v-model="entry.key"
                  class="field mono env-key-input"
                  :placeholder="tr('变量名，如 OPENAI_API_KEY')"
                />
                <div class="env-val-wrap">
                  <input
                    v-model="entry.value"
                    :type="entry.visible ? 'text' : 'password'"
                    class="field mono env-val-input"
                    autocomplete="off"
                    :placeholder="tr('变量值')"
                  />
                  <button
                    type="button"
                    class="icon-btn env-eye-btn"
                    :title="entry.visible ? tr('隐藏值') : tr('显示值')"
                    @click="entry.visible = !entry.visible"
                  >
                    <EyeOff v-if="entry.visible" :size="13" />
                    <Eye v-else :size="13" />
                  </button>
                </div>
                <button type="button" class="icon-btn" :title="tr('移除行')" @click="removeEnvRow(idx)">
                  <Trash2 :size="13" />
                </button>
              </div>
            </div>

          </template>
          <div class="set-field-grid2">
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('默认模型') }}</span>
              <input v-model="defaultModel" class="field mono" :placeholder="tr('可选，留空由代理决定')" />
            </label>
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('默认思考强度') }}</span>
              <input
                v-model="defaultEffort"
                class="field mono"
                list="agent-effort-presets"
                :placeholder="tr('如 medium / high / on')"
              />
              <datalist id="agent-effort-presets">
                <option v-for="e in effortPresets" :key="e" :value="e" />
              </datalist>
            </label>
          </div>

          <label class="set-field-group">
            <span class="set-field-label">{{ tr('定位与专长 (用于选代理与协作点名分工)') }}</span>
            <input
              v-model="specialty"
              class="field"
              :placeholder="tr('如 负责后端 Go 架构重构与性能剖析')"
            />
          </label>

          <label class="set-field-group">
            <span class="set-field-label">{{ tr('专属系统提示词 (System Prompt)') }}</span>
            <textarea
              v-model="systemPrompt"
              rows="4"
              class="field mono agent-prompt-textarea"
              :placeholder="tr('可选：为该代理注入固定人设、回答风格或工程规范')"
            />
          </label>

          <div v-if="!restricted" class="set-switch-row">
            <div class="set-switch-meta">
              <span class="set-switch-title">{{ tr('仅管理员可见') }}</span>
              <span class="set-switch-sub">{{ tr('开启后普通成员无法选择该代理') }}</span>
            </div>
            <GlassSwitch v-model="adminOnly" :label="tr('仅管理员可见')" />
          </div>

          <div class="set-switch-row">
            <div class="set-switch-meta">
              <span class="set-switch-title">{{ tr('启用该代理') }}</span>
              <span class="set-switch-sub">{{ tr('关闭后将从新建对话列表隐藏，但管理员仍可预登录和测试') }}</span>
            </div>
            <GlassSwitch v-model="enabled" :label="tr('启用该代理')" />
          </div>

        </div>
      </details>

      <!-- Inline Live Connectivity Test Result -->
      <div v-if="testError" class="test-card danger">
        <div class="test-card-head">
          <AlertTriangle :size="14" />
          <span>{{ testError }}</span>
        </div>
      </div>

      <div v-else-if="testResult" class="test-card" :class="testResult.ok ? 'ok' : (testResult.authRequired ? 'warn' : 'danger')">
        <div class="test-card-head">
          <CheckCircle2 v-if="testResult.ok" :size="14.5" />
          <AlertTriangle v-else :size="14.5" />
          <span class="test-status-title">
            {{
              testResult.ok
                ? tr('连接成功')
                : testResult.authRequired
                  ? tr('已连通 · 需登录授权')
                  : tr('连接失败')
            }}
          </span>
          <span class="set-tag mono">{{ testResult.latencyMs }}ms</span>
          <span v-if="testResult.protocolVersion" class="set-tag mono">ACP v{{ testResult.protocolVersion }}</span>
          <span v-if="testResult.supportsLoadSession" class="set-tag">loadSession</span>
          <span v-if="testResult.supportsMcpHttp" class="set-tag">MCP HTTP</span>
          <span v-if="testResult.supportsMcpSse" class="set-tag">MCP SSE</span>
        </div>

        <p v-if="testResult.error" class="test-err-msg">{{ testResult.error }}</p>
        <div v-if="testResult.resolvedCommand" class="test-meta mono">
          {{ tr('解析路径') }}: {{ testResult.resolvedCommand }}
        </div>

        <div v-if="testResult.models?.length" class="test-models-block">
          <div class="test-sub-label">{{ tr('探测到的模型 ({0}) · 点击设为默认模型', [testResult.models.length]) }}</div>
          <div class="test-model-chips">
            <button
              v-for="m in testResult.models"
              :key="m.value"
              type="button"
              class="test-model-chip mono"
              :class="{ active: defaultModel === m.value }"
              @click="defaultModel = m.value"
            >
              {{ m.name || m.value }}
            </button>
          </div>
        </div>

        <details v-if="testResult.stderr" class="test-stderr-box">
          <summary>{{ tr('查看子进程 stderr 输出') }}</summary>
          <pre class="mono">{{ testResult.stderr }}</pre>
        </details>
      </div>
    </div>

    <div class="set-drawer-foot drawer-foot-split">
      <button
        v-if="!restricted && !editingRelay && !agent?.relayId"
        type="button"
        class="btn btn-ghost"
        :disabled="testing || !command.trim()"
        @click="runConnectionTest"
      >
        <Loader2 v-if="testing" :size="13.5" class="set-spin" />
        <Play v-else :size="13.5" />
        <span>{{ testing ? tr('测试中…') : tr('测试连接') }}</span>
      </button>

      <div class="drawer-foot-right">
        <button type="button" class="btn btn-ghost" @click="emit('close')">{{ tr('取消') }}</button>
        <button
          type="button"
          class="btn btn-primary"
          :disabled="!canSubmit"
          @click="handleSave"
        >
          {{ saving ? tr('保存中') : isEditing ? tr('保存代理') : tr('创建代理') }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.set-drawer.wide { background-color: var(--bg-secondary); }
@media (min-width: 540px) and (max-height: 520px) {
  .set-drawer .set-field-grid2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .set-drawer-body { gap: 8px; padding-block: 10px; }
  .set-drawer-head, .set-drawer-foot { padding-block: 8px; }
}
.drawer-title-wrap {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
}

.drawer-icon-preview {
  width: 28px;
  height: 28px;
  border-radius: 9px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}

.agent-hint, .agent-advanced summary {
  font-size: 12px;
  line-height: 1.6;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.agent-hint[role='alert'] { color: var(--danger); }
.agent-advanced { border-top: 1px solid var(--mon-grid-line); }
.agent-advanced summary { padding: 12px 0; cursor: pointer; font-weight: 600; }
.advanced-fields { display: flex; flex-direction: column; gap: 14px; }
.full-field { grid-column: 1 / -1; }
.set-field-group, select.field { min-width: 0; }

.icon-picker-row {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.icon-pick-btn {
  width: 28px;
  height: 28px;
  border-radius: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  transition: border-color 120ms var(--ease-out), background 120ms var(--ease-out);
}

.icon-pick-btn.active {
  border-color: color-mix(in srgb, var(--accent-color) 55%, transparent);
  background: color-mix(in srgb, var(--accent-color) 14%, var(--mon-subcard-bg));
}

.arg-chip-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.arg-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 8px;
  border-radius: 8px;
  font-size: 11.5px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.arg-chip-del {
  display: inline-flex;
  align-items: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.arg-chip-del:hover {
  color: var(--danger);
}

.arg-add-row {
  display: flex;
  gap: 8px;
  align-items: center;
}

.arg-add-row .field {
  flex: 1;
}

.env-head-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.env-existing-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.env-existing-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 8px;
  border-radius: 9px;
  font-size: 11.5px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.env-existing-chip.removing {
  opacity: 0.52;
  text-decoration: line-through;
  border-color: color-mix(in srgb, var(--danger) 36%, transparent);
}

.env-chip-act {
  font-family: inherit;
  font-size: 10.5px;
  color: var(--accent-color);
  display: inline-flex;
  align-items: center;
}

.env-chip-act.danger {
  color: var(--danger);
}

.env-edit-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.env-key-input {
  width: 40%;
}

.env-val-wrap {
  position: relative;
  flex: 1;
  display: flex;
  align-items: center;
}

.env-val-input {
  width: 100%;
  padding-right: 32px;
}

.env-eye-btn {
  position: absolute;
  right: 3px;
  width: 26px;
  height: 26px;
}

.agent-prompt-textarea {
  min-height: 92px;
  line-height: 1.55;
  font-size: 12px;
  resize: vertical;
}

.test-card {
  border-radius: 12px;
  padding: 11px 13px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  display: flex;
  flex-direction: column;
  gap: 8px;
  font-size: 12px;
}

.test-card.ok {
  border-color: color-mix(in srgb, var(--success) 38%, transparent);
  background: color-mix(in srgb, var(--success) 7%, var(--mon-subcard-bg));
}

.test-card.warn {
  border-color: color-mix(in srgb, var(--warn) 40%, transparent);
  background: color-mix(in srgb, var(--warn) 7%, var(--mon-subcard-bg));
}

.test-card.danger {
  border-color: color-mix(in srgb, var(--danger) 38%, transparent);
  background: color-mix(in srgb, var(--danger) 7%, var(--mon-subcard-bg));
}

.test-card-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-weight: 600;
}

.test-card.ok .test-card-head { color: var(--success); }
.test-card.warn .test-card-head { color: var(--warn); }
.test-card.danger .test-card-head { color: var(--danger); }

.test-err-msg {
  margin: 0;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  word-break: break-word;
}

.test-meta {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  word-break: break-all;
}

.test-sub-label {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  margin-bottom: 5px;
}

.test-model-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  max-height: 110px;
  overflow-y: auto;
}

.test-model-chip {
  font-size: 11px;
  padding: 3px 8px;
  border-radius: 7px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.test-model-chip.active {
  border-color: color-mix(in srgb, var(--accent-color) 50%, transparent);
  color: var(--accent-color);
}

.test-stderr-box summary {
  cursor: pointer;
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.test-stderr-box pre {
  margin: 6px 0 0;
  padding: 8px;
  border-radius: 8px;
  background: var(--mon-card-bg);
  max-height: 140px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 11px;
}

.drawer-foot-split {
  justify-content: space-between;
}

.drawer-foot-right {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
