<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowLeft, Check, ExternalLink, Link2, LogIn, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { apiGet, apiPost, dispatchCommand } from '@/kernel/protocol'

const props = defineProps<{ agentId: string; name: string; isAdmin?: boolean }>()
const emit = defineEmits<{ close: []; changed: [] }>()

type Interaction = {
  id: string
  type: 'browser' | 'deviceCode' | 'credentials' | 'terminal'
  url?: string
  userCode?: string
  fields?: { name: string; label: string }[]
  output?: string
}
type Flow = {
  flowId: string
  phase: string
  message?: string
  interaction?: Interaction
}
type RelayActiveInfo = {
  profileId?: string
  provider?: string
  name?: string
  baseUrl: string
  hasKey: boolean
}
type RelayProfile = {
  id: string
  name: string
  baseUrl: string
  keyMask: string
  hasKey: boolean
  provider?: string
}
type Status = {
  state: string
  methods: { id: string; name: string; kind?: string }[] | null
  canLogout: boolean
  hint?: string
  flow?: Flow
  supportsRelay?: boolean
  activeRelay?: RelayActiveInfo | null
  relayProfiles?: RelayProfile[]
}

const base = computed(() => `/api/agent-auth/${encodeURIComponent(props.agentId)}`)
const status = ref<Status>()
const flow = ref<Flow>()
const busy = ref(false)
const error = ref('')
const notice = ref('')
const values = ref<Record<string, string>>({})
const terminalInput = ref('')
const confirmLogout = ref(false)
const showRelogin = ref(false)
const connMode = ref<'official' | 'relay'>('official')
const modePinned = ref(false)

// Relay form state
const showRelayForm = ref(false)
const editingRelayId = ref('')
const relayName = ref('')
const relayBaseUrl = ref('')
const relayApiKey = ref('')
const confirmDeleteRelayId = ref('')

const interaction = computed(() => flow.value?.interaction)
const isRunning = computed(() => running(flow.value))
const isAuthenticated = computed(
  () => status.value?.state === 'connected' || status.value?.state === 'configured',
)
const isNoAuthRequired = computed(() => status.value?.state === 'noAuthRequired')
const relayProfiles = computed(() => status.value?.relayProfiles || [])
const activeRelay = computed(() => status.value?.activeRelay || null)

function methodGuide(kind?: string) {
  switch (kind) {
    case 'deviceCode': return tr("用 ChatGPT 账号登录，在授权页输入一次性代码。")
    case 'credentials': return tr("准备好服务商提供的密钥等凭据，下一步填写。")
    case 'terminal': return tr("在这里跟随命令行提示操作，无需另开终端。")
    default: return tr("启动代理并按提示完成授权。")
  }
}

const labels = computed<Record<string, string>>(() => ({
  connected: tr("已连接"),
  configured: tr("密钥已配置"),
  signedOut: tr("未登录"),
  noAuthRequired: tr("无需登录"),
  unknown: tr("状态待确认"),
  needsReauth: tr("需要重新登录"),
}))
let timer: ReturnType<typeof setTimeout> | undefined
let deleteRelayTimer: ReturnType<typeof setTimeout> | undefined
let disposed = false

function running(next?: Flow) {
  return next && ['starting', 'waiting', 'verifying'].includes(next.phase)
}

function normalizeUrlForMatch(raw?: string) {
  return (raw || '').trim().replace(/\/+$/, '').toLowerCase()
}

function isProfileActive(profile: RelayProfile): boolean {
  const cur = activeRelay.value
  if (!cur) return false
  if (cur.profileId && cur.profileId === profile.id) return true
  return normalizeUrlForMatch(cur.baseUrl) === normalizeUrlForMatch(profile.baseUrl)
}

function updateFlow(next?: Flow) {
  if (next?.interaction?.id !== flow.value?.interaction?.id) {
    values.value = {}
    terminalInput.value = ''
  }
  flow.value = next
  clearTimeout(timer)
  if (running(next) && !disposed) schedulePoll()
}

function schedulePoll() {
  timer = setTimeout(() => void poll(), 1000)
}

function flowPath() {
  return `${base.value}/flows/${encodeURIComponent(flow.value?.flowId || '')}`
}

function fail(reason: unknown) {
  error.value = reason instanceof Error ? reason.message : tr("无法连接到登录服务")
}

function applyStatus(next: Status) {
  status.value = next
  showRelogin.value = false
  if (!modePinned.value) {
    connMode.value = next.activeRelay ? 'relay' : 'official'
  }
  if (!next.supportsRelay) {
    connMode.value = 'official'
  }
  if (next.supportsRelay && (!next.relayProfiles || next.relayProfiles.length === 0) && !showRelayForm.value) {
    showRelayForm.value = !props.isAdmin
  }
  updateFlow(next.flow)
}

async function refresh() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const next = await apiGet<Status>(base.value)
    if (disposed) return
    applyStatus(next)
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function poll() {
  if (!isRunning.value || disposed) return
  if (busy.value) {
    schedulePoll()
    return
  }
  try {
    const next = await apiGet<Flow>(flowPath())
    if (disposed) return
    updateFlow(next)
    if (!running(next)) {
      await refresh()
      if (next.phase === 'succeeded') emit('changed')
    }
  } catch (reason) {
    if (!disposed) {
      fail(reason)
      if (isRunning.value) schedulePoll()
    }
  }
}

async function action(endpoint: string, body: unknown = {}) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const next = await apiPost<Flow>(`${base.value}/${endpoint}`, body)
    if (!disposed) updateFlow(next)
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function respond(body: Record<string, unknown>) {
  if (!interaction.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await apiPost(`${flowPath()}/respond`, { interactionId: interaction.value.id, ...body })
    values.value = {}
    terminalInput.value = ''
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function cancel() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await apiPost(`${flowPath()}/cancel`, {})
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function copyCode() {
  try {
    await navigator.clipboard.writeText(interaction.value?.userCode || '')
  } catch {
    error.value = tr("请手动复制页面显示的代码")
  }
}

function selectMode(next: 'official' | 'relay') {
  modePinned.value = true
  connMode.value = next
  confirmLogout.value = false
  error.value = ''
  notice.value = ''
}

function openNewRelayForm() {
  editingRelayId.value = ''
  relayName.value = ''
  relayBaseUrl.value = ''
  relayApiKey.value = ''
  showRelayForm.value = true
  error.value = ''
  notice.value = ''
}

function openEditRelayForm(profile: RelayProfile) {
  editingRelayId.value = profile.id
  relayName.value = profile.name
  relayBaseUrl.value = profile.baseUrl
  relayApiKey.value = ''
  showRelayForm.value = true
  error.value = ''
  notice.value = ''
}

function closeRelayForm() {
  showRelayForm.value = false
  editingRelayId.value = ''
  relayName.value = ''
  relayBaseUrl.value = ''
  relayApiKey.value = ''
}

async function switchToRelayProfile(profile: RelayProfile) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const next = await apiPost<Status>(`${base.value}/relay`, { profileId: profile.id })
    if (disposed) return
    modePinned.value = true
    connMode.value = 'relay'
    applyStatus(next)
    notice.value = tr("已切换至中转站 {0}", [profile.name])
    emit('changed')
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function submitRelayConnect() {
  if (busy.value) return
  const baseUrl = relayBaseUrl.value.trim()
  const apiKey = relayApiKey.value.trim()
  if (!baseUrl) {
    error.value = tr("请填写中转站地址")
    return
  }
  if (!apiKey && !editingRelayId.value) {
    error.value = tr("请填写中转站 API 密钥")
    return
  }
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const next = await apiPost<Status>(`${base.value}/relay`, {
      profileId: editingRelayId.value,
      name: relayName.value.trim(),
      baseUrl,
      apiKey,
      saveProfile: Boolean(props.isAdmin),
    })
    if (disposed) return
    modePinned.value = true
    connMode.value = 'relay'
    applyStatus(next)
    closeRelayForm()
    notice.value = tr("已连接中转站")
    emit('changed')
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function saveRelayPresetOnly() {
  if (busy.value || !props.isAdmin) return
  const baseUrl = relayBaseUrl.value.trim()
  const apiKey = relayApiKey.value.trim()
  if (!baseUrl) {
    error.value = tr("请填写中转站地址")
    return
  }
  if (!apiKey && !editingRelayId.value) {
    error.value = tr("请填写中转站 API 密钥")
    return
  }
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await dispatchCommand<{ relays?: RelayProfile[] }>('admin.relay.upsert', {
      id: editingRelayId.value,
      name: relayName.value.trim(),
      baseUrl,
      apiKey,
      provider: 'codex',
    })
    if (disposed) return
    if (status.value && Array.isArray(res?.relays)) {
      status.value = { ...status.value, relayProfiles: res.relays }
    }
    closeRelayForm()
    notice.value = tr("已保存中转站预设")
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

async function deleteRelayPreset(id: string) {
  if (busy.value || !props.isAdmin) return
  if (confirmDeleteRelayId.value !== id) {
    confirmDeleteRelayId.value = id
    clearTimeout(deleteRelayTimer)
    deleteRelayTimer = setTimeout(() => {
      confirmDeleteRelayId.value = ''
    }, 3200)
    return
  }
  confirmDeleteRelayId.value = ''
  clearTimeout(deleteRelayTimer)
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await dispatchCommand<{ relays?: RelayProfile[] }>('admin.relay.delete', { id })
    if (disposed) return
    if (status.value && Array.isArray(res?.relays)) {
      status.value = { ...status.value, relayProfiles: res.relays }
    }
    if (editingRelayId.value === id) closeRelayForm()
    notice.value = tr("已删除中转站预设")
  } catch (reason) {
    if (!disposed) fail(reason)
  } finally {
    busy.value = false
  }
}

onMounted(() => void refresh())
onBeforeUnmount(() => {
  disposed = true
  clearTimeout(timer)
  clearTimeout(deleteRelayTimer)
  values.value = {}
  terminalInput.value = ''
})
</script>

<template>
  <section class="set-stack agent-login" :aria-label="tr('{0} 登录', [name])">
    <div class="auth-toolbar">
      <button type="button" class="auth-button" @click="emit('close')"><ArrowLeft :size="15" />{{ tr("返回代理") }}</button>
      <button type="button" class="auth-button" :disabled="busy" @click="refresh"><RefreshCw :size="15" />{{ tr("刷新状态") }}</button>
    </div>

    <div class="set-group auth-body">
      <div class="auth-heading">
        <span class="set-row-title">{{ name }}</span>
        <span v-if="activeRelay" class="set-tag accent" role="status">
          <Link2 :size="10.5" />
          <span>{{ tr("中转") }} · {{ activeRelay.name }}</span>
        </span>
        <span v-else class="set-tag" role="status">{{ status ? (labels[status.state] || status.state) : tr("正在检查状态") }}</span>
      </div>
      <div v-if="activeRelay" class="auth-active-url mono">{{ activeRelay.baseUrl }}</div>

      <p v-if="error" class="auth-error" role="alert">{{ error }}</p>
      <p v-if="notice" class="auth-notice" role="status">{{ notice }}</p>
      <p v-if="flow?.message" :role="flow.phase === 'failed' ? 'alert' : 'status'">{{ flow.message }}</p>

      <template v-if="isRunning">
        <p v-if="flow?.phase === 'starting'" role="status">{{ tr("正在启动授权") }}</p>
        <p v-if="flow?.phase === 'verifying'" role="status">{{ tr("正在核对账号状态") }}</p>
        <template v-if="interaction?.type === 'deviceCode'">
          <p>{{ tr("复制一次性代码，打开授权页并输入。授权后回到这里，系统会自动检查结果。") }}</p>
          <div class="auth-toolbar">
            <code class="auth-code">{{ interaction.userCode }}</code>
            <button type="button" class="auth-button" @click="copyCode">{{ tr("复制代码") }}</button>
          </div>
        </template>
        <p v-if="interaction?.type === 'browser'">{{ tr("打开授权页，确认账号并授权，然后回到这里查看连接状态。") }}</p>
        <a v-if="interaction?.url" class="auth-button auth-button-primary auth-open" :href="interaction.url"
          target="_blank" rel="noopener noreferrer"
          @click="interaction.type === 'browser' && respond({ action: 'accept' })">
          <ExternalLink :size="15" />{{ tr("打开授权页") }} </a>
        <form v-if="interaction?.type === 'credentials'" class="set-stack auth-full" @submit.prevent="respond({ values })">
          <p>{{ tr("填写服务商提供的凭据，然后点击「连接账号」。") }}</p>
          <label v-for="field in interaction.fields" :key="field.name" class="auth-field">
            <span>{{ field.label }}</span>
            <input v-model="values[field.name]" type="password" autocomplete="off" required maxlength="4096" />
          </label>
          <button type="submit" class="auth-button" :disabled="busy">{{ tr("连接账号") }}</button>
        </form>
        <form v-if="interaction?.type === 'terminal'" class="set-stack auth-full" @submit.prevent="respond({ data: terminalInput || '\n' })">
          <strong>{{ interaction.url ? tr("先打开授权页，再按下方提示继续") : tr("跟随代理提示登录") }}</strong>
          <p>{{ tr("出现菜单时，用 ↑ ↓ 选择，按回车确认。只有提示需要输入时，才在下方填写并提交。") }}</p>
          <pre class="auth-terminal" :aria-label="tr('登录终端输出')">{{ interaction.output || tr("等待代理显示登录提示… 若长时间没有响应，请取消后重试。") }}</pre>
          <div class="auth-toolbar" :aria-label="tr('登录终端按键')">
            <button v-for="key in [{ id: 'up', label: '↑' }, { id: 'down', label: '↓' }, { id: 'tab', label: 'Tab' }, { id: 'enter', label: tr('回车') }]"
              :key="key.id" type="button" class="auth-button" :disabled="busy" @click="respond({ key: key.id })">{{ key.label }}</button>
          </div>
          <label class="auth-field">
            <span>{{ tr("按提示输入内容（输入时隐藏）") }}</span>
            <input v-model="terminalInput" type="password" autocomplete="off" maxlength="4096" />
          </label>
          <button type="submit" class="auth-button" :disabled="busy">{{ tr("提交") }}</button>
        </form>
        <button type="button" class="auth-button" :disabled="busy" @click="cancel">{{ tr("取消") }}</button>
      </template>

      <template v-else>
        <!-- Connection mode tabs for agents supporting upstream relay switching -->
        <div v-if="status?.supportsRelay" class="auth-mode-seg" role="tablist" :aria-label="tr('连接方式')">
          <button
            type="button"
            role="tab"
            class="auth-mode-tab"
            :class="{ active: connMode === 'official' }"
            :aria-selected="connMode === 'official'"
            @click="selectMode('official')"
          >
            <LogIn :size="13.5" />
            <span>{{ tr("官方登录") }}</span>
          </button>
          <button
            type="button"
            role="tab"
            class="auth-mode-tab"
            :class="{ active: connMode === 'relay' }"
            :aria-selected="connMode === 'relay'"
            @click="selectMode('relay')"
          >
            <Link2 :size="13.5" />
            <span>{{ tr("中转站连接") }}</span>
          </button>
        </div>

        <!-- Tab: Relay Switcher & Presets -->
        <template v-if="status?.supportsRelay && connMode === 'relay'">
          <div v-if="isAdmin" class="relay-section">
            <div class="relay-sec-head">
              <span class="set-sec-title">{{ tr("已保存的中转站") }}</span>
              <button
                v-if="!showRelayForm"
                type="button"
                class="auth-button auth-button-sm"
                :disabled="busy"
                @click="openNewRelayForm"
              >
                <Plus :size="13.5" />
                <span>{{ tr("添加中转站") }}</span>
              </button>
            </div>

            <div v-if="relayProfiles.length > 0" class="relay-list">
              <div
                v-for="p in relayProfiles"
                :key="p.id"
                class="relay-item"
                :class="{ active: isProfileActive(p) }"
              >
                <div class="relay-item-info">
                  <div class="relay-item-title">
                    <span class="set-row-title">{{ p.name }}</span>
                    <span v-if="isProfileActive(p)" class="set-tag accent">
                      <Check :size="10.5" />
                      <span>{{ tr("当前使用") }}</span>
                    </span>
                  </div>
                  <div class="set-row-sub mono">
                    <span>{{ p.baseUrl }}</span>
                    <span v-if="p.keyMask"> · {{ p.keyMask }}</span>
                  </div>
                </div>
                <div class="relay-item-ops">
                  <button
                    v-if="!isProfileActive(p)"
                    type="button"
                    class="auth-button auth-button-sm"
                    :disabled="busy"
                    @click="switchToRelayProfile(p)"
                  >
                    {{ tr("切换使用") }}
                  </button>
                  <button
                    type="button"
                    class="icon-btn"
                    :title="tr('编辑中转站')"
                    :aria-label="tr('编辑中转站 {0}', [p.name])"
                    :disabled="busy"
                    @click="openEditRelayForm(p)"
                  >
                    <Pencil :size="13" />
                  </button>
                  <button
                    type="button"
                    class="set-del-btn"
                    :class="{ confirming: confirmDeleteRelayId === p.id }"
                    :title="confirmDeleteRelayId === p.id ? tr('再次点击确认删除') : tr('删除中转站')"
                    :aria-label="tr('删除中转站 {0}', [p.name])"
                    :disabled="busy"
                    @click="deleteRelayPreset(p.id)"
                  >
                    <Trash2 :size="12.5" />
                    <span v-if="confirmDeleteRelayId === p.id">{{ tr("确认删除") }}</span>
                  </button>
                </div>
              </div>
            </div>
            <p v-else-if="!showRelayForm" class="relay-empty">{{ tr("暂无已保存的中转站，点击上方「添加中转站」即可配置并自由切换。") }}</p>
          </div>

          <form v-if="showRelayForm || !isAdmin" class="relay-form" @submit.prevent="submitRelayConnect">
            <div class="relay-form-title">
              {{ editingRelayId ? tr("编辑中转站") : tr("连接新中转站") }}
            </div>
            <label class="auth-field">
              <span>{{ tr("中转站名称") }}</span>
              <input v-model="relayName" type="text" autocomplete="off" :placeholder="tr('如 AI Hub')" maxlength="64" />
            </label>
            <label class="auth-field">
              <span>{{ tr("中转站地址") }}</span>
              <input v-model="relayBaseUrl" type="url" autocomplete="off" required :placeholder="tr('如 https://relay.example.com')" maxlength="1024" />
            </label>
            <label class="auth-field">
              <span>{{ tr("API 密钥") }}</span>
              <input
                v-model="relayApiKey"
                type="password"
                autocomplete="off"
                :required="!editingRelayId"
                :placeholder="editingRelayId ? tr('留空则保留原密钥') : tr('如 sk-...')"
                maxlength="4096"
              />
            </label>
            <div class="auth-toolbar relay-form-ops">
              <button type="submit" class="auth-button auth-button-primary" :disabled="busy">
                <Link2 :size="14" />
                <span>{{ tr("连接此中转站") }}</span>
              </button>
              <button
                v-if="isAdmin"
                type="button"
                class="auth-button"
                :disabled="busy"
                @click="saveRelayPresetOnly"
              >
                {{ tr("仅保存预设") }}
              </button>
              <button v-if="isAdmin" type="button" class="auth-button" :disabled="busy" @click="closeRelayForm">
                {{ tr("取消") }}
              </button>
            </div>
          </form>

          <div v-if="activeRelay && status?.canLogout" class="relay-disconnect">
            <button v-if="!confirmLogout" type="button" class="auth-button" :disabled="busy" @click="confirmLogout = true">
              {{ tr("断开中转站") }}
            </button>
            <div v-else class="set-stack">
              <p>{{ tr("断开会停止使用此账号的任务并清除当前中转站配置，聊天记录会保留。") }}</p>
              <div class="auth-toolbar">
                <button type="button" class="auth-button" :disabled="busy"
                  @click="confirmLogout = false; action('logout')">{{ tr("确认断开") }}</button>
                <button type="button" class="auth-button" @click="confirmLogout = false">{{ tr("返回") }}</button>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab: Official Login / Non-Relay Auth -->
        <template v-else>
          <p v-if="!status && !error" role="status">{{ tr("正在向代理查询可用的登录方式…") }}</p>
          <template v-else-if="isNoAuthRequired">
            <p v-if="status?.hint">{{ status.hint }}</p>
          </template>
          <template v-else-if="isAuthenticated && !activeRelay">
            <p>{{ tr("已连接，可以返回代理列表并开始对话。") }}</p>
            <div class="auth-toolbar">
              <button v-if="status?.canLogout && !confirmLogout" type="button" class="auth-button" :disabled="busy"
                @click="confirmLogout = true">{{ tr("退出登录") }}</button>
              <button v-if="status?.methods?.length && !confirmLogout" type="button" class="auth-button" :disabled="busy"
                @click="showRelogin = !showRelogin">{{ tr("切换账号") }}</button>
            </div>
            <div v-if="confirmLogout" class="set-stack">
              <p>{{ tr("退出会停止使用此账号的任务，聊天记录会保留。") }}</p>
              <div class="auth-toolbar">
                <button type="button" class="auth-button" :disabled="busy"
                  @click="confirmLogout = false; action('logout')">{{ tr("确认退出") }}</button>
                <button type="button" class="auth-button" @click="confirmLogout = false">{{ tr("返回") }}</button>
              </div>
            </div>
            <template v-if="showRelogin && status?.methods?.length && !confirmLogout">
              <p>{{ tr("重新登录会停止使用此账号的任务，聊天记录会保留。") }}</p>
              <div class="auth-methods">
                <strong>{{ tr("选择登录方式") }}</strong>
                <button v-for="method in status.methods" :key="method.id" type="button"
                  class="auth-button auth-choice" :disabled="busy" @click="action('start', { methodId: method.id })">
                  <LogIn :size="17" />
                  <span><b>{{ method.name }}</b><small>{{ methodGuide(method.kind) }}</small></span>
                  <span aria-hidden="true">→</span>
                </button>
              </div>
            </template>
            <p v-if="status?.hint">{{ status.hint }}</p>
          </template>
          <template v-else>
            <p v-if="activeRelay">{{ tr("切换为官方登录将自动清除当前代理的中转站配置，聊天记录会保留。") }}</p>
            <div v-if="status?.methods?.length" class="auth-methods">
              <strong>{{ tr("选择登录方式") }}</strong>
              <button v-for="method in status?.methods || []" :key="method.id" type="button"
                class="auth-button auth-choice" :disabled="busy" @click="action('start', { methodId: method.id })">
                <LogIn :size="17" />
                <span><b>{{ method.name }}</b><small>{{ methodGuide(method.kind) }}</small></span>
                <span aria-hidden="true">→</span>
              </button>
            </div>
            <p v-if="status?.hint">{{ status.hint }}</p>
          </template>
        </template>
      </template>
    </div>
  </section>
</template>

<style scoped>
.auth-toolbar, .auth-heading, .auth-methods { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.auth-toolbar { justify-content: space-between; }
.auth-body { display: flex; flex-direction: column; align-items: flex-start; gap: 12px; padding: 16px; }
.auth-body p { margin: 0; font-size: 12.5px; color: var(--vibrancy-text-secondary, var(--ink-secondary)); }
.auth-active-url { font-size: 11.5px; color: var(--vibrancy-text-muted, var(--ink-muted)); margin-top: -6px; }
.auth-full { width: 100%; }
.auth-button {
  display: inline-flex; align-items: center; gap: 6px; padding: 7px 11px;
  border: 1px solid var(--mon-card-border, var(--glass-border, currentColor)); border-radius: 9px;
  background: var(--mon-subcard-bg, transparent); color: inherit; font: inherit; font-size: 12.5px;
  cursor: pointer; text-decoration: none;
  transition: background 130ms var(--ease-out), border-color 130ms var(--ease-out);
}
.auth-button:hover:not(:disabled) { background: var(--glass-seg-item-hover); }
.auth-button:disabled { cursor: default; opacity: .55; }
.auth-button-sm { padding: 5px 9px; font-size: 12px; }
.auth-button-primary {
  background: color-mix(in srgb, var(--accent-color) 16%, var(--mon-subcard-bg, transparent));
  border-color: color-mix(in srgb, var(--accent-color) 36%, transparent);
  color: var(--accent-color);
  font-weight: 550;
}
.auth-mode-seg {
  display: inline-flex;
  gap: 4px;
  padding: 3px;
  border-radius: 11px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}
.auth-mode-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 11px;
  border-radius: 8px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out), box-shadow 150ms var(--ease-out);
}
.auth-mode-tab:hover { color: var(--vibrancy-text-primary, var(--ink-primary)); }
.auth-mode-tab.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
}
.relay-section { width: 100%; display: flex; flex-direction: column; gap: 10px; }
.relay-sec-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.relay-list { display: flex; flex-direction: column; gap: 8px; width: 100%; }
.relay-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}
.relay-item.active {
  border-color: color-mix(in srgb, var(--accent-color) 35%, transparent);
  background: color-mix(in srgb, var(--accent-color) 7%, var(--mon-subcard-bg));
}
.relay-item-info { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 2px; }
.relay-item-title { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; }
.relay-item-ops { display: flex; align-items: center; gap: 6px; flex-shrink: 0; }
.relay-empty { font-size: 12px; color: var(--vibrancy-text-muted, var(--ink-muted)); }
.relay-form {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 14px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}
.relay-form-title { font-size: 12.5px; font-weight: 600; color: var(--vibrancy-text-primary, var(--ink-primary)); }
.relay-form-ops { justify-content: flex-start; margin-top: 2px; }
.relay-disconnect { width: 100%; padding-top: 6px; border-top: 1px solid var(--mon-grid-line); }
.auth-code { font-size: 1.2rem; letter-spacing: .08em; }
.auth-error { color: var(--ink-danger, #bc3434) !important; }
.auth-notice { color: var(--accent-color) !important; }
.auth-field { display: grid; gap: 5px; width: 100%; font-size: 12px; color: var(--vibrancy-text-secondary, var(--ink-secondary)); }
.auth-field input {
  width: 100%;
  background: var(--mon-card-bg, transparent); color: var(--vibrancy-text-primary, inherit); font: inherit;
  border-radius: 8px; border: 1px solid var(--mon-card-border, var(--glass-border, currentColor)); padding: 8px 10px;
}
.auth-methods { display: grid; width: 100%; grid-template-columns: minmax(0, 1fr); font-size: 13px; }
.auth-choice { text-align: start; padding: 13px; gap: 12px; overflow-wrap: anywhere; }
.auth-choice svg, .auth-choice > span:last-child { color: var(--accent-color); flex: none; }
.auth-choice span:first-of-type { flex: 1; min-width: 0; }
.auth-choice small { display: block; margin-top: 4px; font-size: 12px; line-height: 1.5; color: var(--ink-secondary); }
.auth-terminal { padding: 12px; border-radius: 9px; background: var(--mon-subcard-bg); white-space: pre-wrap; overflow-wrap: anywhere; max-height: 220px; overflow: auto; margin: 0; }
</style>
