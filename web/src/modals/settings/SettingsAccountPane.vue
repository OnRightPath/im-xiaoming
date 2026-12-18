<script setup lang="ts">
import { useI18n, type LocalePreference } from '@/i18n'
import { computed, onBeforeUnmount, ref } from 'vue'
import { ALargeSmall, Bell, Check, Copy, Feather, Folder, Languages, LogOut, ShieldCheck, ShieldOff, Sparkles, Volume2 } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useUiScale, type UiScalePreset } from '@/utils/uiScale'
import { loadUserPrefs, saveUserPrefs } from '@/utils/userPrefs'
import GlassSwitch from './GlassSwitch.vue'

const emit = defineEmits<{
  notify: [message: string, tone?: 'ok' | 'err']
  close: []
}>()

const auth = useAuthStore()
const studio = useStudioStore()
const { t: tr, localePreference, setLocale } = useI18n()
const { uiScale, setUiScale } = useUiScale()
const accountPrefs = loadUserPrefs(auth.user?.username || 'default')
const completionSound = ref(accountPrefs.completionSound !== false)
const completionNotifications = ref(accountPrefs.completionNotifications === true)

function setCompletionSound(enabled: boolean) {
  completionSound.value = enabled
  saveUserPrefs(auth.user?.username || 'default', { completionSound: enabled })
}

async function setCompletionNotifications(enabled: boolean) {
  if (!enabled) {
    completionNotifications.value = false
    saveUserPrefs(auth.user?.username || 'default', { completionNotifications: false })
    return
  }
  if (typeof Notification === 'undefined') {
    emit('notify', tr('当前环境不支持系统通知'), 'err')
    return
  }
  try {
    let permission = Notification.permission
    if (permission === 'default') permission = await Notification.requestPermission()
    completionNotifications.value = permission === 'granted'
    saveUserPrefs(auth.user?.username || 'default', { completionNotifications: completionNotifications.value })
    if (!completionNotifications.value) emit('notify', tr('请在浏览器或系统设置中允许通知'), 'err')
  } catch {
    completionNotifications.value = false
    emit('notify', tr('无法启用系统通知'), 'err')
  }
}

const uiScaleOptions = computed<{ value: UiScalePreset; label: string }[]>(() => [
  { value: 'standard', label: tr('标准') },
  { value: 'comfortable', label: tr('舒适') },
  { value: 'large', label: tr('大字') },
])

function changeLanguage(event: Event) {
  setLocale((event.target as HTMLSelectElement).value as LocalePreference)
}
const copiedKey = ref('')
const togglingPrivacy = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null

const privacyInfo = computed(() => studio.kernelInfo.privacy)
const serverPrivacyEnabled = computed(() => {
  const p = privacyInfo.value
  if (!p) return false
  if (typeof p.serverEnabled === 'boolean') return p.serverEnabled
  return Boolean(p.enabled)
})
const privacyEnabled = computed(() => Boolean(privacyInfo.value?.enabled))
const privacyStatusLabel = computed(() => {
  const p = privacyInfo.value
  if (!serverPrivacyEnabled.value) return tr("服务端未启用")
  if (!privacyEnabled.value) return tr("已关闭")
  return p?.healthy ? tr("PasteGuard 运行中") : tr("本地兜底脱敏")
})
const privacyBadgeClass = computed(() => {
  if (!serverPrivacyEnabled.value || !privacyEnabled.value) return ''
  return privacyInfo.value?.healthy ? 'ok' : 'warn'
})
const privacyDesc = computed(() => {
  if (!serverPrivacyEnabled.value) return tr("服务端启动配置未启用隐私保护引擎")
  if (privacyEnabled.value) return tr("自动脱敏对话与工作区文件中的敏感信息，并在本地安全还原")
  return tr("已关闭敏感信息脱敏与 FUSE 透明代理，直接处理原始内容以提升效率")
})

async function togglePrivacy(next: boolean) {
  if (togglingPrivacy.value || !serverPrivacyEnabled.value) return
  togglingPrivacy.value = true
  try {
    await studio.setPrivacyEnabled(next)
    emit('notify', next ? tr("已开启隐私保护") : tr("已关闭隐私保护"), 'ok')
  } catch (err: any) {
    emit('notify', err?.message || tr("更新隐私保护设置失败"), 'err')
  } finally {
    togglingPrivacy.value = false
  }
}

const user = computed(() => auth.user)
const initials = computed(() =>
  (user.value?.displayName || user.value?.username || 'U').slice(0, 1).toUpperCase(),
)

const dailyCost = computed(() => studio.projected.usage.costDailyUsd || 0)
const unpricedTurns = computed(() => studio.projected.usage.unpriced24hTurns || 0)
const dailyLimit = computed(() => user.value?.quotaLimitDay || 0)
const dailyPct = computed(() => {
  if (dailyLimit.value <= 0) return 0
  return Math.min(100, (dailyCost.value / dailyLimit.value) * 100)
})
const dailyLevel = computed(() => {
  if (dailyLimit.value <= 0) return 'ok'
  if (dailyPct.value >= 85) return 'crit'
  if (dailyPct.value >= 60) return 'warn'
  return 'ok'
})

function formatTokens(n: number) {
  if (!n) return '0'
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`
  return String(n)
}

const visualStyles = [
  { id: 'flow', name: '流光', detail: '动态光影与玻璃折射', icon: Sparkles },
  { id: 'still', name: '素映', detail: '静态光影，更省电', icon: Feather },
] as const

async function copyText(key: string, text?: string) {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    copiedKey.value = key
    emit('notify', tr("已复制到剪贴板"))
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      copiedKey.value = ''
      copyTimer = null
    }, 1600)
  } catch {
    // Clipboard unavailable in restricted contexts.
  }
}

onBeforeUnmount(() => {
  if (copyTimer) clearTimeout(copyTimer)
})

async function handleLogout() {
  emit('close')
  await auth.logout()
}
</script>

<template>
  <div class="set-stack">
    <!-- Hero Identity & Quota Card -->
    <div class="set-card acc-hero">
      <div class="acc-hero-top">
        <div class="acc-id-block">
          <span class="set-avatar lg">{{ initials }}</span>
          <div class="acc-id-text">
            <div class="acc-name-row">
              <span class="acc-name">{{ user?.displayName || user?.username }}</span>
              <span class="set-tag" :class="{ accent: user?.role === 'admin' }">
                {{ user?.role === 'admin' ? tr("管理员") : tr("成员") }}
              </span>
            </div>
            <span class="acc-handle mono">@{{ user?.username }}</span>
          </div>
        </div>
        <button type="button" class="btn btn-ghost btn-sm acc-logout-btn" @click="handleLogout">
          <LogOut :size="13" />
          <span>{{ tr("退出登录") }}</span>
        </button>
      </div>

      <!-- Daily Quota Shimmer Meter -->
      <div v-if="dailyLimit > 0" class="acc-quota-box">
        <div class="acc-quota-meta">
          <span class="acc-quota-lbl">{{ tr("24 小时消费额度") }}</span>
          <span class="acc-quota-val mono" :class="dailyLevel">
            {{ unpricedTurns ? tr("未完整") : `$${dailyCost.toFixed(3)} / $${dailyLimit.toFixed(2)}` }}
          </span>
        </div>
        <div class="acc-quota-track">
          <div class="acc-quota-fill" :class="dailyLevel" :style="{ width: `${Math.max(dailyPct, dailyCost > 0 ? 2 : 0)}%` }" />
        </div>
      </div>

      <!-- 3-Column Grounded Metric Strip -->
      <div class="acc-stats">
        <div class="acc-stat">
          <span class="acc-stat-k">{{ tr("24h 消费") }}</span>
          <span class="acc-stat-v mono">{{ unpricedTurns ? tr("未完整") : `$${dailyCost.toFixed(3)}` }}</span>
        </div>
        <div class="acc-stat" :title="`${studio.projected.usage.tokensTotal.toLocaleString()} tokens`">
          <span class="acc-stat-k">{{ tr("累计 Tokens") }}</span>
          <span class="acc-stat-v mono">{{ formatTokens(studio.projected.usage.tokensTotal) }}</span>
        </div>
        <div class="acc-stat">
          <span class="acc-stat-k">{{ tr("活跃工作区") }}</span>
          <span class="acc-stat-v mono">{{ studio.activeWorkspaces.length }}</span>
        </div>
      </div>
    </div>

    <div class="set-group">
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><Languages :size="16" /></span>
          <label class="set-row-title" for="interface-language">{{ tr('界面语言') }}</label>
        </div>
        <select id="interface-language" class="language-select" :value="localePreference" @change="changeLanguage">
          <option value="system">{{ tr('跟随系统') }}</option>
          <option value="zh-CN">简体中文</option>
          <option value="en-US">English</option>
        </select>
      </div>
      <div class="set-row scale-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><ALargeSmall :size="17" /></span>
          <span id="interface-scale-label" class="set-row-title">{{ tr('界面字号') }}</span>
        </div>
        <div class="scale-seg" role="radiogroup" aria-labelledby="interface-scale-label">
          <button
            v-for="opt in uiScaleOptions"
            :key="opt.value"
            type="button"
            role="radio"
            class="scale-seg-btn"
            :class="[`scale-${opt.value}`, { active: uiScale === opt.value }]"
            :aria-checked="uiScale === opt.value"
            @click="setUiScale(opt.value)"
          >
            {{ opt.label }}
          </button>
        </div>
      </div>
    </div>

    <div class="set-sec-head">
      <span class="set-sec-title" id="effects-title">{{ tr('视觉效果') }}</span>
    </div>
    <div class="theme-grid" role="group" aria-labelledby="effects-title">
      <button
        v-for="style in visualStyles"
        :key="style.id"
        type="button"
        class="theme-card"
        :class="{ active: auth.visualStyle === style.id }"
        :aria-pressed="auth.visualStyle === style.id"
        @click="auth.setVisualStyle(style.id)"
      >
        <span class="theme-preview" :class="[auth.theme + '-prev', style.id]" aria-hidden="true">
          <span v-if="style.id === 'flow'" :class="auth.theme === 'dark' ? 'tp-orb' : 'tp-sun'" />
          <span class="tp-rail" />
          <span class="tp-stage">
            <span class="tp-bar" />
            <span class="tp-bubble user" />
            <span class="tp-bubble bot" />
          </span>
        </span>
        <span class="theme-meta">
          <span class="theme-meta-left">
            <component :is="style.icon" :size="14" class="theme-ic" />
            <span class="theme-name">{{ tr(style.name) }}</span>
          </span>
          <span v-if="auth.visualStyle === style.id" class="theme-check" aria-hidden="true">
            <Check :size="12" />
          </span>
        </span>
        <span class="theme-detail">{{ tr(style.detail) }}</span>
      </button>
    </div>

    <div class="set-sec-head">
      <span class="set-sec-title">{{ tr('提醒与声音') }}</span>
    </div>
    <div class="set-group">
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><Volume2 :size="16" /></span>
          <div class="set-row-body">
            <div class="set-row-title">{{ tr('任务完成提示音') }}</div>
            <div class="set-row-sub">{{ tr('小明完成工作时播放轻柔提示音') }}</div>
          </div>
        </div>
        <div class="set-row-ops">
          <GlassSwitch
            :model-value="completionSound"
            :label="tr('切换任务完成提示音')"
            @update:model-value="setCompletionSound"
          />
        </div>
      </div>
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><Bell :size="16" /></span>
          <div class="set-row-body">
            <div class="set-row-title">{{ tr('后台系统通知') }}</div>
            <div class="set-row-sub">{{ tr('切换到其他标签页时提醒任务结果') }}</div>
          </div>
        </div>
        <div class="set-row-ops">
          <GlassSwitch
            :model-value="completionNotifications"
            :label="tr('切换后台系统通知')"
            @update:model-value="setCompletionNotifications"
          />
        </div>
      </div>
    </div>

    <!-- Privacy Protection Control -->
    <div class="set-sec-head">
      <span class="set-sec-title">{{ tr("隐私与安全") }}</span>
    </div>
    <div class="set-group">
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth privacy-plinth" :class="privacyBadgeClass">
            <ShieldCheck v-if="privacyEnabled" :size="16" />
            <ShieldOff v-else :size="16" />
          </span>
          <div class="set-row-body">
            <div class="set-row-title-line">
              <span class="set-row-title">{{ tr("隐私保护") }}</span>
              <span class="set-tag" :class="privacyBadgeClass">{{ privacyStatusLabel }}</span>
            </div>
            <div class="set-row-sub privacy-sub">{{ privacyDesc }}</div>
          </div>
        </div>
        <div class="set-row-ops">
          <GlassSwitch
            :model-value="privacyEnabled"
            :disabled="togglingPrivacy || !serverPrivacyEnabled"
            :label="tr('切换隐私保护')"
            @update:model-value="togglePrivacy"
          />
        </div>
      </div>
    </div>

    <!-- Environment & Paths -->
    <div class="set-sec-head">
      <span class="set-sec-title">{{ tr("个人路径与运行环境") }}</span>
    </div>
    <div class="set-group">
      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><Folder :size="15" /></span>
          <div class="set-row-body">
            <div class="set-row-title">{{ tr("工作区根目录") }}</div>
            <div class="set-row-sub mono">{{ user?.workspaceRoot || tr("未配置") }}</div>
          </div>
        </div>
        <button
          v-if="user?.workspaceRoot"
          type="button"
          class="icon-btn"
          :title="tr('复制路径')"
          @click="copyText('ws', user.workspaceRoot)"
        >
          <Check v-if="copiedKey === 'ws'" :size="14" class="copy-ok" />
          <Copy v-else :size="13.5" />
        </button>
      </div>

      <div class="set-row">
        <div class="set-row-left">
          <span class="set-icon-plinth"><Sparkles :size="15" /></span>
          <div class="set-row-body">
            <div class="set-row-title">{{ tr("个人 Skills 目录") }}</div>
            <div class="set-row-sub mono">{{ user?.skillsRoot || tr("未配置") }}</div>
          </div>
        </div>
        <button
          v-if="user?.skillsRoot"
          type="button"
          class="icon-btn"
          :title="tr('复制路径')"
          @click="copyText('skills', user.skillsRoot)"
        >
          <Check v-if="copiedKey === 'skills'" :size="14" class="copy-ok" />
          <Copy v-else :size="13.5" />
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.language-select {
  max-width: 55%;
  min-height: var(--ui-control-h-sm);
  padding: 7px 10px;
  border: 1px solid var(--glass-border);
  border-radius: 8px;
  color: var(--ink-primary);
  background: var(--mon-card-bg);
  font: inherit;
  font-size: var(--ui-font-control);
}
.scale-seg {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 3px;
  border-radius: var(--radius-pill);
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}
.scale-seg-btn {
  min-height: calc(30px * var(--ui-scale));
  padding: 0 13px;
  border-radius: var(--radius-pill);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), box-shadow 160ms var(--ease-liquid);
}
.scale-seg-btn.scale-standard { font-size: 13.5px; }
.scale-seg-btn.scale-comfortable { font-size: 15px; }
.scale-seg-btn.scale-large { font-size: 16.5px; }
.scale-seg-btn:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--glass-seg-item-hover);
}
.scale-seg-btn.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
  font-weight: 600;
}
.acc-hero {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.acc-hero-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.acc-id-block {
  display: flex;
  align-items: center;
  gap: 13px;
  min-width: 0;
}

.acc-id-text {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.acc-name-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.acc-name {
  font-size: 16px;
  font-weight: 650;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  letter-spacing: -0.012em;
}

.acc-handle {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.acc-logout-btn:hover {
  color: var(--danger);
}

.acc-quota-box {
  display: flex;
  flex-direction: column;
  gap: 7px;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
}

.acc-quota-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
}

.acc-quota-lbl {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-weight: 500;
}

.acc-quota-val {
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.acc-quota-val.warn {
  color: var(--warn);
}

.acc-quota-val.crit {
  color: var(--danger);
}

.acc-quota-track {
  height: 6px;
  border-radius: 999px;
  background: var(--quota-track-bg);
  box-shadow: var(--quota-track-shadow);
  overflow: hidden;
}

.acc-quota-fill {
  height: 100%;
  border-radius: inherit;
  background: var(--quota-fill-ok);
  background-size: 200% 100%;
  transition: width 320ms var(--ease-out);
}

.acc-quota-fill.warn {
  background: var(--quota-fill-warn);
}

.acc-quota-fill.crit {
  background: var(--quota-fill-crit);
}

.acc-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.acc-stat {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
}

.acc-stat-k {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.acc-stat-v {
  font-size: 15px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

/* Miniature Optical Theme Cards */
.theme-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.theme-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 10px;
  border-radius: 16px;
  background: var(--mon-card-bg);
  border: 1.5px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  text-align: left;
  transition:
    border-color 160ms var(--ease-out),
    box-shadow 180ms var(--ease-liquid),
    transform 160ms var(--ease-out);
}

.theme-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--mon-card-border));
}

.theme-card.active {
  border-color: var(--accent-color);
  box-shadow:
    var(--mon-card-shadow),
    0 0 0 3px color-mix(in srgb, var(--accent-color) 16%, transparent);
}

.theme-preview {
  position: relative;
  height: 82px;
  border-radius: 10px;
  overflow: hidden;
  display: flex;
  padding: 7px;
  gap: 6px;
}

.light-prev {
  background: linear-gradient(135deg, #dfe9f6 0%, #d4e0ef 58%, #cbd8ea 100%);
  border: 1px solid rgba(255, 255, 255, 0.85);
}

.dark-prev {
  background: linear-gradient(135deg, #161b24 0%, #11151c 56%, #0c0f15 100%);
  border: 1px solid rgba(255, 255, 255, 0.10);
}

.theme-preview.flow {
  background-image:
    radial-gradient(circle at 80% 12%, var(--preview-glow), transparent 44%),
    linear-gradient(135deg, transparent 30%, var(--preview-sheen) 44%, transparent 62%),
    var(--glass-ambient);
  --preview-glow: #ffedbf;
  --preview-sheen: #ffffffb3;
}

.dark-prev.flow {
  --preview-glow: #526489;
  --preview-sheen: #8cbaff40;
}

.theme-preview.still .tp-rail,
.theme-preview.still .tp-bubble.bot {
  background: var(--bg-elevated);
  box-shadow: none;
}

.theme-detail {
  padding: 0 3px;
  margin-top: -6px;
  color: var(--ink-secondary);
  font-size: 12px;
  line-height: 1.45;
}

.tp-sun {
  position: absolute;
  top: 8px;
  right: 12px;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: radial-gradient(circle, rgba(255, 245, 210, 0.95) 0%, rgba(255, 232, 168, 0.25) 60%, transparent 100%);
}

.tp-orb {
  position: absolute;
  top: -10px;
  right: -8px;
  width: 58px;
  height: 58px;
  border-radius: 50%;
  border: 1px solid rgba(148, 178, 224, 0.16);
}

.tp-rail {
  width: 28%;
  height: 100%;
  border-radius: 6px;
}

.light-prev .tp-rail {
  background: rgba(255, 255, 255, 0.56);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.9);
}

.dark-prev .tp-rail {
  background: rgba(34, 41, 54, 0.72);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.12);
}

.tp-stage {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 2px;
}

.tp-bar {
  width: 62%;
  height: 7px;
  border-radius: 99px;
}

.tp-bubble {
  height: 16px;
  border-radius: 6px;
}

.tp-bubble.user {
  width: 54%;
  align-self: flex-end;
}

.tp-bubble.bot {
  width: 78%;
  height: 24px;
}

.light-prev .tp-bar { background: rgba(255, 255, 255, 0.72); }
.light-prev .tp-bubble.user { background: rgba(74, 144, 217, 0.26); }
.light-prev .tp-bubble.bot { background: rgba(255, 255, 255, 0.74); }

.dark-prev .tp-bar { background: rgba(255, 255, 255, 0.14); }
.dark-prev .tp-bubble.user { background: rgba(88, 166, 255, 0.26); }
.dark-prev .tp-bubble.bot { background: rgba(38, 46, 60, 0.78); }

.theme-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 3px;
}

.theme-meta-left {
  display: flex;
  align-items: center;
  gap: 7px;
}

.theme-ic {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.theme-card.active .theme-ic {
  color: var(--accent-color);
}

.theme-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.theme-check {
  width: 19px;
  height: 19px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--accent-solid);
  color: #ffffff;
}

.copy-ok {
  color: var(--success);
}

.privacy-plinth.ok {
  color: var(--success);
  background: var(--success-soft);
  border-color: color-mix(in srgb, var(--success) 24%, transparent);
}

.privacy-plinth.warn {
  color: var(--warn);
  background: var(--warn-soft);
  border-color: color-mix(in srgb, var(--warn) 26%, transparent);
}

.privacy-plinth:not(.ok):not(.warn) {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.privacy-sub {
  white-space: normal;
  line-height: 1.45;
}

@media (max-width: 600px) {
  .scale-row {
    flex-wrap: wrap;
    row-gap: 10px;
  }
  .scale-seg {
    width: 100%;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
  .scale-seg-btn {
    padding: 0 8px;
  }
  .acc-stats {
    gap: 6px;
  }
  .acc-stat {
    padding: 8px 10px;
  }
  .acc-stat-v {
    font-size: 13.5px;
  }
  .theme-grid {
    grid-template-columns: 1fr;
  }
}
</style>
