<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { Archive, Search, Cpu, Lock, RefreshCw, Shield, SlidersHorizontal, Users } from 'lucide-vue-next'
import type { Agent, User } from '@/kernel/types'
import GlassSwitch from './GlassSwitch.vue'
import SettingsUsersPane from './SettingsUsersPane.vue'

export interface PrivacyContainerStatus {
  managed: boolean
  containerName: string
  exists: boolean
  running: boolean
  state: string
  restartPolicy?: string
  memoryUsage?: string
  error?: string
}

export interface SystemSnapshot {
  backgroundIndex?: boolean
  semanticEnabled?: boolean
  embeddingConfigured?: boolean
  embeddingModel?: string
  privacyEnabled: boolean
  privacyFailClosed: boolean
  privacyFUSENER: boolean
  privacyActiveUsers: number
  privacyTotalUsers: number
  privacyContainer?: PrivacyContainerStatus
  acpIdleMinutes: number
  acpActiveConnections: number
  acpInFlightConnections: number
  threadAutoArchiveDays: number
  nonAdminAuthPolicy: 'isolated' | 'shared-ro'
  sandbox?: { bwrapAvailable?: boolean; mode?: string }
}

const props = defineProps<{
  subTab: 'settings' | 'family'
  system: SystemSnapshot | null
  users: User[]
  agents?: Agent[]
  currentUsername?: string
  busyUserId?: number | null
  savingKey?: string
  reclaiming?: boolean
}>()

const emit = defineEmits<{
  'update:subTab': [next: 'settings' | 'family']
  updateSystem: [patch: Record<string, any>, key: string]
  reclaim: []
  deleteUser: [user: User]
  toggleDisabled: [user: User]
  resetPassword: [user: User, password: string]
  updateQuota: [user: User, quotaLimitDay: number]
  updatePermissions: [user: User, allowedAgents: string[], allowedModels: string[]]
}>()

const usersPaneRef = ref<InstanceType<typeof SettingsUsersPane> | null>(null)
const acpIdleDraft = ref<number>(10)
const archiveDaysDraft = ref<number>(15)

watch(
  () => props.system,
  (sys) => {
    if (!sys) return
    acpIdleDraft.value = sys.acpIdleMinutes || 10
    archiveDaysDraft.value = sys.threadAutoArchiveDays ?? 15
  },
  { immediate: true },
)

const privacyEnabled = computed(() => Boolean(props.system?.privacyEnabled))
const privacyFailClosed = computed(() => Boolean(props.system?.privacyFailClosed))
const privacyFUSENER = computed(() => Boolean(props.system?.privacyFUSENER))
const authPolicy = computed(() => props.system?.nonAdminAuthPolicy || 'isolated')

const containerTag = computed(() => {
  const ct = props.system?.privacyContainer
  if (!ct || !ct.managed) return { text: tr("未接入容器管理"), tone: '' }
  if (ct.running) {
    return {
      text: ct.memoryUsage ? tr("容器运行中 · {0}", [ct.memoryUsage]) : tr("容器运行中"),
      tone: 'ok',
    }
  }
  if (!ct.exists && ct.state === 'missing') return { text: tr("未安装容器"), tone: '' }
  if (ct.state === 'unavailable') return { text: tr("Docker 不可达"), tone: 'warn' }
  return { text: tr("容器已停止"), tone: '' }
})

const privacySubText = computed(() => {
  const sys = props.system
  if (!sys) return tr("加载系统状态中")
  if (sys.privacyEnabled) {
    return tr("家庭组 {0} / {1} 位成员已开启 · 关闭将停止 PasteGuard 容器并释放内存", [sys.privacyActiveUsers, sys.privacyTotalUsers])
  }
  return tr("已全局关闭 · PasteGuard 容器同步停用且禁止开机自启")
})

const acpIdleDirty = computed(() => {
  if (!props.system) return false
  const val = Math.trunc(Number(acpIdleDraft.value))
  return Number.isFinite(val) && val >= 1 && val <= 1440 && val !== props.system.acpIdleMinutes
})

const archiveDaysDirty = computed(() => {
  if (!props.system) return false
  const val = Math.trunc(Number(archiveDaysDraft.value))
  return Number.isFinite(val) && val >= 0 && val <= 365 && val !== props.system.threadAutoArchiveDays
})

function saveAcpIdle() {
  if (!acpIdleDirty.value || props.savingKey) return
  emit('updateSystem', { acpIdleMinutes: Math.trunc(Number(acpIdleDraft.value)) }, 'acpIdleMinutes')
}

function saveArchiveDays() {
  if (!archiveDaysDirty.value || props.savingKey) return
  emit('updateSystem', { threadAutoArchiveDays: Math.trunc(Number(archiveDaysDraft.value)) }, 'threadAutoArchiveDays')
}

function setAuthPolicy(policy: 'isolated' | 'shared-ro') {
  if (policy === authPolicy.value || props.savingKey) return
  emit('updateSystem', { nonAdminAuthPolicy: policy }, 'nonAdminAuthPolicy')
}

defineExpose({
  hasOpenInlineEditor: () => Boolean(usersPaneRef.value?.hasOpenInlineEditor()),
  closeInlineEditor: () => usersPaneRef.value?.closeInlineEditor(),
})
</script>

<template>
  <div class="set-stack">
    <!-- Top Single-Focus Segmented Switcher: System Settings vs Family Group -->
    <div class="set-seg-row sys-subnav" role="tablist" :aria-label="tr('系统管理视图')">
      <button
        type="button"
        role="tab"
        class="set-seg-chip sys-tab-chip"
        :aria-selected="subTab === 'settings'"
        :class="{ active: subTab === 'settings' }"
        @click="emit('update:subTab', 'settings')"
      >
        <SlidersHorizontal :size="13.5" />
        <span>{{ tr("系统设置") }}</span>
      </button>
      <button
        type="button"
        role="tab"
        class="set-seg-chip sys-tab-chip"
        :aria-selected="subTab === 'family'"
        :class="{ active: subTab === 'family' }"
        @click="emit('update:subTab', 'family')"
      >
        <Users :size="13.5" />
        <span>{{ tr("家庭组") }}</span>
        <span class="sys-chip-count mono">{{ users.length }}</span>
      </button>
    </div>

    <!-- View 1: System Settings -->
    <template v-if="subTab === 'settings'">
      <div class="set-sec-head">
        <span class="set-sec-title">{{ tr("隐私引擎") }}</span>
      </div>

      <div class="set-group">
        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth" :class="{ accent: privacyEnabled }">
              <Lock :size="15" />
            </span>
            <div class="set-row-body">
              <div class="set-row-title-line">
                <span class="set-row-title">{{ tr("全局隐私引擎") }}</span>
                <span class="set-tag mono" :class="containerTag.tone">{{ containerTag.text }}</span>
              </div>
              <div class="set-row-sub">{{ privacySubText }}</div>
            </div>
          </div>
          <div class="set-row-ops">
            <GlassSwitch
              :model-value="privacyEnabled"
              :disabled="!system || Boolean(savingKey)"
              :label="tr('切换全局隐私引擎')"
              @update:model-value="emit('updateSystem', { privacyEnabled: $event }, 'privacyEnabled')"
            />
          </div>
        </div>

        <div class="set-row" :class="{ 'sys-row-muted': !privacyEnabled }">
          <div class="set-row-left">
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("故障熔断拦截") }}</span>
              <span class="set-row-sub">{{ tr("检测容器不可用时阻止发送，关闭则回退本地正则脱敏") }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <GlassSwitch
              :model-value="privacyFailClosed"
              :disabled="!system || !privacyEnabled || Boolean(savingKey)"
              :label="tr('切换故障熔断拦截')"
              @update:model-value="emit('updateSystem', { privacyFailClosed: $event }, 'privacyFailClosed')"
            />
          </div>
        </div>

        <div class="set-row" :class="{ 'sys-row-muted': !privacyEnabled }">
          <div class="set-row-left">
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("工作区文件语义识别") }}</span>
              <span class="set-row-sub">{{ tr("读取工作区文件时启用语义识别，关闭时仅走本地规则") }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <GlassSwitch
              :model-value="privacyFUSENER"
              :disabled="!system || !privacyEnabled || Boolean(savingKey)"
              :label="tr('切换工作区文件语义识别')"
              @update:model-value="emit('updateSystem', { privacyFUSENER: $event }, 'privacyFUSENER')"
            />
          </div>
        </div>
      </div>

      <div class="set-sec-head">
        <span class="set-sec-title">{{ tr("资源与生命周期") }}</span>
      </div>

      <div class="set-group">
        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth">
              <Cpu :size="15" />
            </span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("空闲代理回收时长") }}</span>
              <span class="set-row-sub mono"> {{ tr("当前代理连接") }} {{ system?.acpActiveConnections ?? 0 }} {{ tr("个 · 对话中") }} {{ system?.acpInFlightConnections ?? 0 }} {{ tr("个") }} </span>
            </div>
          </div>
          <div class="set-row-ops sys-num-ops">
            <input
              v-model.number="acpIdleDraft"
              type="number"
              min="1"
              max="1440"
              step="1"
              class="field mono sys-num-input"
              :aria-label="tr('空闲代理回收时长分钟数')"
              :disabled="!system || Boolean(savingKey)"
              @keydown.enter.prevent="saveAcpIdle"
            />
            <span class="sys-unit">{{ tr("分钟") }}</span>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="!acpIdleDirty || Boolean(savingKey)"
              @click="saveAcpIdle"
            >
              {{ savingKey === 'acpIdleMinutes' ? tr("保存中") : tr("保存") }}
            </button>
          </div>
        </div>

        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth"><Search :size="15" /></span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr('百炼语义搜索') }} · {{ system?.embeddingModel }}</span>
              <span class="set-row-sub">{{ system?.embeddingConfigured
                ? tr('服务端已配置。允许用户主动将搜索词和历史消息片段发送到阿里云，按量计费。')
                : tr('请在服务端设置 ALIYUN_EMBEDDING_BASE_URL 和 ALIYUN_EMBEDDING_API_KEY 后重启。') }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <GlassSwitch :model-value="Boolean(system?.semanticEnabled)"
              :disabled="Boolean(savingKey) || (!system?.embeddingConfigured && !system?.semanticEnabled)"
              :label="tr('百炼语义搜索')"
              @update:model-value="emit('updateSystem', { semanticEnabled: $event }, 'semanticEnabled')" />
          </div>
        </div>

        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth"><Search :size="15" /></span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr('后台自动建立索引') }}</span>
              <span class="set-row-sub">{{ tr('仅当前账号。开启后自动分批发送历史及新增消息至百炼，按量计费。关闭语义搜索将暂停。') }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <GlassSwitch :model-value="Boolean(system?.backgroundIndex)"
              :disabled="Boolean(savingKey) || (!system?.backgroundIndex && !(system?.embeddingConfigured && system?.semanticEnabled))"
              :label="tr('后台自动建立索引')"
              @update:model-value="emit('updateSystem', { backgroundIndex: $event }, 'backgroundIndex')" />
          </div>
        </div>

        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth">
              <Archive :size="15" />
            </span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("会话自动归档") }}</span>
              <span class="set-row-sub">{{ tr("超过指定天数无活动自动归档，设为 0 关闭") }}</span>
            </div>
          </div>
          <div class="set-row-ops sys-num-ops">
            <input
              v-model.number="archiveDaysDraft"
              type="number"
              min="0"
              max="365"
              step="1"
              class="field mono sys-num-input"
              :aria-label="tr('会话自动归档天数')"
              :disabled="!system || Boolean(savingKey)"
              @keydown.enter.prevent="saveArchiveDays"
            />
            <span class="sys-unit">{{ tr("天") }}</span>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="!archiveDaysDirty || Boolean(savingKey)"
              @click="saveArchiveDays"
            >
              {{ savingKey === 'threadAutoArchiveDays' ? tr("保存中") : tr("保存") }}
            </button>
          </div>
        </div>

        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth">
              <RefreshCw :size="15" />
            </span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("释放闲置资源") }}</span>
              <span class="set-row-sub">{{ tr("立即回收未在对话中的代理子进程与事件日志句柄") }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <button
              type="button"
              class="btn btn-ghost btn-sm"
              :disabled="reclaiming"
              @click="emit('reclaim')"
            >
              {{ reclaiming ? tr("回收中") : tr("立即回收") }}
            </button>
          </div>
        </div>
      </div>

      <div class="set-sec-head">
        <span class="set-sec-title">{{ tr("家庭成员安全") }}</span>
      </div>

      <div class="set-group">
        <div class="set-row">
          <div class="set-row-left">
            <span class="set-icon-plinth">
              <Shield :size="15" />
            </span>
            <div class="set-row-body">
              <span class="set-row-title">{{ tr("成员凭据策略") }}</span>
              <span class="set-row-sub">{{ tr("控制普通家庭成员是否复用宿主机只读代理登录态") }}</span>
            </div>
          </div>
          <div class="set-row-ops">
            <div class="set-seg-row sys-policy-seg">
              <button
                type="button"
                class="set-seg-chip"
                :class="{ active: authPolicy === 'isolated' }"
                :disabled="!system || Boolean(savingKey)"
                @click="setAuthPolicy('isolated')"
              > {{ tr("严格隔离") }} </button>
              <button
                type="button"
                class="set-seg-chip"
                :class="{ active: authPolicy === 'shared-ro' }"
                :disabled="!system || Boolean(savingKey)"
                @click="setAuthPolicy('shared-ro')"
              > {{ tr("共享只读") }} </button>
            </div>
          </div>
        </div>
      </div>
    </template>

    <!-- View 2: Family Group Management -->
    <SettingsUsersPane
      v-else
      ref="usersPaneRef"
      :users="users"
      :agents="agents"
      :current-username="currentUsername"
      :busy-user-id="busyUserId"
      @delete-user="emit('deleteUser', $event)"
      @toggle-disabled="emit('toggleDisabled', $event)"
      @reset-password="(u, pw) => emit('resetPassword', u, pw)"
      @update-quota="(u, q) => emit('updateQuota', u, q)"
      @update-permissions="(u, ags, mds) => emit('updatePermissions', u, ags, mds)"
    />
  </div>
</template>

<style scoped>
.sys-subnav {
  align-self: flex-start;
}

.sys-tab-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.sys-chip-count {
  font-size: 11px;
  opacity: 0.72;
}

.sys-row-muted {
  opacity: 0.56;
}

.sys-num-ops {
  display: inline-flex;
  align-items: center;
  gap: 7px;
}

.sys-num-input {
  width: 76px;
  text-align: right;
  padding: 5px 8px;
}

.sys-unit {
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
}

.sys-policy-seg {
  margin: 0;
}

@media (max-width: 640px) {
  .sys-num-ops {
    flex-wrap: wrap;
  }
}
</style>
