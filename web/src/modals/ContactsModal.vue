<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onMounted, ref } from 'vue'
import { Check, Loader2, UserCheck, UserMinus, UserPlus, Users, X } from 'lucide-vue-next'
import MemberAvatar from '@/components/MemberAvatar.vue'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey, isImeComposingEvent } from '@/utils/imeGuard'
import { useModalDialog } from '@/utils/useModalDialog'

const emit = defineEmits<{ close: [] }>()

const auth = useAuthStore()
const studio = useStudioStore()
const dialogEl = ref<HTMLElement | null>(null)
const usernameInputEl = ref<HTMLInputElement | null>(null)

useModalDialog({
  containerRef: dialogEl,
  autoFocus: false,
  onDismiss: () => {
    emit('close')
    return true
  },
})

const username = ref('')
const note = ref('')
const submitting = ref(false)
const feedback = ref<{ tone: 'success' | 'info' | 'error'; text: string } | null>(null)
const busyRequestIds = ref<Set<number>>(new Set())
const busyRemoveIds = ref<Set<number>>(new Set())
const confirmRemoveId = ref<number | null>(null)

const acceptedContacts = computed(() =>
  studio.familyMembers.filter((m) => m.id !== auth.user?.id),
)

const incomingRequests = computed(() => studio.incomingContactRequests)

function setBusy(target: typeof busyRequestIds, userId: number, busy: boolean) {
  const next = new Set(target.value)
  if (busy) next.add(userId)
  else next.delete(userId)
  target.value = next
}

function onInputEnter(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) {
    e.preventDefault()
    return
  }
  handleEnterKey(e, submitRequest, { prevent: true })
}

async function submitRequest() {
  const targetUsername = username.value.trim()
  if (!targetUsername || submitting.value) return
  submitting.value = true
  feedback.value = null
  try {
    const res = await studio.requestContact(targetUsername, note.value.trim())
    username.value = ''
    note.value = ''
    if (res?.autoAccepted) {
      feedback.value = {
        tone: 'success',
        text: tr('对方也已向你发起申请，已自动成为联系人'),
      }
    } else if (res?.alreadyContact) {
      feedback.value = {
        tone: 'info',
        text: tr('你们已是协作联系人'),
      }
    } else {
      feedback.value = {
        tone: 'success',
        text: tr('申请已发送，对方同意后即可互相共享'),
      }
    }
  } catch (e: unknown) {
    feedback.value = {
      tone: 'error',
      text: e instanceof Error && e.message ? e.message : tr('发送申请失败'),
    }
  } finally {
    submitting.value = false
  }
}

async function acceptRequest(userId: number) {
  if (busyRequestIds.value.has(userId)) return
  feedback.value = null
  setBusy(busyRequestIds, userId, true)
  try {
    await studio.acceptContact(userId)
  } catch (e: unknown) {
    feedback.value = {
      tone: 'error',
      text: e instanceof Error && e.message ? e.message : tr('同意申请失败'),
    }
  } finally {
    setBusy(busyRequestIds, userId, false)
  }
}

async function rejectRequest(userId: number) {
  if (busyRequestIds.value.has(userId)) return
  feedback.value = null
  setBusy(busyRequestIds, userId, true)
  try {
    await studio.rejectContact(userId)
  } catch (e: unknown) {
    feedback.value = {
      tone: 'error',
      text: e instanceof Error && e.message ? e.message : tr('拒绝申请失败'),
    }
  } finally {
    setBusy(busyRequestIds, userId, false)
  }
}

async function onClickRemove(userId: number) {
  if (busyRemoveIds.value.has(userId)) return
  if (confirmRemoveId.value !== userId) {
    confirmRemoveId.value = userId
    return
  }
  confirmRemoveId.value = null
  feedback.value = null
  setBusy(busyRemoveIds, userId, true)
  try {
    const res = await studio.removeContact(userId)
    const revokedCount = Number(res?.revokedCount || 0)
    feedback.value = {
      tone: 'info',
      text:
        revokedCount > 0
          ? tr('已解除联系人关系，并收回 {0} 项共享', [revokedCount])
          : tr('已解除联系人关系'),
    }
  } catch (e: unknown) {
    feedback.value = {
      tone: 'error',
      text: e instanceof Error && e.message ? e.message : tr('解除联系人失败'),
    }
  } finally {
    setBusy(busyRemoveIds, userId, false)
  }
}

onMounted(() => {
  void studio.refreshFamilyMembers()
  if (!studio.isMobile) {
    void nextTick(() => usernameInputEl.value?.focus({ preventScroll: true }))
  }
})
</script>

<template>
  <div
    ref="dialogEl"
    class="cm-backdrop"
    role="dialog"
    aria-modal="true"
    :aria-label="tr('联系人与共享关系')"
    tabindex="-1"
    @mousedown.self="emit('close')"
  >
    <div class="cm-stack">
      <!-- Island 1: Floating Identity Header Capsule -->
      <header class="crystal-island cm-header-island" data-kyant-glass="card">
        <span class="cm-hero-badge" aria-hidden="true">
          <Users :size="17" />
        </span>
        <div class="cm-title-copy">
          <h2 class="cm-title">{{ tr('联系人与共享关系') }}</h2>
          <span class="cm-subtitle">{{ tr('双向同意后方可互相共享对话与项目') }}</span>
        </div>
        <button
          type="button"
          class="icon-btn cm-close-btn"
          :title="tr('关闭')"
          :aria-label="tr('关闭')"
          @click="emit('close')"
        >
          <X :size="16" />
        </button>
      </header>

      <!-- Island 2: Contacts & Requests Crystal Sheet -->
      <div class="crystal-island cm-sheet" data-kyant-glass="card">
        <div class="cm-body">
          <!-- Section 1: Add Contact by Exact Username -->
          <section class="cm-section">
            <div class="cm-sec-head">
              <span class="cm-sec-title">{{ tr('添加联系人') }}</span>
            </div>

            <form class="cm-add-card" @submit.prevent="submitRequest">
              <div class="cm-add-row">
                <input
                  ref="usernameInputEl"
                  v-model="username"
                  type="text"
                  class="cm-input cm-username-input"
                  :placeholder="tr('输入对方用户名，如 alice')"
                  :aria-label="tr('对方用户名')"
                  autocomplete="off"
                  autocapitalize="none"
                  spellcheck="false"
                  :disabled="submitting"
                  @keydown.enter="onInputEnter"
                />
                <button
                  type="submit"
                  class="btn btn-primary cm-submit-btn"
                  :disabled="!username.trim() || submitting"
                >
                  <Loader2 v-if="submitting" :size="13.5" class="cm-spin" />
                  <UserPlus v-else :size="13.5" />
                  <span>{{ submitting ? tr('发送中…') : tr('发送申请') }}</span>
                </button>
              </div>

              <div class="cm-note-wrap">
                <input
                  v-model="note"
                  type="text"
                  maxlength="120"
                  class="cm-input cm-note-input"
                  :placeholder="tr('附言（可选，最多 120 字）')"
                  :aria-label="tr('申请附言')"
                  autocomplete="off"
                  :disabled="submitting"
                  @keydown.enter="onInputEnter"
                />
                <span v-if="note.length > 0" class="cm-note-cnt mono">{{ note.length }}/120</span>
              </div>

              <div
                v-if="feedback"
                class="cm-feedback"
                :class="feedback.tone"
                :role="feedback.tone === 'error' ? 'alert' : 'status'"
              >
                {{ feedback.text }}
              </div>
            </form>
          </section>

          <!-- Section 2: Incoming Pending Requests -->
          <section v-if="incomingRequests.length > 0" class="cm-section">
            <div class="cm-sec-head">
              <span class="cm-sec-title">{{ tr('待处理申请') }}</span>
              <span class="cm-count-pill accent mono">{{ incomingRequests.length }}</span>
            </div>

            <div class="cm-list">
              <div
                v-for="req in incomingRequests"
                :key="req.userId"
                class="cm-row cm-request-row"
              >
                <MemberAvatar
                  :name="req.displayName"
                  :username="req.username"
                  :user-id="req.userId"
                  :size="32"
                />
                <div class="cm-person-copy">
                  <div class="cm-person-top">
                    <span class="cm-person-name">{{ req.displayName || req.username }}</span>
                    <span class="cm-person-handle mono">@{{ req.username }}</span>
                  </div>
                  <p v-if="req.note?.trim()" class="cm-req-note">{{ req.note.trim() }}</p>
                </div>
                <div class="cm-row-ops">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm cm-accept-btn"
                    :disabled="busyRequestIds.has(req.userId)"
                    @click="acceptRequest(req.userId)"
                  >
                    <Loader2 v-if="busyRequestIds.has(req.userId)" :size="12" class="cm-spin" />
                    <Check v-else :size="12" />
                    <span>{{ tr('同意') }}</span>
                  </button>
                  <button
                    type="button"
                    class="btn btn-ghost btn-sm cm-reject-btn"
                    :disabled="busyRequestIds.has(req.userId)"
                    @click="rejectRequest(req.userId)"
                  >
                    {{ tr('拒绝') }}
                  </button>
                </div>
              </div>
            </div>
          </section>

          <!-- Section 3: Accepted Contacts -->
          <section class="cm-section">
            <div class="cm-sec-head">
              <span class="cm-sec-title">{{ tr('已添加联系人') }}</span>
              <span class="cm-count-pill mono">{{ acceptedContacts.length }}</span>
            </div>

            <div v-if="acceptedContacts.length > 0" class="cm-list">
              <div
                v-for="c in acceptedContacts"
                :key="c.id"
                class="cm-row cm-contact-row"
                :class="{ confirming: confirmRemoveId === c.id }"
              >
                <MemberAvatar
                  :name="c.displayName"
                  :username="c.username"
                  :user-id="c.id"
                  :size="32"
                />
                <div class="cm-person-copy">
                  <div class="cm-person-top">
                    <span class="cm-person-name">{{ c.displayName || c.username }}</span>
                    <span class="cm-person-handle mono">@{{ c.username }}</span>
                  </div>
                </div>
                <div class="cm-row-ops">
                  <button
                    v-if="confirmRemoveId === c.id"
                    type="button"
                    class="btn btn-ghost btn-sm cm-cancel-remove-btn"
                    :disabled="busyRemoveIds.has(c.id)"
                    @click="confirmRemoveId = null"
                  >
                    {{ tr('取消') }}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm cm-remove-btn"
                    :class="confirmRemoveId === c.id ? 'btn-danger confirming' : 'btn-ghost'"
                    :disabled="busyRemoveIds.has(c.id)"
                    @click="onClickRemove(c.id)"
                  >
                    <Loader2 v-if="busyRemoveIds.has(c.id)" :size="12" class="cm-spin" />
                    <UserMinus v-else :size="12" />
                    <span>{{ confirmRemoveId === c.id ? tr('确认解除（将收回共享）') : tr('解除') }}</span>
                  </button>
                </div>
              </div>
            </div>

            <div v-else class="cm-empty">
              <UserCheck :size="20" class="cm-empty-ic" />
              <div class="cm-empty-title">{{ tr('暂无联系人') }}</div>
              <p class="cm-empty-desc">{{ tr('添加对方用户名并经对方同意后，即可互相共享对话与项目') }}</p>
            </div>
          </section>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cm-backdrop {
  position: fixed;
  inset: 0;
  z-index: 88;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px 18px;
  background: var(--glass-search-backdrop);
  animation: cmBackdropIn 160ms var(--ease-out);
}

@keyframes cmBackdropIn {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

.cm-stack {
  width: min(540px, 100%);
  max-height: min(84dvh, 660px);
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}

.crystal-island {
  border: none;
  background: var(--glass-search-island-bg);
  box-shadow: var(--glass-search-island-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
}

@keyframes cmFloatIn {
  from {
    transform: translate3d(0, 8px, 0) scale(0.988);
  }
  to {
    transform: translate3d(0, 0, 0) scale(1);
  }
}

/* ── Island 1: Header Capsule ── */
.cm-header-island {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 60px;
  padding: 10px 12px 10px 16px;
  border-radius: 20px;
  flex-shrink: 0;
  animation: cmFloatIn 170ms var(--ease-liquid);
}

.cm-hero-badge {
  width: 36px;
  height: 36px;
  border-radius: 12px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, var(--mon-subcard-bg));
  border: 1px solid color-mix(in srgb, var(--accent-color) 24%, var(--mon-card-border));
  box-shadow: inset 0 1px 0 var(--glass-light-diffuse);
}

.cm-title-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cm-title {
  margin: 0;
  font-size: 15.5px;
  font-weight: 620;
  letter-spacing: -0.014em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  line-height: 1.28;
}

.cm-subtitle {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  line-height: 1.3;
}

.cm-close-btn {
  width: 30px;
  height: 30px;
  border-radius: 50%;
  flex-shrink: 0;
}

/* ── Island 2: Main Sheet ── */
.cm-sheet {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  border-radius: 22px;
  overflow: hidden;
  animation: cmFloatIn 200ms var(--ease-liquid);
}

.cm-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  padding: 18px 20px 22px;
  display: flex;
  flex-direction: column;
  gap: 18px;
}

.cm-section {
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.cm-sec-head {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 0 2px;
}

.cm-sec-title {
  font-size: 11.5px;
  font-weight: 600;
  letter-spacing: 0.025em;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.cm-count-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 19px;
  padding: 0 7px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.cm-count-pill.accent {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 28%, transparent);
  color: var(--accent-color);
}

/* ── Add Contact Card ── */
.cm-add-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border-radius: 16px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
}

.cm-add-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cm-input {
  width: 100%;
  min-width: 0;
  height: 36px;
  padding: 0 11px;
  border-radius: 10px;
  border: 1px solid color-mix(in srgb, var(--glass-border-strong) 72%, transparent);
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 13px;
  outline: none;
  transition: border-color 140ms var(--ease-out), box-shadow 140ms var(--ease-out);
}

.cm-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.85;
}

.cm-input:focus {
  border-color: color-mix(in srgb, var(--accent-color) 65%, transparent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 14%, transparent);
}

.cm-username-input {
  flex: 1;
}

.cm-submit-btn {
  height: 36px;
  padding: 0 14px;
  border-radius: 10px;
  flex-shrink: 0;
  white-space: nowrap;
}

.cm-note-wrap {
  position: relative;
  display: flex;
  align-items: center;
}

.cm-note-input {
  height: 34px;
  font-size: 12.5px;
  padding-right: 54px;
}

.cm-note-cnt {
  position: absolute;
  right: 10px;
  font-size: 10.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  pointer-events: none;
}

.cm-feedback {
  padding: 7px 10px;
  border-radius: 10px;
  font-size: 12px;
  line-height: 1.45;
}

.cm-feedback.success {
  background: var(--success-soft);
  color: var(--success);
}

.cm-feedback.info {
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  color: var(--accent-color);
}

.cm-feedback.error {
  background: var(--danger-soft);
  color: var(--danger);
}

/* ── Request & Contact Rows ── */
.cm-list {
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.cm-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 11px;
  border-radius: 14px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  transition: border-color 140ms var(--ease-out), background 140ms var(--ease-out);
}

.cm-request-row {
  border-color: color-mix(in srgb, var(--accent-color) 28%, var(--mon-card-border));
  background: color-mix(in srgb, var(--accent-color) 5%, var(--mon-card-bg));
}

.cm-contact-row.confirming {
  border-color: color-mix(in srgb, var(--danger) 36%, var(--mon-card-border));
  background: color-mix(in srgb, var(--danger) 4%, var(--mon-card-bg));
}

.cm-person-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cm-person-top {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.cm-person-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cm-person-handle {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cm-req-note {
  margin: 0;
  font-size: 12px;
  line-height: 1.4;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  word-break: break-word;
}

.cm-row-ops {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}

.cm-remove-btn {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  white-space: nowrap;
}

.cm-remove-btn:hover:not(:disabled) {
  color: var(--danger);
}

.cm-remove-btn.confirming {
  color: var(--danger);
  font-weight: 600;
}

/* ── Empty State ── */
.cm-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 5px;
  padding: 24px 16px;
  border-radius: 16px;
  text-align: center;
  background: var(--mon-subcard-bg);
  border: 1px dashed color-mix(in srgb, var(--mon-card-border) 92%, transparent);
}

.cm-empty-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
  margin-bottom: 2px;
}

.cm-empty-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.cm-empty-desc {
  margin: 0;
  max-width: 340px;
  font-size: 12px;
  line-height: 1.45;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.cm-spin {
  animation: cmSpin 1s linear infinite;
}

@keyframes cmSpin {
  to {
    transform: rotate(360deg);
  }
}

@media (max-width: 640px) {
  .cm-backdrop {
    padding: max(14px, var(--safe-top, 0px)) 12px max(14px, var(--safe-bottom, 0px));
  }
  .cm-stack {
    max-height: min(90dvh, 720px);
  }
  .cm-body {
    padding: 14px 14px 18px;
  }
  .cm-add-row {
    flex-direction: column;
    align-items: stretch;
  }
  .cm-submit-btn {
    width: 100%;
    justify-content: center;
  }
  .cm-row {
    flex-wrap: wrap;
  }
  .cm-row-ops {
    width: 100%;
    justify-content: flex-end;
    padding-top: 2px;
  }
}
</style>
