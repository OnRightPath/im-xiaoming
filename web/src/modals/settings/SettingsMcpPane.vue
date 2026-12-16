<script setup lang="ts">
import { t as tr } from '@/i18n'
import { onBeforeUnmount, ref } from 'vue'
import { Globe, Lock, Pencil, Plug, Terminal, Trash2 } from 'lucide-vue-next'
import type { MCPServer } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'

defineProps<{
  servers: MCPServer[]
  busyId?: string
}>()

const emit = defineEmits<{
  edit: [mcp: MCPServer]
  toggleEnabled: [mcp: MCPServer]
  delete: [id: string]
}>()

const confirmDeleteId = ref('')
let confirmTimer: ReturnType<typeof setTimeout> | null = null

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
})
</script>

<template>
  <div class="set-stack">
    <!-- Kernel-managed privacy-exec info banner -->
    <div class="set-group">
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth">
            <Lock :size="16" />
          </span>
          <div class="set-row-body">
            <div class="set-row-title-line">
              <span class="set-row-title">privacy-exec</span>
              <span class="set-tag accent">{{ tr('内核托管') }}</span>
            </div>
            <div class="set-row-sub">
              {{ tr('隐私保护开启时由内核自动注入所有会话，用于在隔离进程内安全还原敏感占位符') }}
            </div>
          </div>
        </div>
      </div>
    </div>

    <div v-if="servers.length > 0" class="set-group">
      <div
        v-for="m in servers"
        :key="m.id"
        class="set-row"
        :class="{ 'mcp-off': !m.enabled }"
      >
        <div class="set-row-left">
          <span class="set-icon-plinth">
            <Terminal v-if="m.transport === 'stdio'" :size="16" />
            <Globe v-else :size="16" />
          </span>
          <div class="set-row-body">
            <div class="set-row-title-line">
              <span class="set-row-title">{{ m.name }}</span>
              <span class="mcp-id mono">{{ m.id }}</span>
              <span class="set-tag mono">{{ (m.transport || 'stdio').toUpperCase() }}</span>
              <span class="set-tag">
                {{ m.applyToAll ? tr('全部代理') : tr('指定 {0} 个代理', [m.agentIds?.length || 0]) }}
              </span>
              <span v-if="!m.enabled" class="set-tag warn">{{ tr('已停用') }}</span>
            </div>
            <div class="set-row-sub mono">
              <template v-if="m.transport === 'stdio'">
                {{ m.command }} {{ (m.args || []).join(' ') }}
              </template>
              <template v-else>
                {{ m.url }}
              </template>
            </div>
          </div>
        </div>

        <div class="set-row-ops">
          <GlassSwitch
            :model-value="m.enabled !== false"
            :disabled="busyId === m.id"
            :label="tr('切换 {0} 启用状态', [m.name])"
            @update:model-value="emit('toggleEnabled', m)"
          />
          <button
            type="button"
            class="icon-btn"
            :title="tr('编辑 MCP 配置')"
            @click="emit('edit', m)"
          >
            <Pencil :size="13.5" />
          </button>
          <button
            type="button"
            class="set-del-btn"
            :class="{ confirming: confirmDeleteId === m.id }"
            :title="confirmDeleteId === m.id ? tr('再次点击确认删除') : tr('删除 MCP 服务')"
            @click="requestDelete(m.id)"
          >
            <Trash2 :size="13" />
            <span v-if="confirmDeleteId === m.id">{{ tr('确认删除') }}</span>
          </button>
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <Plug :size="22" />
      <div class="set-empty-title">{{ tr('暂无自定义 MCP 服务') }}</div>
      <div class="set-empty-sub">{{ tr('点击右上角「新增 MCP」即可向 ACP 会话统一注入工具能力') }}</div>
    </div>
  </div>
</template>

<style scoped>
.mcp-id {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.mcp-off {
  opacity: 0.62;
}
</style>
