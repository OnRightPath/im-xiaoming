<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronDown, Globe, KeyRound, Plus, Server, Shield, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { IsolatedProfile, RelayProfile } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'

const props = defineProps<{
  profiles: IsolatedProfile[]
  relays?: RelayProfile[]
  initialId?: string
  busyId?: string
}>()

const emit = defineEmits<{ save: [profile: IsolatedProfile] }>()
const selectedId = ref(props.initialId || '')
const profile = computed(() => selectedId.value ? props.profiles.find(p => p.id === selectedId.value) : props.profiles[0])
const advanced = ref(false)
const extraDomain = ref('')
const error = ref('')

// Suggestions only. Opening the editor never expands an existing allowlist.
const claudeServices = computed<Record<string, string>>(() => ({
  ...Object.fromEntries((props.relays || []).filter(p => p.provider === 'claude').map(p => [p.baseUrl.replace(/^https:\/\//, ''), p.name])),
  'api.anthropic.com': tr('Claude 模型接口'),
  'platform.claude.com': tr('Claude 开发平台'),
  'claude.ai': tr('Claude 网页'),
  'console.anthropic.com': tr('Anthropic 控制台'),
}))
const isClaude = computed(() => profile.value?.command[0]?.split('/').pop() === 'claude-agent-acp')
const aliases = computed(() => choices('ssh'))
const proxies = computed(() => choices('socks'))
const credentials = computed(() => {
  const keys = new Map([['ANTHROPIC_API_KEY', tr('Claude API 密钥')]])
  if (!isClaude.value) {
    keys.set('OPENAI_API_KEY', tr('OpenAI API 密钥'))
    keys.set('GEMINI_API_KEY', tr('Gemini API 密钥'))
  }
  const key = profile.value?.credential || profile.value?.paused?.credential
  if (key && !keys.has(key)) keys.set(key, key)
  return keys
})

function choices(field: 'ssh' | 'socks') {
  const values = props.profiles.map(p => p[field] || p.paused?.[field] || '').filter(Boolean)
  return [...new Set(values)]
}

function makeDraft(p: IsolatedProfile) {
  const hosts = p.hosts?.length ? p.hosts : p.paused?.hosts || []
  return {
    image: p.image,
    command: [...p.command],
    // Empty selects a disabled option. Null selects a new custom value.
    ssh: (p.ssh || '') as string | null,
    credential: (p.credential || '') as string | null,
    socks: (p.socks || p.paused?.socks || (proxies.value.length ? '' : null)) as string | null,
    customSSH: '',
    customCredential: '',
    customProxy: '',
    online: Boolean(p.socks),
    hosts: [...hosts],
    domains: [...new Set([...(isClaude.value ? Object.keys(claudeServices.value) : []), ...hosts])],
  }
}

const draft = ref<ReturnType<typeof makeDraft>>()
const modelGateway = computed(() => {
  const d = draft.value
  return d && ['ANTHROPIC_API_KEY', 'CLAUDE_API_KEY'].includes(d.credential ?? d.customCredential.trim())
})
function reset() {
  draft.value = profile.value ? makeDraft(profile.value) : undefined
  extraDomain.value = ''
  error.value = ''
  advanced.value = false
}
watch(profile, reset, { immediate: true })

function proxyAddress(d: ReturnType<typeof makeDraft>) {
  if (d.socks !== null) return d.socks
  const address = d.customProxy.trim()
  return /^\d+$/.test(address) ? '127.0.0.1:' + address : address
}

function validProxy(address: string) {
  const split = address.lastIndexOf(':')
  const port = address.slice(split + 1)
  if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) return false
  const host = address.slice(0, split)
  try {
    const normalized = new URL('http://' + host).hostname
    return normalized === '[::1]' || (normalized === host && normalized.startsWith('127.'))
  } catch {
    return false
  }
}

const changes = computed(() => {
  const d = draft.value
  const p = profile.value
  if (!p || !d) return null
  const ssh = d.ssh ?? d.customSSH.trim()
  const credential = d.credential ?? d.customCredential.trim()
  const socks = d.online ? proxyAddress(d) : ''
  const hosts = d.online ? d.hosts : []
  const original = p.hosts || []
  const sameHosts = hosts.length === original.length && original.every(host => hosts.includes(host))
  const sameCommand = d.command.length === p.command.length && p.command.every((arg, i) => arg === d.command[i])
  if (d.image.trim() === p.image && sameCommand && ssh === (p.ssh || '') && credential === (p.credential || '')
    && d.online === Boolean(p.socks) && socks === (p.socks || '') && sameHosts) return null
  return {
    id: p.id, name: p.name, image: d.image.trim(), command: [...d.command], ssh, credential, socks,
    hosts: [...(sameHosts ? original : hosts)],
  }
})

function addDomain() {
  const d = draft.value
  if (!d) return
  const host = extraDomain.value.trim().toLowerCase()
  if (!/^([a-z0-9][a-z0-9-]*\.)+[a-z]{2,}$/.test(host)) {
    error.value = tr('请输入完整域名，例如 api.example.com，不含网址前缀、端口或通配符。')
    return
  }
  if (!d.domains.includes(host)) d.domains.push(host)
  if (!d.hosts.includes(host)) d.hosts.push(host)
  extraDomain.value = ''
  error.value = ''
}

function save() {
  const d = draft.value
  if (!d || !profile.value || props.busyId) return
  if (d.online && extraDomain.value.trim()) {
    advanced.value = true
    error.value = tr('请先添加域名或清空输入框。')
    return
  }
  const next = changes.value
  if (!next) return
  if (d.ssh === null && !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,53}$/.test(next.ssh)) {
    error.value = tr('请输入服务器已配置的 SSH 主机别名。')
  } else if (d.credential === null && !/^[A-Z][A-Z0-9_]{0,62}_(API_KEY|AUTH_TOKEN|ACCESS_TOKEN|TOKEN|SECRET_KEY|PASSWORD)$/.test(next.credential)) {
    error.value = tr('请填写大写的密钥变量名，例如 SERVICE_API_KEY。请勿粘贴密钥。')
  } else if (d.online && (!next.socks || (d.socks === null && !validProxy(next.socks)))) {
    if (profile.value.socks || profile.value.paused?.socks) advanced.value = true
    error.value = tr('请先选择联网代理或填写本机代理端口。')
  } else if (d.online && (!next.hosts.length || next.hosts.length > 64)) {
    error.value = tr('请选择 1 到 64 个服务，或关闭联网。')
  } else if (d.online && modelGateway.value && !next.hosts.includes('api.anthropic.com') &&
    !props.relays?.some(p => p.provider === 'claude' && next.hosts.includes(p.baseUrl.replace(/^https:\/\//, '')))) {
    error.value = tr('请勾选 Claude 模型接口或中转站。')
  } else if (!next.image || !next.command[0]?.trim()) {
    advanced.value = true
    error.value = tr('请在高级设置中填写镜像和启动程序。')
  } else {
    error.value = ''
    emit('save', next)
  }
}
</script>

<template>
  <form
    v-if="profile && draft"
    class="isolated-editor set-stack"
    @submit.prevent="save"
    @input="error = ''"
    @change="error = ''"
  >
    <div class="isolated-head">
      <Shield :size="17" />
      <select
        v-if="profiles.length > 1" class="field" name="profile"
        :value="profile.id" :disabled="!!busyId" :aria-label="tr('隔离代理列表')"
        @change="selectedId = ($event.target as HTMLSelectElement).value"
      >
        <option v-for="p in profiles" :key="p.id" :value="p.id">{{ p.name }} · {{ p.id }}</option>
      </select>
      <template v-else>
        <strong>{{ profile.name }}</strong>
        <span class="hint mono">{{ profile.id }}</span>
      </template>
    </div>

    <fieldset :disabled="!!busyId" class="set-group">
      <div class="set-row">
        <div class="set-row-body">
          <label class="set-row-title" for="isolated-location"><Server :size="15" />{{ tr('运行位置') }}</label>
          <span v-if="profile.kvm" class="hint">KVM · {{ profile.kvm.memoryMiB }} MiB · {{ tr('运行位置、镜像和命令由部署清单管理') }}</span>
          <span v-else-if="draft.ssh !== ''" class="hint">{{ tr('远程主机会收到获准文件和消息。') }}</span>
        </div>
        <div class="choice">
          <select id="isolated-location" v-model="draft.ssh" class="field" name="ssh" :disabled="!!profile.kvm">
            <option value="">{{ tr('本机容器') }}</option>
            <option v-for="alias in aliases" :key="alias" :value="alias">{{ tr('远程 · {0}', [alias]) }}</option>
            <option :value="null">{{ tr('其他远程主机…') }}</option>
          </select>
          <input
            v-if="draft.ssh === null" v-model="draft.customSSH" class="field mono" name="custom-ssh"
            :aria-label="tr('SSH 主机别名')" :placeholder="tr('SSH 主机别名')" autocomplete="off" spellcheck="false"
          />
        </div>
      </div>
      <div class="set-row">
        <div class="set-row-body">
          <label class="set-row-title" for="isolated-key"><KeyRound :size="15" />{{ tr('独立密钥') }}</label>
          <span v-if="modelGateway" class="hint">{{ tr('密钥由宿主保管。容器只能通过临时令牌调用 Claude 模型接口。') }}</span>
          <span v-else class="hint">{{ draft.credential === '' ? tr('不向容器提供密钥。') : tr('该密钥将进入容器，项目脚本可能读取它。') }}</span>
        </div>
        <div class="choice">
          <select id="isolated-key" v-model="draft.credential" class="field" name="credential">
            <option value="">{{ tr('不使用密钥') }}</option>
            <option v-for="[key, label] in credentials" :key="key" :value="key">{{ label }}</option>
            <option :value="null">{{ tr('自定义变量名…') }}</option>
          </select>
          <input
            v-if="draft.credential === null" v-model="draft.customCredential" class="field mono" name="custom-credential"
            :aria-label="tr('只填变量名，不填密钥')" :placeholder="tr('只填变量名，不填密钥')" autocomplete="off" spellcheck="false"
          />
        </div>
      </div>
      <div class="set-row">
        <div class="set-row-body">
          <span class="set-row-title"><Globe :size="15" />{{ tr('允许联网') }}</span>
          <span class="hint">{{ draft.online ? tr('仅访问勾选的服务，代理断开即断网。') : tr('禁止访问外网，云端模型将不可用。') }}</span>
        </div>
        <GlassSwitch v-model="draft.online" :disabled="!!busyId" :label="tr('允许联网')" @update:model-value="error = ''" />
      </div>
      <div v-if="draft.online" class="services">
        <span v-if="modelGateway && draft.hosts.some(h => h !== 'api.anthropic.com')" class="hint">{{ tr('每个 Claude 代理只能访问自己选定的模型接口。') }}</span>
        <div v-if="draft.domains.length" class="service-heading">
          <span class="set-sec-title">{{ tr('已选 {0} 项', [draft.hosts.length]) }}</span>
          <button
            v-if="isClaude" type="button" class="link" @click="draft.hosts = ['api.anthropic.com']; error = ''"
          >{{ tr('仅选模型接口') }}</button>
        </div>
        <div class="services-grid">
          <label v-for="host in draft.domains" :key="host" class="service">
            <input v-model="draft.hosts" type="checkbox" :value="host" name="hosts" />
            <span>
              <span v-if="claudeServices[host]">{{ claudeServices[host] }}</span>
              <span :class="{ hint: claudeServices[host] }">{{ host }}</span>
            </span>
          </label>
        </div>
      </div>
      <div class="set-row advanced">
        <button
          type="button" class="set-row-title" :aria-expanded="advanced"
          @click="advanced = !advanced"
        >
          {{ tr('高级设置') }}<ChevronDown :size="15" />
        </button>
        <div v-if="draft.online && (advanced || !draft.domains.length || extraDomain)" class="inline">
          <input
            v-model="extraDomain" class="field" name="domain" placeholder="api.example.com"
            :aria-label="tr('添加域名')" autocomplete="off" spellcheck="false" @keydown.enter.prevent="addDomain"
          />
          <button class="btn btn-ghost btn-sm" type="button" @click="addDomain"><Plus :size="14" />{{ tr('添加域名') }}</button>
        </div>
        <div v-if="draft.online && (advanced || !profile.socks && !profile.paused?.socks)" class="set-field-group">
          <label class="set-field-label" for="isolated-proxy">{{ tr('联网代理') }}</label>
          <select v-if="proxies.length" id="isolated-proxy" v-model="draft.socks" class="field" name="socks">
            <option value="" disabled>{{ tr('选择代理') }}</option>
            <option v-for="proxy in proxies" :key="proxy" :value="proxy">{{ proxy }}</option>
            <option :value="null">{{ tr('其他本机代理…') }}</option>
          </select>
          <input
            v-if="draft.socks === null" :id="proxies.length ? undefined : 'isolated-proxy'" v-model="draft.customProxy" class="field mono" name="custom-proxy"
            :aria-label="tr('本机 SOCKS5 端口或回环地址')" :placeholder="tr('本机 SOCKS5 端口或回环地址')" autocomplete="off" spellcheck="false"
          />
        </div>
        <template v-if="advanced && !profile.kvm">
          <div class="set-field-grid2">
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('容器镜像') }}</span>
              <input v-model="draft.image" class="field mono" name="image" autocomplete="off" spellcheck="false" />
            </label>
            <label class="set-field-group">
              <span class="set-field-label">{{ tr('启动程序') }}</span>
              <input v-model="draft.command[0]" class="field mono" name="command" autocomplete="off" spellcheck="false" />
            </label>
          </div>
          <div v-for="index in draft.command.length - 1" :key="index" class="inline">
            <textarea
              v-model="draft.command[index]" rows="1" class="field mono" name="arg"
              :aria-label="tr('启动参数 {0}', [index])" :placeholder="tr('启动参数 {0}', [index])" spellcheck="false"
            />
            <button type="button" class="icon-btn" :aria-label="tr('移除参数')" @click="draft.command.splice(index, 1)">
              <X :size="15" />
            </button>
          </div>
          <button
            type="button" class="link" :disabled="draft.command.length >= 32" @click="draft.command.push('')"
          ><Plus :size="14" />{{ tr('添加启动参数') }}</button>
        </template>
      </div>
    </fieldset>

    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="actions">
      <span class="hint">{{ tr('保存会关闭该代理的现有会话。') }}</span>
      <button v-if="changes || extraDomain" type="button" class="btn btn-ghost btn-sm" :disabled="!!busyId" @click="reset">{{ tr('撤销修改') }}</button>
      <button type="submit" class="btn btn-primary btn-sm" :disabled="!!busyId || !changes && !(draft.online && extraDomain.trim())">
        {{ busyId === profile.id ? tr('正在保存…') : tr('保存配置') }}
      </button>
    </div>
  </form>
  <div v-else class="set-empty">
    <Shield :size="22" />
    <div class="set-empty-title">{{ tr('尚未配置隔离代理') }}</div>
    <div class="set-empty-sub">{{ tr('请先由运维在服务器的 isolated-agents.json 中添加隔离代理。') }}</div>
  </div>
</template>

<style scoped>
.isolated-editor { container-type: inline-size; gap: 12px; }
.isolated-head, .inline, .set-row-title, .actions, .service-heading, .link {
  display: flex;
  align-items: center;
  gap: 8px;
}
.isolated-head, .actions { flex-wrap: wrap; padding: 0 4px; }
.isolated-head svg, .set-row-title svg { flex: none; color: var(--ink-secondary); }
.isolated-head strong, .hint, .service { overflow-wrap: anywhere; }
.isolated-head .field { flex: 0 1 auto; width: auto; max-width: calc(100% - 26px); }
.hint, .set-sec-title { color: var(--ink-secondary); font-size: var(--ui-font-meta); line-height: 1.45; }
fieldset {
  min-width: 0;
  margin: 0;
  padding: 0;
  background: color-mix(in srgb, var(--bg-surface) 42%, var(--mon-card-bg));
}
.set-row { flex-wrap: wrap; gap: 8px; }
.set-row-body { gap: 4px; }
.choice { display: grid; gap: 8px; width: 45%; min-width: 0; }
.choice .field { width: 100%; }
.services { display: grid; padding: 0 16px 14px; gap: 8px; border-bottom: 1px solid var(--mon-grid-line); }
.service-heading { justify-content: space-between; flex-wrap: wrap; }
.link { color: var(--link-color); font-size: var(--ui-font-meta); font-weight: 550; min-height: 28px; }
.services-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 6px; }
.service {
  display: flex;
  align-items: center;
  min-height: 48px;
  gap: 10px;
  padding: 7px 10px;
  border: 1px solid var(--mon-card-border);
  border-radius: 10px;
  background: var(--mon-subcard-bg);
  font-size: var(--ui-font-control);
  line-height: 1.4;
  cursor: pointer;
}
.service:has(:checked) { background: var(--accent-soft); border-color: color-mix(in srgb, var(--accent-color) 25%, transparent); }
.service > span { display: flex; flex-direction: column; min-width: 0; }
.service input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--accent-solid); }
.advanced { flex-direction: column; align-items: stretch; padding-block: 0; }
.advanced > .set-row-title { justify-content: space-between; min-height: 44px; color: var(--ink-secondary); }
.advanced > [aria-expanded="true"] svg { transform: rotate(180deg); }
.advanced .link { align-self: flex-start; }
.advanced > :last-child:not(:first-child) { margin-bottom: 12px; }
.inline textarea { min-height: 38px; height: auto; resize: vertical; }
.actions { justify-content: flex-end; }
.actions .hint { flex: 1 1 auto; }
.error { margin: 0; color: var(--danger); font-size: var(--ui-font-control); }
@container (max-width: 460px) {
  .choice { width: 51%; }
  .actions .hint { flex-basis: 120px; }
  .set-field-grid2 { grid-template-columns: minmax(0, 1fr); }
  .set-row, .services { padding-inline: 12px; }
  .set-row:not(.advanced) { padding-block: 9px; }
  .btn, .field, .link { min-height: 44px; }
  .inline { flex-wrap: wrap; }
  .inline .field { flex-basis: 120px; }
  .service { min-height: 44px; padding: 6px 9px; }
  .services { gap: 4px; }
  .services-grid { grid-template-columns: minmax(0, 1fr); gap: 4px; }
  .service > span { flex: 1; flex-flow: row wrap; align-items: center; justify-content: space-between; column-gap: 6px; }
}
@container (max-width: 315px) {
  .choice { width: 100%; }
  .actions .hint { flex-basis: 100%; }
  .isolated-head .mono { display: none; }
  .service > span { flex-flow: column; align-items: flex-start; }
}
</style>
