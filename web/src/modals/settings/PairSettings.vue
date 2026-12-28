<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { apiPost } from '@/kernel/protocol'
import { useCopyFeedback } from '@/utils/useCopyFeedback'

interface PairCode { code: string; expiresAt: string }
interface RemoteNode {
  id: string
  name: string
  hostname: string
  os: string
  arch: string
  username: string
  online: boolean
  confirm: boolean
  lastSeen?: string
}
interface RemoteStatus { pair: PairCode | null; nodes: RemoteNode[] }

const address = location.origin + '/pair'
const state = ref<RemoteStatus>({ pair: null, nodes: [] })
const busy = ref('')
const error = ref('')
const { copiedKey, copy } = useCopyFeedback(1600)
const hasLiveState = computed(() => !!state.value.pair || state.value.nodes.some(node => node.online))

async function manage(action: 'issue' | 'revoke_pair' | 'revoke' | 'status', nodeId?: string) {
  if (busy.value) return
  busy.value = action
  error.value = ''
  try {
    const result = await apiPost<RemoteStatus | undefined>('/api/remote/manage', { action, nodeId })
    state.value = {
      pair: result?.pair ?? null,
      nodes: Array.isArray(result?.nodes) ? result.nodes : [],
    }
  } catch {
    error.value = '操作失败，请检查网络后重试'
  } finally {
    busy.value = ''
  }
}

function formatTime(value?: string) {
  if (!value) return ''
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleString()
}

onMounted(() => { void manage('status') })
const timer = window.setInterval(() => { if (hasLiveState.value) void manage('status') }, 5000)
onUnmounted(() => window.clearInterval(timer))
</script>

<template>
  <section class="set-card remote-settings">
    <div class="remote-heading">
      <div>
        <strong>远程设备</strong>
        <p>让临时电脑通过便携客户端接入，然后在小明对话中发起运维。</p>
      </div>
      <span v-if="state.nodes.some(node => node.online)" class="online-summary">{{ state.nodes.filter(node => node.online).length }} 台在线</span>
    </div>

    <div class="pair-instructions">
      新设备打开 <a :href="address" target="_blank" rel="noreferrer">{{ address }}</a>，下载软件并输入配对码。
      <button class="copy-link" type="button" @click="copy(address, 'address')">{{ copiedKey === 'address' ? '已复制' : '复制地址' }}</button>
    </div>

    <div v-if="state.pair" class="pair-code-row">
      <div>
        <span class="field-label">一次性配对码</span>
        <button class="pair-code" type="button" title="点击复制" @click="copy(state.pair!.code, 'code')">{{ state.pair.code }}</button>
        <span class="expiry">{{ copiedKey === 'code' ? '已复制' : formatTime(state.pair.expiresAt) + ' 到期' }}</span>
      </div>
      <button class="btn btn-ghost btn-sm" type="button" :disabled="!!busy" @click="manage('revoke_pair')">作废</button>
    </div>
    <button class="btn btn-sm generate-button" type="button" :disabled="!!busy" @click="manage('issue')">
      {{ busy === 'issue' ? '正在生成…' : state.pair ? '重新生成配对码' : '生成配对码' }}
    </button>

    <div class="node-list">
      <div class="node-list-title">已配对设备</div>
      <div v-if="!state.nodes.length" class="empty-nodes">暂无设备。客户端成功启动后会显示在这里。</div>
      <article v-for="node in state.nodes" :key="node.id" class="node-row">
        <span class="node-dot" :class="{ online: node.online }" />
        <div class="node-info">
          <div class="node-name">{{ node.name || node.hostname || node.id }}</div>
          <div class="node-meta">{{ node.hostname }} · {{ node.os }}/{{ node.arch }}<span v-if="node.username"> · {{ node.username }}</span></div>
          <div class="node-meta">{{ node.online ? (node.confirm ? '在线 · 本机逐项确认' : '在线 · 已预先授权') : '离线 · 最近在线 ' + formatTime(node.lastSeen) }}</div>
        </div>
        <button class="btn btn-ghost btn-sm revoke-button" type="button" :disabled="!!busy" @click="manage('revoke', node.id)">
          {{ busy === 'revoke' ? '处理中…' : '注销' }}
        </button>
      </article>
    </div>
    <p v-if="error" class="remote-error" role="alert">{{ error }}</p>
    <p class="remote-note">配对码仅使用一次；注销会立即断开设备。配对页默认命令会预先授权本次会话，移除 --approve-all 可改为本机逐项确认。</p>
  </section>
</template>

<style scoped>
.remote-settings { display: grid; gap: 14px; padding: 17px; font-size: var(--ui-font-control); overflow-wrap: anywhere; }
.remote-heading { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.remote-heading strong { font-size: 15px; }
.remote-heading p, .remote-note { margin: 5px 0 0; color: var(--ink-secondary); line-height: 1.55; font-size: 12px; }
.online-summary { flex: 0 0 auto; padding: 4px 8px; border-radius: 999px; color: var(--success); background: color-mix(in srgb, var(--success) 10%, transparent); font-size: 11px; }
.pair-instructions { color: var(--ink-secondary); line-height: 1.6; }
.pair-instructions a { color: var(--accent-color); text-decoration: none; user-select: all; }
.copy-link { margin-left: 6px; padding: 0; color: var(--accent-color); background: transparent; cursor: pointer; white-space: nowrap; }
.pair-code-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 14px; border-radius: 12px; background: var(--mon-subcard-bg); }
.pair-code-row > div { display: grid; gap: 3px; }
.field-label { color: var(--ink-muted); font-size: 11px; }
.pair-code { padding: 0; text-align: left; color: var(--ink-primary); background: transparent; font: 700 21px var(--font-mono, monospace); letter-spacing: .12em; cursor: copy; user-select: all; }
.expiry { color: var(--ink-muted); font-size: 11px; }
.generate-button { justify-self: start; }
.node-list { display: grid; gap: 8px; }
.node-list-title { color: var(--ink-secondary); font-size: 12px; font-weight: 600; }
.empty-nodes { padding: 12px; border: 1px dashed var(--glass-border); border-radius: 10px; color: var(--ink-muted); font-size: 12px; }
.node-row { display: flex; align-items: center; gap: 10px; padding: 10px 0; border-top: 1px solid var(--mon-card-border); }
.node-dot { width: 8px; height: 8px; flex: 0 0 auto; border-radius: 50%; background: var(--ink-hint); }
.node-dot.online { background: var(--success); box-shadow: 0 0 0 4px color-mix(in srgb, var(--success) 10%, transparent); }
.node-info { min-width: 0; flex: 1; display: grid; gap: 2px; }
.node-name { font-weight: 600; }
.node-meta { color: var(--ink-muted); font-size: 11px; }
.revoke-button { flex: 0 0 auto; }
.remote-error { margin: 0; color: var(--danger); font-size: 12px; }
@media (max-width: 520px) {
  .pair-code { font-size: 17px; letter-spacing: .08em; }
  .node-row { align-items: flex-start; }
}
</style>
