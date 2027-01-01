<script setup lang="ts">
import { turnStopLabel } from '@/kernel/turnStatus'
import { useUiStore } from '@/stores/uiStore'
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, onBeforeUnmount, ref, watch } from 'vue'
import { Check, Copy, FileText, GitBranch, Loader2, Pencil, Quote, RotateCw, Send, Trash2 } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import MemberAvatar from '@/components/MemberAvatar.vue'
import { hasMathDelimiters, renderMathText, renderStreamingMarkdownBlocks } from '@/kernel/markdown'
import { isAskQuestionTool, resolveToolAskCards, resolveTurnAskCards } from '@/kernel/askQuestion'
import { computeTurnLayout } from '@/kernel/turnLayout'
import { isPreviewableImagePath, parseUserUploadedMessage } from '@/kernel/upload'
import { splitTurnSegments, type WhiteboardData } from '@/kernel/whiteboard'
import type { TurnView } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { fileRawUrl } from '@/utils/fileRenderers'
import { extractCleanSelectionText, extractSurroundingContext } from '@/utils/selectionText'
import { createSelectionCapture } from '@/utils/selectionCapture'
import { useCopyFeedback } from '@/utils/useCopyFeedback'
import ThoughtBlock from './ThoughtBlock.vue'
import ToolTree from './ToolTree.vue'
import TurnProcessRail from './TurnProcessRail.vue'
import PlanStrip from './PlanStrip.vue'
import PermissionCard from './PermissionCard.vue'
import AskQuestionCard from './AskQuestionCard.vue'
import SnapshotPill from './SnapshotPill.vue'
const WhiteboardCard = defineAsyncComponent(() => import('./WhiteboardCard.vue'))

const props = defineProps<{
  turn: TurnView
  isLast?: boolean
  priorAskToolIds?: Set<string>
  askAnswered?: boolean
  whiteboardAskHandler?: (prompt: string) => void
}>()
const auth = useAuthStore()
const studio = useStudioStore()
const { copied, copy: copyWithFeedback } = useCopyFeedback(1500)
const editing = ref(false)
const editedText = ref('')
const editBusy = ref(false)

const isReadOnly = computed(() => studio.isActiveThreadReadOnly)
const isOwnThread = computed(() => studio.isOwnThread(studio.activeThread))
const effectiveSenderUserId = computed<number | undefined>(() => {
  if (props.turn.role !== 'user') return undefined
  if (props.turn.senderUserId) return props.turn.senderUserId
  if (!isOwnThread.value) return studio.activeThread?.ownerUserId
  return undefined
})
const effectiveSenderUsername = computed(() => {
  if (props.turn.senderUsername) return props.turn.senderUsername
  if (!isOwnThread.value && !props.turn.senderUserId) return studio.activeThread?.ownerUsername || ''
  return ''
})
const senderDisplayName = computed(() => {
  if (props.turn.senderName || props.turn.senderUsername) {
    return props.turn.senderName || props.turn.senderUsername || ''
  }
  if (!isOwnThread.value && !props.turn.senderUserId) {
    return studio.activeThread?.ownerName || studio.activeThread?.ownerUsername || props.turn.actorId || ''
  }
  return props.turn.actorId || ''
})
const showSenderAttribution = computed(() => {
  if (props.turn.role !== 'user') return false
  if (studio.isActiveThreadShared) {
    return Boolean(props.turn.senderName || props.turn.senderUsername || effectiveSenderUserId.value)
  }
  return Boolean(effectiveSenderUserId.value && auth.user?.id && effectiveSenderUserId.value !== auth.user.id)
})
const isPeerUserMsg = computed(() =>
  showSenderAttribution.value &&
  Boolean(effectiveSenderUserId.value && (!auth.user?.id || effectiveSenderUserId.value !== auth.user.id)),
)

async function forkFromHere() {
  const th = studio.activeThread
  if (th && !studio.isOwnThread(th) && th.ownerUserId) {
    try {
      await studio.forkSharedThread({
        ownerUserId: th.ownerUserId,
        threadId: th.id,
        upToTurnId: props.turn.id,
      })
    } catch (e) {
      studio.setError(e instanceof Error && e.message ? e.message : tr('复制对话失败'))
    }
    return
  }
  await studio.forkThread(props.turn.id)
}
function editMessage() {
  editedText.value = props.turn.content || ''
  editing.value = true
}
async function sendEdited() {
  const content = editedText.value.trim()
  if (!content || editBusy.value) return
  editBusy.value = true
  let target = ''
  try {
    target = await studio.forkThread(props.turn.id, true)
    if (!target) return
    await studio.sendMessage(content)
    editing.value = false
  } catch {
    if (target) useUiStore().editRecovery = { threadId: target, content }
    studio.setError(tr('发送失败，修改内容仍保留'))
  } finally {
    editBusy.value = false
  }
}

const actorAgent = computed(() => studio.agentById.get(props.turn.actorId) || null)

const effectiveAskCards = computed(() =>
  props.turn.status === 'streaming'
    ? resolveToolAskCards(props.turn, props.priorAskToolIds)
    : resolveTurnAskCards(props.turn, props.priorAskToolIds),
)

const hasThinking = computed(() =>
  Boolean(props.turn.hasThinking ?? props.turn.thinking),
)

const EMPTY_TOOLS: NonNullable<TurnView['tools']> = []

const visibleTools = computed(() => {
  const list = props.turn.tools || EMPTY_TOOLS
  if (!list.length) return EMPTY_TOOLS
  let hasAskTool = false
  for (let i = 0; i < list.length; i++) {
    if (isAskQuestionTool(list[i])) {
      hasAskTool = true
      break
    }
  }
  if (!hasAskTool) return list
  const hasCards = effectiveAskCards.value.length > 0
  return list.filter((t) => {
    if (!isAskQuestionTool(t)) return true
    if (hasCards) return false
    if (t.toolCallId && props.priorAskToolIds?.has(t.toolCallId)) return false
    return true
  })
})

type RenderedSegment =
  | { type: 'markdown'; blocks: string[] }
  | { type: 'whiteboard'; data: WhiteboardData }
  | { type: 'whiteboard_pending'; title: string }

const isHistorical = computed(
  () => !props.isLast && props.turn.status !== 'streaming',
)

const layout = computed(() =>
  computeTurnLayout(props.turn, visibleTools.value, effectiveAskCards.value),
)

const showProcessRail = computed(
  () => layout.value.structured && layout.value.processItems.length > 0 && !layout.value.thoughtsOnly,
)

const showStandaloneThought = computed(() => {
  if (!hasThinking.value) return false
  if (!layout.value.structured) return true
  return layout.value.thoughtsOnly
})

const showLegacyToolTree = computed(
  () => !layout.value.structured && visibleTools.value.length > 0,
)

const visiblePermissions = computed(() =>
  layout.value.structured ? layout.value.pendingPermissions : props.turn.permissions || [],
)

const activityLabel = computed(() => {
  const turn = props.turn
  if (turn.status === 'streaming') {
    if (turn.permissions?.some(p => p.status === 'pending')) return tr('等待审批')
    return turn.background ? tr('后台执行中') : tr('执行中')
  }
  if (turn.status === 'done' && props.isLast && !props.askAnswered && effectiveAskCards.value.length) return tr('等待回复')
  return turnStopLabel(turn.status)
})

const displayDeliverableContent = computed(() =>
  layout.value.deliverableTexts.join('\n\n'),
)

const segments = computed(() =>
  splitTurnSegments(displayDeliverableContent.value, props.turn.status === 'streaming'),
)

const renderedSegments = computed<RenderedSegment[]>(() => {
  const streaming = props.turn.status === 'streaming'
  return segments.value.map((seg) => {
    if (seg.type !== 'markdown') return seg
    // Keep block partitioning stable across `streaming -> done` (`cacheTail = !streaming`)
    // so settled earlier blocks stay mounted and cached without a completion re-parse spike.
    // `displayDeliverableContent` already stripped ask-question echoes when `effectiveAskCards` exist.
    const blocks = renderStreamingMarkdownBlocks(seg.text, false, !streaming)
    return { type: 'markdown', blocks }
  })
})

const showStreamingPlaceholder = computed(() => {
  if (props.turn.status !== 'streaming' || props.turn.background) return false
  if (renderedSegments.value.length > 0) return false
  if (effectiveAskCards.value.length > 0) return false
  if (layout.value.promotedWhiteboards.length > 0) return false
  if (showProcessRail.value || showStandaloneThought.value || showLegacyToolTree.value) return false
  if (props.turn.plan?.length) return false
  if (visiblePermissions.value.length > 0) return false
  return true
})

const copyableText = computed(() =>
  props.turn.role === 'assistant' ? layout.value.deliverableCopyText : props.turn.content || '',
)

const displayUserText = computed(() => {
  const raw = props.turn.content || ''
  if (!raw.startsWith('# 白板教学回答格式') && !raw.startsWith('# 白板教学续讲')) return raw
  const retellMatch = /【学习者凭记忆的复述】\n([\s\S]*?)(?:\n\n请严格按|$)/.exec(raw)
  if (retellMatch) return tr("【费曼复述】\n{0}", [retellMatch[1].trim()])
  const followMatch = /【学习者继续追问】\n([\s\S]*?)(?:\n\n严格只输出|$)/.exec(raw)
  if (followMatch) {
    const anchorMatch = /【学习者刚刚在白板里划选了这一段来追问】\n([\s\S]*?)\n\n/.exec(raw)
    return anchorMatch ? `> ${anchorMatch[1].trim()}\n\n${followMatch[1].trim()}` : followMatch[1].trim()
  }
  if (raw.includes('【当前模式：反事实考考我】')) return tr("🎯 反事实考考我：换个条件，让我用刚搭好的模型预测一下")
  if (raw.includes('【当前模式：动手交互实验】')) return tr("🎛️ 动手实验：做一个可拖动滑块实时观察变化的交互实验白板")
  if (raw.includes('【当前模式：换个角度 / 生活类比】')) return tr("💡 换个直觉类比重新讲透，并标出类比失效边界")
  const initMatch = /【学习者划选并希望用白板讲透的内容】\n([\s\S]*?)(?:\n\n请严格按|$)/.exec(raw)
  if (initMatch) return tr("请用白板讲透：\n{0}", [initMatch[1].trim()])
  return raw
})

const parsedUserMessage = computed(() =>
  props.turn.role === 'user' ? parseUserUploadedMessage(displayUserText.value) : { attachments: [], body: '' },
)
const userAttachments = computed(() => parsedUserMessage.value.attachments)
const userBodyText = computed(() => parsedUserMessage.value.body)

const brokenUserThumbs = ref<Set<string>>(new Set())
watch(
  () => [props.turn.id, props.turn.content, studio.activeWorkspace?.id, studio.activeOwnerUserId],
  () => {
    if (brokenUserThumbs.value.size) brokenUserThumbs.value = new Set()
  },
)

function markUserThumbBroken(path: string) {
  if (brokenUserThumbs.value.has(path)) return
  const next = new Set(brokenUserThumbs.value)
  next.add(path)
  brokenUserThumbs.value = next
}

function userThumbUrl(path: string): string {
  if (!isPreviewableImagePath(path) || brokenUserThumbs.value.has(path)) return ''
  const wsId = studio.activeThread?.workspaceId || studio.activeWorkspace?.id
  if (!wsId) return ''
  const ownerUserId = studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId
  const isThreadOnly = Boolean(
    studio.activeWorkspace?.threadOnlyShare ||
    (studio.activeThread?.shareSource === 'thread' && !studio.activeWorkspaceOwnerUserId),
  )
  const threadId = isThreadOnly && studio.activeThread?.id ? studio.activeThread.id : undefined
  return fileRawUrl(wsId, path, ownerUserId, threadId)
}

const userPreviewableImageCount = computed(() =>
  userAttachments.value.filter((att) => Boolean(userThumbUrl(att.path))).length,
)

const userHasMath = computed(() => hasMathDelimiters(userBodyText.value))
const renderedUserHtml = computed(() =>
  userHasMath.value ? renderMathText(userBodyText.value) : '',
)

function quoteTurnContent() {
  const content = copyableText.value
  if (!content) return
  if (props.whiteboardAskHandler) {
    const quoted = `> ${content.trim().slice(0, 400).replace(/\n/g, '\n> ')}\n\n`
    props.whiteboardAskHandler(quoted)
    return
  }
  studio.insertQuote(content, props.turn.id)
}

async function copyAll() {
  const content = copyableText.value
  if (!content) return
  await copyWithFeedback(content)
}

function onProseClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return

  const fileRefEl = target.closest('[data-file-path]') as HTMLElement | null
  if (fileRefEl) {
    e.preventDefault()
    e.stopPropagation()
    const path = fileRefEl.getAttribute('data-file-path') || ''
    const lineRaw = fileRefEl.getAttribute('data-file-line')
    const line = lineRaw ? Number(lineRaw) : undefined
    if (path) {
      studio.openFile(path, Number.isFinite(line) ? line : undefined)
    }
    return
  }

}

function captureTextSelection() {
  if (props.whiteboardAskHandler) return
  const sel = window.getSelection()
  const raw = extractCleanSelectionText(sel)
  const quote = raw.trim()
  if (quote.length < 2 || !sel?.rangeCount) return
  const rect = sel.getRangeAt(0).getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0) return
  studio.selectionDraft = {
    quote: quote.slice(0, 2400),
    fullText: raw,
    surroundingContext: extractSurroundingContext(props.turn.content || '', quote, 1800),
    turnId: props.turn.id,
    artifactId: `thread:${props.turn.threadId}`,
    sourceLabel: studio.activeThread?.title || tr("对话片段"),
    sourceKind: 'thread',
    x: rect.left + rect.width / 2,
    y: rect.top - 8,
    bottom: rect.bottom + 8,
  }
}

async function onAskSubmit(ans: string) {
  if (studio.isActiveThreadReadOnly) return
  let text = ans
  if (studio.isActiveThreadShared) {
    const actorId = props.turn.actorId || ''
    const actor = actorAgent.value
    const isIsolated =
      !actorId ||
      actorId.startsWith('isolated-') ||
      actor?.backend === 'isolated' ||
      Boolean(actor?.sandboxId)
    if (!isIsolated && !text.trim().startsWith('@') && !text.trim().startsWith('＠')) {
      text = `@${actorId} ${text}`
    }
  }
  await studio.sendMessage(text)
}

const selectionCapture = createSelectionCapture()

function onTextMouseUp(e: MouseEvent) {
  if (props.whiteboardAskHandler) return
  selectionCapture.handleMouseUp(e, captureTextSelection, e.currentTarget as Element | null)
}

let touchSelectionTimer: ReturnType<typeof setTimeout> | null = null
let touchMoved = false

function clearTouchSelectionTimer() {
  if (touchSelectionTimer !== null) {
    clearTimeout(touchSelectionTimer)
    touchSelectionTimer = null
  }
}

function onTextTouchStart() {
  touchMoved = false
  clearTouchSelectionTimer()
}

function onTextTouchMove() {
  touchMoved = true
  clearTouchSelectionTimer()
}

function onTextTouchEnd() {
  if (touchMoved || props.whiteboardAskHandler) return
  clearTouchSelectionTimer()
  touchSelectionTimer = setTimeout(() => {
    touchSelectionTimer = null
    captureTextSelection()
  }, 120)
}

onBeforeUnmount(() => {
  clearTouchSelectionTimer()
  selectionCapture.cancel()
})
</script>

<template>
  <!-- User Message: Original im 小明 Directional Frosted Glass Bubble (20px 20px 12px 20px) -->
  <article
    :data-turn-id="turn.id"
    v-if="turn.role === 'user'"
    class="turn-user"
    :class="{ 'turn-historical': isHistorical, 'is-peer': isPeerUserMsg, 'is-shared-self': showSenderAttribution && !isPeerUserMsg }"
  >
    <MemberAvatar
      v-if="isPeerUserMsg"
      :name="senderDisplayName"
      :username="effectiveSenderUsername"
      :user-id="effectiveSenderUserId"
      :size="24"
      class="peer-avatar"
    />
    <div class="user-wrap" :class="{ 'peer-wrap': isPeerUserMsg }">
      <div v-if="isPeerUserMsg" class="peer-sender-row">
        <span class="peer-sender-name">{{ senderDisplayName }}</span>
      </div>
      <div v-if="editing" class="user-edit">
        <textarea v-model="editedText" :aria-label="tr('编辑消息')" :disabled="editBusy" />
        <div class="user-edit-actions">
          <button type="button" class="btn btn-ghost btn-sm" :disabled="editBusy" @click="editing = false">{{ tr('取消') }}</button>
          <button type="button" class="btn btn-primary btn-sm" :disabled="editBusy || !editedText.trim()" @click="sendEdited">
            <Loader2 v-if="editBusy" :size="14" class="spin" />
            <Send v-else :size="14" />
            {{ tr('从这里分支并发送') }}
          </button>
        </div>
      </div>
      <div
        v-else-if="userAttachments.length"
        class="msg-card user-bubble has-attachments"
        :class="{ 'peer-bubble': isPeerUserMsg }"
      >
        <div class="user-attach-list">
          <template v-for="att in userAttachments" :key="att.path">
            <button
              v-if="userThumbUrl(att.path)"
              type="button"
              class="user-thumb-card"
              :class="{ 'is-single': userPreviewableImageCount === 1 }"
              :title="att.path"
              @click="studio.openFile(att.path)"
            >
              <span class="user-thumb-frame">
                <img
                  :src="userThumbUrl(att.path)"
                  :alt="att.name"
                  class="user-thumb-img"
                  loading="lazy"
                  decoding="async"
                  @error="markUserThumbBroken(att.path)"
                />
              </span>
              <span class="user-thumb-name mono">{{ att.name }}</span>
            </button>
            <button
              v-else
              type="button"
              class="user-file-chip"
              :title="att.path"
              @click="studio.openFile(att.path)"
            >
              <FileText :size="12" class="user-file-ic" />
              <span class="user-file-name mono">{{ att.name }}</span>
            </button>
          </template>
        </div>
        <div v-if="userBodyText && userHasMath" class="user-body math-text" v-html="renderedUserHtml" />
        <div v-else-if="userBodyText" class="user-body">{{ userBodyText }}</div>
      </div>
      <div v-else-if="userHasMath" class="msg-card user-bubble math-text" :class="{ 'peer-bubble': isPeerUserMsg }" v-html="renderedUserHtml" />
      <div v-else class="msg-card user-bubble" :class="{ 'peer-bubble': isPeerUserMsg }">{{ displayUserText }}</div>
      <div v-if="!editing" class="chat-meta-bar user-meta">
        <button v-if="isOwnThread && !isReadOnly" type="button" class="act-btn" :title="tr('编辑消息')" @click="editMessage"><Pencil :size="12" /></button>
        <button type="button" class="act-btn" :class="{ copied }" :title="tr('复制')" @click="copyAll">
          <Check v-if="copied" :size="12" class="check-pop" />
          <Copy v-else :size="12" />
        </button>
        <button v-if="isLast" type="button" class="act-btn" :title="tr('从此分支')" @click="forkFromHere">
          <GitBranch :size="12" />
        </button>
        <button v-if="isLast && isOwnThread && !isReadOnly" type="button" class="act-btn danger-act" :title="tr('删除上一条对话')" @click="studio.deleteLastTurn(turn.id)">
          <Trash2 :size="12" />
        </button>
      </div>
    </div>
  </article>

  <!-- Assistant Message: Original im 小明 Directional Frosted Glass Card (12px 20px 20px 20px) -->
  <article
    v-else
    :data-turn-id="turn.id"
    class="turn-assistant" tabindex="0"
    :class="{ 'turn-historical': isHistorical }"
    @mouseup="onTextMouseUp"
    @touchstart.passive="onTextTouchStart"
    @touchmove.passive="onTextTouchMove"
    @touchend="onTextTouchEnd"
    @click="onProseClick"
  >
    <div class="msg-card assistant-card">
      <div class="turn-head">
        <span class="actor-badge">
          <AgentIcon
            :backend="actorAgent?.backend || turn.actorId"
            :name="turn.actorName || actorAgent?.name || turn.actorId"
            :size="15"
          />
          <span>{{ turn.actorName || actorAgent?.name || turn.actorId }}</span>
        </span>
        <span v-if="turn.model" class="meta-model mono">{{ turn.model }}</span>
        <span v-if="activityLabel" :class="['error', 'cancelled', 'interrupted'].includes(turn.status) ? 'err-tag' : 'streaming-tag'">
          <span v-if="turn.status === 'streaming'" class="status-dot running" />
          <span>{{ activityLabel }}</span>
        </span>
      </div>

      <PlanStrip v-if="turn.plan?.length" :steps="turn.plan" />

      <ThoughtBlock v-if="showStandaloneThought" :turn="turn" :streaming="turn.status === 'streaming'" />
      <ToolTree v-if="showLegacyToolTree" :tools="visibleTools" :thread-id="turn.threadId" :turn-id="turn.id" />
      <TurnProcessRail
        v-if="showProcessRail"
        :turn="turn"
        :items="layout.processItems"
        :streaming="turn.status === 'streaming'"
        :has-deliverable="renderedSegments.length > 0 || layout.promotedWhiteboards.length > 0"
        :has-ask-cards="effectiveAskCards.length > 0"
        :narration-count="layout.narrationCount"
        :tool-count="layout.toolCount"
        :thought-count="layout.thoughtCount"
      />

      <PermissionCard
        v-for="perm in visiblePermissions"
        :key="perm.requestId"
        :permission="perm"
        :thread-id="turn.threadId"
        :turn-id="turn.id"
        :owner-user-id="studio.activeOwnerUserId"
        :shared="studio.isActiveThreadShared"
        :triggered-by-name="studio.isActiveThreadShared ? (perm.triggeredByName || turn.triggeredByName) : undefined"
        :read-only="isReadOnly || (!isOwnThread && (perm.triggeredByUserId || turn.triggeredByUserId) !== auth.user?.id)"
      />

      <template v-for="(wb, wIdx) in layout.promotedWhiteboards" :key="`pwb-${wIdx}`">
        <WhiteboardCard
          v-if="wb.type === 'whiteboard'"
          :data="wb.data"
          :ask-handler="props.whiteboardAskHandler"
        />
        <div v-else-if="wb.type === 'whiteboard_pending'" class="wb-pending">
          <Loader2 :size="13" class="spin" />
          <span>{{ wb.title }}…</span>
        </div>
      </template>

      <template v-if="renderedSegments.length">
        <template v-for="(seg, idx) in renderedSegments" :key="idx">
          <template v-if="seg.type === 'markdown'">
            <div
              v-for="(blockHtml, bIdx) in seg.blocks"
              :key="bIdx"
              v-memo="[blockHtml]"
              class="prose"
              v-html="blockHtml"
            />
          </template>
          <WhiteboardCard
            v-else-if="seg.type === 'whiteboard'"
            :data="seg.data"
            :card-key="`${turn.id}:${idx}`"
            :ask-handler="props.whiteboardAskHandler"
          />
          <div v-else-if="seg.type === 'whiteboard_pending'" class="wb-pending">
            <Loader2 :size="13" class="spin" />
            <span>{{ seg.title }}…</span>
          </div>
        </template>
      </template>
      <div v-else-if="showStreamingPlaceholder" class="streaming-placeholder">{{ tr("正在连接模型…") }}</div>

      <AskQuestionCard
        v-if="effectiveAskCards.length"
        :cards="effectiveAskCards"
        :answered="askAnswered"
        :disabled="isReadOnly || (askAnswered ? true : (turn.status === 'streaming' || Boolean(studio.activeThread?.running)))"
        :triggered-by-name="studio.isActiveThreadShared ? turn.triggeredByName : undefined"
        :read-only="isReadOnly"
        :submit-handler="onAskSubmit"
      />

      <button v-if="turn.patch" type="button" class="btn patch-link" @click="studio.inspectPatch(turn.patch.id)">
        <GitBranch :size="15" />
        {{ tr('隔离副本 · {0} 个文件', [turn.patch.count]) }}
        <strong>{{ ({ pending: tr('审阅变更'), applying: tr('检查写入'), reverting: tr('检查回滚'), applied: tr('已应用'), reverted: tr('已回滚'), rejected: tr('已拒绝') })[turn.patch.status] }}</strong>
      </button>
      <SnapshotPill v-if="turn.snapshot" :snapshot="turn.snapshot" />
    </div>

    <!-- Original im 小明 outside .chat-meta-bar below the glass card -->
    <div v-if="turn.status !== 'streaming'" class="chat-meta-bar assistant-meta">
      <div v-if="copyableText" class="turn-actions">
        <button
          type="button"
          class="act-btn"
          :class="{ copied }"
          :title="copied ? tr('已复制') : (layout.hasProcessNarration ? tr('复制正文') : tr('复制全文'))"
          @click="copyAll"
        >
          <Check v-if="copied" :size="12.5" class="check-pop" />
          <Copy v-else :size="12.5" />
        </button>
        <button v-if="!isReadOnly" type="button" class="act-btn" :title="tr('引用回复')" @click="quoteTurnContent">
          <Quote :size="12.5" />
        </button>
        <button v-if="isOwnThread && !isReadOnly" type="button" class="act-btn" :title="turn.recoveryForTurnId ? tr('重试') : tr('重新生成')" @click="studio.regenerateFromTurn(turn.id)">
          <RotateCw :size="12.5" />
        </button>
        <button type="button" class="act-btn" :title="tr('从此创建分支')" @click="forkFromHere">
          <GitBranch :size="12.5" />
        </button>
        <button v-if="isLast && isOwnThread && !isReadOnly" type="button" class="act-btn danger-act" :title="tr('删除上一条对话')" @click="studio.deleteLastTurn(turn.id)">
          <Trash2 :size="12.5" />
        </button>
      </div>

      <span v-if="turn.durationMs || turn.costUsd || turn.costSource" class="meta-telemetry mono">
        <template v-if="turn.durationMs">{{ (turn.durationMs / 1000).toFixed(1) }}s</template>
        <template v-if="turn.durationMs && (turn.costUsd || turn.costSource)"> · </template>
        <template v-if="turn.costUsd">${{ turn.costUsd.toFixed(4) }}</template>
        <template v-if="turn.costSource">{{ turn.costUsd ? ' · ' : '' }}{{ tr(turn.costSource === 'estimated' ? '估算' : turn.costSource === 'reported' ? '上报' : '未计价') }}</template>
      </span>
    </div>
  </article>
</template>

<style scoped>
.patch-link { min-height:44px; margin-top:10px; color:var(--link-color); flex-wrap:wrap; }
.user-edit {
  display: grid;
  gap: 8px;
  width: min(100%, 600px);
  padding: 10px;
  border: 1px solid var(--glass-bubble-border);
  border-top-color: var(--glass-bubble-border-light);
  border-bottom-color: var(--glass-bubble-border-shade);
  border-radius: 20px 20px 12px 20px;
  background: var(--glass-user-bg);
  box-shadow: var(--glass-user-shadow);
}
.user-edit textarea {
  width: 100%;
  min-height: 100px;
  resize: vertical;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: color-mix(in srgb, var(--glass-bg-dialog) 72%, transparent);
  border: 1px solid var(--glass-border);
  border-radius: 10px;
  padding: 10px 12px;
  font: inherit;
  line-height: 1.6;
  outline: none;
}
.user-edit textarea:focus {
  border-color: color-mix(in srgb, var(--accent-color) 52%, var(--glass-border));
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-color) 13%, transparent);
}
.user-edit-actions { display: flex; justify-content: flex-end; gap: 6px; }
/* Shared directional liquid glass plate contract — zero per-bubble backdrop-filter
   readbacks so 50+ scrolling messages stay locked at 60/120fps over the living sky */
.msg-card {
  position: relative;
  border: 1px solid var(--glass-bubble-border);
  border-top-color: var(--glass-bubble-border-light);
  border-bottom-color: var(--glass-bubble-border-shade);
  background-clip: padding-box;
}

.turn-user {
  display: flex;
  justify-content: flex-end;
  contain: layout style;
  transform-origin: bottom right;
}
.turn-user.is-peer {
  justify-content: flex-start;
  align-items: flex-start;
  gap: 8px;
  transform-origin: bottom left;
}
.peer-avatar {
  margin-top: 2px;
}
.user-wrap.peer-wrap {
  align-items: flex-start;
}
.peer-sender-row {
  display: flex;
  align-items: center;
  gap: 6px;
  padding-left: 4px;
}
.peer-sender-name {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.user-bubble.peer-bubble {
  border-radius: 12px 20px 20px 20px;
  background: color-mix(in srgb, var(--accent-color) 7%, var(--glass-user-bg));
}
.turn-user:not(.turn-historical) {
  animation: userTurnLand 300ms var(--ease-recoil);
}
@keyframes userTurnLand {
  0% {
    opacity: 0;
    transform: translateY(16px) scale(0.94);
  }
  65% {
    opacity: 1;
    transform: translateY(-1px) scale(1.012);
  }
  100% {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}
.user-wrap {
  max-width: 78%;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}
.user-bubble {
  padding: 11px 16px;
  text-align: start;
  border-radius: 20px 20px 12px 20px;
  background: var(--glass-user-bg);
  box-shadow: var(--glass-user-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 14.5px;
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
}
.user-bubble.has-attachments {
  display: flex;
  flex-direction: column;
  gap: 8px;
  white-space: normal;
}
.user-body {
  white-space: pre-wrap;
  word-break: break-word;
}
.user-attach-list {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.user-thumb-card {
  display: inline-flex;
  flex-direction: column;
  width: 116px;
  padding: 0;
  border-radius: 12px;
  overflow: hidden;
  text-align: left;
  background: color-mix(in srgb, var(--glass-bg-dialog) 72%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-bubble-border) 88%, transparent);
  box-shadow: 0 2px 8px -3px rgba(15, 23, 42, 0.14);
  transition: transform 160ms var(--ease-out), border-color 140ms var(--ease-out);
}
.user-thumb-card.is-single {
  width: auto;
  min-width: 132px;
  max-width: 240px;
}
.user-thumb-card:hover {
  transform: translateY(-1px);
  border-color: color-mix(in srgb, var(--accent-color) 48%, var(--glass-bubble-border));
}
.user-thumb-frame {
  display: block;
  width: 100%;
  height: 78px;
  overflow: hidden;
  background: color-mix(in srgb, var(--ink-muted) 10%, transparent);
}
.user-thumb-card.is-single .user-thumb-frame {
  height: auto;
  max-height: 168px;
}
.user-thumb-img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.user-thumb-card.is-single .user-thumb-img {
  max-height: 168px;
  width: auto;
  max-width: 100%;
  object-fit: contain;
  margin: 0 auto;
}
.user-thumb-name {
  display: block;
  width: 100%;
  padding: 4px 7px;
  font-size: var(--ui-font-meta);
  line-height: 1.3;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 60%, transparent);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-file-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  min-height: 28px;
  padding: 3px 10px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: color-mix(in srgb, var(--glass-bg-dialog) 72%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-bubble-border) 88%, transparent);
  transition: border-color 140ms var(--ease-out), color 140ms var(--ease-out);
}
.user-file-chip:hover {
  border-color: color-mix(in srgb, var(--accent-color) 48%, var(--glass-bubble-border));
  color: var(--accent-color);
}
.user-file-ic {
  color: var(--link-color);
  flex-shrink: 0;
}
.user-file-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 220px;
}

.turn-assistant {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 5px;
  contain: layout style;
}
.turn-historical {
  content-visibility: auto;
  contain-intrinsic-size: auto 180px;
}
.assistant-card {
  width: 100%;
  padding: 14px 18px 15px;
  border-radius: 12px 20px 20px 20px;
  background: var(--glass-assistant-bg);
  border: 1px solid var(--glass-assistant-border);
  box-shadow: var(--glass-assistant-shadow);
}

.turn-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 10px;
  font-size: 12px;
}
.actor-badge {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.meta-model {
  font-size: 10.5px;
  padding: 1px 7px;
  border-radius: 6px;
  background: color-mix(in srgb, var(--ink-muted) 8%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 50%, transparent);
  box-shadow: none;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.streaming-tag {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 11.5px;
  font-weight: 500;
  color: var(--running-head);
}
.err-tag {
  font-size: 11px;
  font-weight: 500;
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
  padding: 1px 7px;
  border-radius: var(--radius-pill);
}

.streaming-placeholder {
  font-size: 13px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-pending {
  margin: 10px 0;
  padding: 9px 14px;
  border-radius: var(--radius-md);
  border: 1px solid color-mix(in srgb, var(--glass-border) 60%, transparent);
  background: color-mix(in srgb, var(--ink-muted) 5.5%, transparent);
  box-shadow: none;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.spin { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

/* Outside .chat-meta-bar below glass bubbles */
.chat-meta-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 0 6px;
  min-height: 24px;
}
.assistant-meta {
  width: 100%;
  justify-content: space-between;
}
.user-meta {
  opacity: 0;
  transition: opacity 140ms var(--ease-out);
}
.turn-user:hover .user-meta {
  opacity: 1;
}
.turn-actions {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  opacity: 0.72;
  transition: opacity 140ms var(--ease-out);
}
.turn-assistant:hover .turn-actions {
  opacity: 1;
}
.meta-telemetry {
  margin-left: auto;
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.act-btn {
  width: 25px;
  height: 25px;
  border-radius: 7px;
  border: 1px solid transparent;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition:
    background 130ms var(--ease-out),
    border-color 130ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid),
    color 130ms var(--ease-out),
    filter 150ms var(--ease-out);
}
.act-btn:hover {
  background: var(--glass-pill-bg);
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  color: var(--accent-color);
}
.act-btn:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transition-duration: 80ms;
}
.act-btn.copied {
  color: var(--success);
  background: var(--success-soft);
  border-color: color-mix(in srgb, var(--success) 26%, transparent);
}
.check-pop {
  animation: checkPop 180ms var(--ease-liquid);
}
@keyframes checkPop {
  0% { opacity: 0.35; }
  100% { opacity: 1; }
}
.act-btn.danger-act:hover {
  background: var(--danger-soft);
  border-color: color-mix(in srgb, var(--danger) 30%, transparent);
  box-shadow: none;
  color: var(--danger);
}

@media (max-width: 768px) {
  .user-wrap {
    max-width: 88%;
  }
  .user-bubble {
    padding: 10px 13px;
    border-radius: 18px 18px 10px 18px;
    font-size: 14.5px;
  }
  .assistant-card {
    padding: 12px 13px 13px;
    border-radius: 12px 18px 18px 18px;
  }
  .turn-head {
    flex-wrap: wrap;
    gap: 6px;
    margin-bottom: 8px;
  }
  .meta-model {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .act-btn {
    width: 30px;
    height: 30px;
  }
}

@media (hover: none), (max-width: 768px) {
  .user-meta {
    opacity: 0.78;
  }
  .turn-actions {
    opacity: 0.88;
  }
}
</style>
