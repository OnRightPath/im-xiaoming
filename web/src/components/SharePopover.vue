<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Check, CopyPlus, Eye, Folder, Loader2, MessageSquare, Pencil, RefreshCw, Sparkles, UserPlus, Users, X } from 'lucide-vue-next'
import type { SharePermission, ShareRecipient, ShareSummaryView } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import GlassSwitch from '@/modals/settings/GlassSwitch.vue'
import MemberAvatar from './MemberAvatar.vue'

const props = withDefaults(
  defineProps<{
    targetType: 'thread' | 'workspace'
    targetId: string
    title?: string
    anchorEl?: HTMLElement | null
    inline?: boolean
    readonly?: boolean
    ownerName?: string
    ownerUserId?: number
    myPermission?: SharePermission
    sharedWith?: ShareRecipient[]
    summary?: ShareSummaryView | null
    workspaceId?: string
    workspaceName?: string
    canShareWorkspace?: boolean
  }>(),
  {
    title: '',
    anchorEl: null,
    inline: false,
    readonly: false,
    ownerName: '',
    ownerUserId: undefined,
    myPermission: 'view',
    sharedWith: () => [],
    summary: null,
    workspaceId: '',
    workspaceName: '',
    canShareWorkspace: false,
  },
)

const emit = defineEmits<{
  close: []
  fork: []
}>()

const auth = useAuthStore()
const studio = useStudioStore()
const popEl = ref<HTMLElement | null>(null)
const posStyle = ref<Record<string, string>>({})

const includeWorkspace = ref(false)
const includeExistingThreads = ref(false)
const busyUserIds = ref<Set<number>>(new Set())
const inlineNote = ref('')
const errorMsg = ref('')
const editingSummary = ref(false)
const summaryDraft = ref('')
const savingSummary = ref(false)
const regeneratingSummary = ref(false)

const currentSharedList = computed<ShareRecipient[]>(() => {
  if (props.readonly) return props.sharedWith || []
  if (props.targetType === 'thread') {
    return studio.ownShares.threads[props.targetId]?.sharedWith || props.sharedWith || []
  }
  return studio.ownShares.workspaces[props.targetId]?.sharedWith || props.sharedWith || []
})

const currentSummary = computed<ShareSummaryView | null>(() => {
  if (props.readonly) return props.summary || null
  if (props.targetType === 'thread') {
    return studio.ownShares.threads[props.targetId]?.summary || props.summary || null
  }
  return studio.ownShares.workspaces[props.targetId]?.summary || props.summary || null
})

const recipientByUserId = computed(() => {
  const map = new Map<number, ShareRecipient>()
  for (const r of currentSharedList.value) map.set(r.userId, r)
  return map
})

const candidateMembers = computed(() =>
  studio.familyMembers.filter((m) => m.id !== auth.user?.id),
)
const workspaceAlreadyShared = computed(() => {
  const recipients = studio.ownShares.workspaces[props.workspaceId]?.sharedWith
  return Boolean(recipients?.length && candidateMembers.value.every(m => recipients.some(r => r.userId === m.id)))
})

const headingTitle = computed(() => {
  if (props.readonly) {
    return props.targetType === 'workspace' ? tr('共享项目') : tr('共享对话')
  }
  return props.targetType === 'workspace' ? tr('共享项目') : tr('共享对话')
})

function openContactsModal() {
  emit('close')
  studio.openContactsModal()
}

function setBusy(userId: number, busy: boolean) {
  const next = new Set(busyUserIds.value)
  if (busy) next.add(userId)
  else next.delete(userId)
  busyUserIds.value = next
}

async function toggleMember(userId: number, enabled: boolean) {
  if (props.readonly || busyUserIds.value.has(userId)) return
  errorMsg.value = ''
  inlineNote.value = ''
  setBusy(userId, true)
  try {
    if (props.targetType === 'thread') {
      if (enabled) {
        const res = await studio.upsertThreadShare({
          threadId: props.targetId,
          targetUserId: userId,
          permission: 'view',
          includeWorkspace: props.canShareWorkspace && !workspaceAlreadyShared.value ? includeWorkspace.value : false,
        })
        if (res?.workspaceShared) {
          includeWorkspace.value = false
        }
      } else {
        const res = await studio.revokeThreadShare({
          threadId: props.targetId,
          targetUserId: userId,
        })
        if (res?.stillViaWorkspace) {
          inlineNote.value = tr('仍可通过项目访问')
        }
      }
    } else {
      if (enabled) {
        await studio.upsertWorkspaceShare({
          workspaceId: props.targetId,
          targetUserId: userId,
          permission: 'view',
          includeExistingThreads: includeExistingThreads.value,
        })
      } else {
        await studio.revokeWorkspaceShare({
          workspaceId: props.targetId,
          targetUserId: userId,
        })
      }
    }
  } catch (e: unknown) {
    errorMsg.value = e instanceof Error && e.message ? e.message : tr('更新共享设置失败')
  } finally {
    setBusy(userId, false)
  }
}

async function setPermission(userId: number, permission: SharePermission) {
  if (props.readonly || busyUserIds.value.has(userId)) return
  const existing = recipientByUserId.value.get(userId)
  if (existing && existing.permission === permission && !existing.viaWorkspace) return
  errorMsg.value = ''
  inlineNote.value = ''
  setBusy(userId, true)
  try {
    if (props.targetType === 'thread') {
      const res = await studio.upsertThreadShare({
        threadId: props.targetId,
        targetUserId: userId,
        permission,
        includeWorkspace: props.canShareWorkspace && !workspaceAlreadyShared.value ? includeWorkspace.value : false,
      })
      if (res?.workspaceShared) includeWorkspace.value = false
    } else {
      await studio.upsertWorkspaceShare({
        workspaceId: props.targetId,
        targetUserId: userId,
        permission,
        includeExistingThreads: includeExistingThreads.value,
      })
    }
  } catch (e: unknown) {
    errorMsg.value = e instanceof Error && e.message ? e.message : tr('更新权限失败')
  } finally {
    setBusy(userId, false)
  }
}

function startEditSummary() {
  summaryDraft.value = currentSummary.value?.summary || ''
  editingSummary.value = true
}

async function saveSummary() {
  const text = summaryDraft.value.trim()
  if (!text || savingSummary.value) return
  savingSummary.value = true
  errorMsg.value = ''
  try {
    await studio.updateShareSummary({
      targetType: props.targetType,
      targetId: props.targetId,
      summary: text,
      highlights: currentSummary.value?.highlights || [],
    })
    editingSummary.value = false
  } catch (e: unknown) {
    errorMsg.value = e instanceof Error && e.message ? e.message : tr('保存摘要失败')
  } finally {
    savingSummary.value = false
  }
}

async function regenerateSummary() {
  if (regeneratingSummary.value) return
  regeneratingSummary.value = true
  errorMsg.value = ''
  try {
    await studio.regenerateShareSummary({
      targetType: props.targetType,
      targetId: props.targetId,
    })
  } catch (e: unknown) {
    errorMsg.value = e instanceof Error && e.message ? e.message : tr('重新生成摘要失败')
  } finally {
    regeneratingSummary.value = false
  }
}

function updatePosition() {
  if (props.inline || typeof window === 'undefined') return
  const anchor = props.anchorEl
  const vw = window.innerWidth
  const vh = window.innerHeight
  const desiredWidth = !props.readonly && candidateMembers.value.length === 0 ? 268 : 332
  const width = Math.min(desiredWidth, vw - 24)
  if (!anchor) {
    posStyle.value = {
      top: '60px',
      left: `${Math.max(12, Math.round((vw - width) / 2))}px`,
      width: `${width}px`,
    }
    return
  }
  const rect = anchor.getBoundingClientRect()
  const left = Math.max(12, Math.min(vw - width - 12, Math.round(rect.left)))
  const spaceBelow = vh - rect.bottom - 14
  const placeAbove = spaceBelow < 220 && rect.top > spaceBelow
  if (placeAbove) {
    posStyle.value = {
      left: `${left}px`,
      bottom: `${Math.max(12, Math.round(vh - rect.top + 8))}px`,
      width: `${width}px`,
      maxHeight: `${Math.max(180, Math.min(460, Math.round(rect.top - 20)))}px`,
    }
  } else {
    posStyle.value = {
      left: `${left}px`,
      top: `${Math.round(rect.bottom + 8)}px`,
      width: `${width}px`,
      maxHeight: `${Math.max(180, Math.min(460, Math.round(spaceBelow)))}px`,
    }
  }
}

function onDocPointerDown(e: Event) {
  if (props.inline) return
  const target = e.target as Node
  if (popEl.value?.contains(target)) return
  if (props.anchorEl?.contains(target)) return
  emit('close')
}

function onDocKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (editingSummary.value) {
      editingSummary.value = false
      return
    }
    e.stopPropagation()
    emit('close')
  }
}

let unregisterOverlay: (() => void) | null = null

watch(
  [() => props.anchorEl, () => candidateMembers.value.length],
  () => {
    void nextTick(updatePosition)
  },
)

onMounted(() => {
  if (!props.readonly && studio.familyMembers.length === 0) {
    void studio.refreshFamilyMembers()
  }
  if (!props.inline && typeof document !== 'undefined' && typeof window !== 'undefined') {
    void nextTick(updatePosition)
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onDocKeydown, true)
    window.addEventListener('resize', updatePosition)
    unregisterOverlay = registerNativeOverlayCloser(() => {
      emit('close')
      return true
    })
  }
})

onBeforeUnmount(() => {
  if (!props.inline && typeof document !== 'undefined' && typeof window !== 'undefined') {
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeydown, true)
    window.removeEventListener('resize', updatePosition)
  }
  unregisterOverlay?.()
  unregisterOverlay = null
})
</script>

<template>
  <Teleport to="body" :disabled="inline">
    <section
      ref="popEl"
      class="popover-menu share-pop"
      :class="{ 'is-inline': inline }"
      :style="inline ? undefined : posStyle"
      role="dialog"
      :aria-label="headingTitle"
      @pointerdown.stop
    >
      <div class="sp-header-block">
        <header class="sp-head">
          <div class="sp-head-left">
            <Users :size="14" class="sp-head-ic" />
            <span class="sp-title">{{ headingTitle }}</span>
            <span v-if="!readonly && currentSharedList.length > 0" class="sp-cnt mono">
              {{ currentSharedList.length }}
            </span>
          </div>
          <button
            v-if="!inline"
            type="button"
            class="sp-close"
            :title="tr('关闭')"
            :aria-label="tr('关闭')"
            @click="emit('close')"
          >
            <X :size="13.5" />
          </button>
        </header>

        <div v-if="title" class="sp-target-sub" :title="title">{{ title }}</div>
      </div>

      <!-- Recipient Read-Only Participant View -->
      <template v-if="readonly">
        <div class="sp-owner-banner">
          <MemberAvatar :name="ownerName" :user-id="ownerUserId" :size="24" />
          <div class="sp-owner-copy">
            <span class="sp-owner-line">{{ tr('由 {0} 共享', [ownerName || tr('家庭成员')]) }}</span>
            <span class="sp-role-pill" :class="myPermission">
              {{ myPermission === 'collaborate' ? tr('可协作') : tr('仅查看') }}
            </span>
          </div>
        </div>

        <div v-if="currentSharedList.length" class="sp-list">
          <div v-for="r in currentSharedList" :key="r.userId" class="sp-member-row readonly">
            <MemberAvatar :name="r.displayName" :username="r.username" :user-id="r.userId" :size="22" />
            <div class="sp-member-info">
              <span class="sp-member-name">{{ r.displayName || r.username }}</span>
              <span class="sp-member-handle mono">@{{ r.username }}</span>
            </div>
            <span class="sp-perm-badge" :class="r.permission">
              {{ r.permission === 'collaborate' ? tr('可协作') : tr('可查看') }}
            </span>
          </div>
        </div>

        <div v-if="targetType === 'thread' && myPermission === 'view'" class="sp-readonly-foot">
          <button type="button" class="btn btn-primary btn-sm sp-fork-btn" @click="emit('fork'); emit('close')">
            <CopyPlus :size="13" />
            <span>{{ tr('复制并继续') }}</span>
          </button>
        </div>
      </template>

      <!-- Owner Interactive Sharing View -->
      <template v-else>
        <div v-if="errorMsg" class="sp-alert err" role="alert">{{ errorMsg }}</div>
        <div v-else-if="inlineNote" class="sp-alert info" role="status">{{ inlineNote }}</div>

        <div class="sp-list">
          <div v-if="!candidateMembers.length" class="sp-empty-state">
            <span class="sp-empty-halo" aria-hidden="true">
              <UserPlus :size="17" />
            </span>
            <div class="sp-empty-title">{{ tr('暂无联系人') }}</div>
            <button type="button" class="sp-add-contact-btn" @click="openContactsModal">
              <UserPlus :size="13.5" />
              <span>{{ tr('添加联系人') }}</span>
            </button>
            <button
              v-if="studio.pendingContactCount > 0"
              type="button"
              class="sp-pending-pill"
              @click="openContactsModal"
            >
              <span class="sp-pending-dot" aria-hidden="true" />
              <span>{{ tr('{0} 条待处理', [studio.pendingContactCount]) }}</span>
            </button>
          </div>
          <div
            v-for="m in candidateMembers"
            :key="m.id"
            class="sp-member-row"
            :class="{ shared: recipientByUserId.has(m.id) }"
          >
            <MemberAvatar :name="m.displayName" :username="m.username" :user-id="m.id" :size="24" />
            <div class="sp-member-info">
              <div class="sp-member-top">
                <span class="sp-member-name">{{ m.displayName || m.username }}</span>
                <span v-if="recipientByUserId.get(m.id)?.viaWorkspace" class="sp-via-tag">
                  {{ tr('项目共享') }}
                </span>
              </div>
              <span class="sp-member-handle mono">@{{ m.username }}</span>
            </div>

            <div class="sp-member-ops">
              <div
                v-if="recipientByUserId.has(m.id)"
                class="sp-perm-seg"
                role="group"
                :aria-label="tr('权限等级')"
              >
                <button
                  type="button"
                  class="sp-seg-btn"
                  :class="{ active: recipientByUserId.get(m.id)?.permission === 'view' }"
                  :disabled="busyUserIds.has(m.id)"
                  @click="setPermission(m.id, 'view')"
                >
                  {{ tr('可查看') }}
                </button>
                <button
                  type="button"
                  class="sp-seg-btn"
                  :class="{ active: recipientByUserId.get(m.id)?.permission === 'collaborate' }"
                  :disabled="busyUserIds.has(m.id)"
                  @click="setPermission(m.id, 'collaborate')"
                >
                  {{ tr('可协作') }}
                </button>
              </div>
              <GlassSwitch
                :model-value="recipientByUserId.has(m.id)"
                :disabled="busyUserIds.has(m.id)"
                :label="tr('共享给 {0}', [m.displayName || m.username])"
                @update:model-value="toggleMember(m.id, $event)"
              />
            </div>
          </div>
        </div>

        <!-- Contextual Default-Off Opt-In Toggles (shown only when contacts exist) -->
        <div
          v-if="candidateMembers.length > 0 && targetType === 'thread'"
          class="sp-opt-strip"
        >
          <div v-if="workspaceAlreadyShared" class="sp-opt-status">
            <Folder :size="13.5" class="sp-opt-ic ok" />
            <span class="sp-opt-label">{{ tr('所属项目已共享') }}<template v-if="workspaceName"> · {{ workspaceName }}</template></span>
          </div>
          <div v-else-if="!canShareWorkspace" class="sp-opt-status">
            <Folder :size="13.5" class="sp-opt-ic" />
            <span class="sp-opt-copy">
              <span class="sp-opt-label">{{ tr('仅共享对话') }}</span>
              <span class="sp-opt-sub">{{ tr('要协作编辑文件，请先将对话移至独立项目目录。') }}</span>
            </span>
          </div>
          <div
            v-else
            class="sp-opt-toggle"
            @click="includeWorkspace = !includeWorkspace"
          >
            <Folder :size="13.5" class="sp-opt-ic" />
            <span class="sp-opt-copy">
              <span class="sp-opt-label">{{ tr('同时共享目录') }}</span>
              <span v-if="workspaceName" class="sp-opt-sub">{{ workspaceName }}</span>
            </span>
            <span class="sp-opt-switch-wrap" @click.stop>
              <GlassSwitch
                v-model="includeWorkspace"
                class="sp-opt-switch"
                :label="tr('同时共享目录')"
              />
            </span>
          </div>
        </div>

        <div v-else-if="candidateMembers.length > 0 && targetType === 'workspace'" class="sp-opt-strip">
          <div
            class="sp-opt-toggle"
            @click="includeExistingThreads = !includeExistingThreads"
          >
            <MessageSquare :size="13.5" class="sp-opt-ic" />
            <span class="sp-opt-copy">
              <span class="sp-opt-label">{{ tr('含历史对话') }}</span>
            </span>
            <span class="sp-opt-switch-wrap" @click.stop>
              <GlassSwitch
                v-model="includeExistingThreads"
                class="sp-opt-switch"
                :label="tr('含历史对话')"
              />
            </span>
          </div>
        </div>

        <!-- Share Summary Quick Preview / Edit for Sharer -->
        <div v-if="currentSharedList.length > 0 && currentSummary" class="sp-summary-box">
          <div class="sp-summary-head">
            <Sparkles :size="12" class="sp-summary-ic" />
            <span>{{ targetType === 'workspace' ? tr('项目速览') : tr('会话摘要') }}</span>
            <div class="sp-summary-ops">
              <button
                v-if="!editingSummary"
                type="button"
                class="sp-mini-ic"
                :title="tr('编辑摘要')"
                @click="startEditSummary"
              >
                <Pencil :size="11.5" />
              </button>
              <button
                type="button"
                class="sp-mini-ic"
                :disabled="regeneratingSummary || currentSummary.status === 'generating'"
                :title="tr('重新生成摘要')"
                @click="regenerateSummary"
              >
                <RefreshCw :size="11.5" :class="{ spin: regeneratingSummary || currentSummary.status === 'generating' }" />
              </button>
            </div>
          </div>

          <div v-if="editingSummary" class="sp-summary-edit">
            <textarea v-model="summaryDraft" rows="2" class="sp-summary-input" />
            <div class="sp-summary-edit-ops">
              <button type="button" class="btn btn-ghost btn-sm" @click="editingSummary = false">{{ tr('取消') }}</button>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="savingSummary || !summaryDraft.trim()"
                @click="saveSummary"
              >
                <Loader2 v-if="savingSummary" :size="11.5" class="spin" />
                <Check v-else :size="11.5" />
                <span>{{ tr('保存') }}</span>
              </button>
            </div>
          </div>
          <div v-else-if="currentSummary.status === 'generating'" class="sp-summary-gen">
            <Loader2 :size="11.5" class="spin" />
            <span>{{ tr('生成摘要中…') }}</span>
          </div>
          <p v-else-if="currentSummary.summary" class="sp-summary-preview">
            {{ currentSummary.summary }}
          </p>
        </div>

        <div v-if="candidateMembers.length > 0" class="sp-contacts-foot">
          <button type="button" class="sp-manage-contacts-btn" @click="openContactsModal">
            <UserPlus :size="12.5" />
            <span>{{ tr('联系人') }}</span>
            <span
              v-if="studio.pendingContactCount > 0"
              class="sp-manage-badge mono"
              :title="tr('{0} 条待处理', [studio.pendingContactCount])"
            >
              {{ studio.pendingContactCount }}
            </span>
          </button>
        </div>
      </template>
    </section>
  </Teleport>
</template>

<style scoped>
.share-pop {
  position: fixed;
  z-index: 95;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 13px 14px 14px;
  border-radius: 20px;
  overflow: hidden;
}
.share-pop.is-inline {
  position: static;
  width: 100%;
  box-shadow: none;
  border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  background: color-mix(in srgb, var(--glass-tint) 22%, transparent);
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
  padding: 10px 11px;
}
.sp-header-block {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding-bottom: 9px;
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 52%, transparent);
}
.sp-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.sp-head-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.sp-head-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.sp-title {
  font-size: 13px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sp-cnt {
  font-size: 11px;
  font-weight: 600;
  padding: 0 6px;
  border-radius: 99px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
}
.sp-close {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.sp-close:hover {
  background: var(--bg-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sp-target-sub {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sp-alert {
  font-size: 11.5px;
  padding: 6px 9px;
  border-radius: 9px;
  line-height: 1.4;
}
.sp-alert.err {
  background: var(--danger-soft);
  color: var(--danger);
}
.sp-alert.info {
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  color: var(--accent-color);
}
.sp-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  overflow-y: auto;
  max-height: 220px;
}
.sp-empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 16px 14px 14px;
  border-radius: 14px;
  background: color-mix(in srgb, var(--glass-tint) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  text-align: center;
}
.sp-empty-halo {
  width: 38px;
  height: 38px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: 2px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 11%, color-mix(in srgb, var(--glass-tint) 36%, transparent));
  border: 1px solid color-mix(in srgb, var(--accent-color) 20%, transparent);
  box-shadow: inset 0 1px 0 color-mix(in srgb, var(--glass-rim-border-top) 85%, transparent);
}
.sp-empty-title {
  font-size: 13px;
  font-weight: 580;
  letter-spacing: -0.01em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sp-empty-desc {
  margin: 0;
  max-width: 236px;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.sp-add-contact-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 32px;
  margin-top: 8px;
  padding: 0 16px;
  border-radius: 999px;
  font-size: 12.5px;
  font-weight: 580;
  letter-spacing: -0.005em;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, var(--glass-pill-bg));
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, var(--glass-rim-border-side));
  box-shadow:
    inset 0 1px 0 var(--glass-rim-border-top),
    0 2px 8px -2px color-mix(in srgb, var(--accent-color) 18%, transparent);
  transition:
    background 150ms var(--ease-out),
    border-color 150ms var(--ease-out),
    box-shadow 180ms var(--ease-liquid),
    transform 120ms var(--ease-out);
}
.sp-add-contact-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 20%, var(--glass-pill-bg));
  border-color: color-mix(in srgb, var(--accent-color) 40%, var(--glass-rim-border-side));
  box-shadow:
    inset 0 1px 0 var(--glass-rim-border-top),
    0 4px 12px -2px color-mix(in srgb, var(--accent-color) 26%, transparent);
}
.sp-add-contact-btn:active {
  transform: scale(0.98);
}
.sp-pending-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
  padding: 4px 10px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 560;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  transition: background 130ms ease;
}
.sp-pending-pill:hover {
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
}
.sp-pending-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent-color);
  flex-shrink: 0;
}
.sp-contacts-foot {
  display: flex;
  justify-content: flex-end;
  padding-top: 6px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
}
.sp-manage-contacts-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: 11.5px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 120ms ease, color 120ms ease;
}
.sp-manage-contacts-btn:hover {
  background: var(--bg-hover);
  color: var(--accent-color);
}
.sp-manage-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 17px;
  height: 17px;
  padding: 0 5px;
  border-radius: 999px;
  font-size: 10px;
  font-weight: 700;
  color: #ffffff;
  background: var(--accent-solid);
}
.sp-member-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 7px;
  border-radius: 11px;
  background: color-mix(in srgb, var(--glass-tint) 16%, transparent);
  border: 1px solid transparent;
  transition: background 130ms ease, border-color 130ms ease;
}
.sp-member-row.shared {
  background: color-mix(in srgb, var(--accent-color) 8%, color-mix(in srgb, var(--glass-tint) 22%, transparent));
  border-color: color-mix(in srgb, var(--accent-color) 20%, transparent);
}
.sp-member-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.sp-member-top {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}
.sp-member-name {
  font-size: 12.5px;
  font-weight: 560;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sp-via-tag {
  font-size: 10px;
  padding: 0 5px;
  border-radius: 99px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  white-space: nowrap;
  flex-shrink: 0;
}
.sp-member-handle {
  font-size: 10.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sp-member-ops {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}
.sp-perm-seg {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
}
.sp-seg-btn {
  height: 22px;
  padding: 0 6px;
  border-radius: 6px;
  font-size: 10.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: background 120ms ease, color 120ms ease;
}
.sp-seg-btn.active {
  background: var(--glass-seg-active-bg, var(--bg-surface));
  box-shadow: var(--glass-seg-active-shadow, 0 1px 2px rgba(15, 23, 42, 0.1));
  color: var(--accent-color);
  font-weight: 600;
}
.sp-opt-strip {
  padding-top: 8px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
}
.sp-opt-status {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 6px 8px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--glass-tint) 16%, transparent);
}
.sp-opt-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--glass-tint) 14%, transparent);
  cursor: pointer;
  width: 100%;
  transition: background 130ms var(--ease-out);
}
.sp-opt-toggle:hover {
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
}
.sp-opt-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.sp-opt-copy {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}
.sp-opt-switch-wrap {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}
.sp-opt-switch {
  transform: scale(0.84);
  transform-origin: right center;
}
.sp-opt-label {
  font-size: 12px;
  font-weight: 550;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sp-opt-sub {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  line-height: 1.35;
}
.sp-opt-ic.ok {
  color: var(--success);
  flex-shrink: 0;
}
.sp-summary-box {
  padding: 8px 9px;
  border-radius: 11px;
  background: color-mix(in srgb, var(--glass-tint) 20%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 65%, transparent);
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.sp-summary-head {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11.5px;
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.sp-summary-ic {
  color: var(--accent-color);
}
.sp-summary-ops {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.sp-mini-ic {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.sp-mini-ic:hover:not(:disabled) {
  background: var(--bg-hover);
  color: var(--accent-color);
}
.sp-summary-gen {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--accent-color);
}
.sp-summary-preview {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.45;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.sp-summary-edit {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.sp-summary-input {
  width: 100%;
  padding: 6px 8px;
  border-radius: 8px;
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12px;
  resize: vertical;
  outline: none;
}
.sp-summary-edit-ops {
  display: flex;
  justify-content: flex-end;
  gap: 5px;
}
.sp-owner-banner {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 7px 9px;
  border-radius: 11px;
  background: color-mix(in srgb, var(--glass-tint) 22%, transparent);
}
.sp-owner-copy {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: 12.5px;
  font-weight: 560;
}
.sp-role-pill,
.sp-perm-badge {
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 7px;
  border-radius: 99px;
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.sp-role-pill.collaborate,
.sp-perm-badge.collaborate {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}
.sp-readonly-foot {
  padding-top: 4px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
}
.sp-fork-btn {
  width: 100%;
  border-radius: 999px;
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
</style>
