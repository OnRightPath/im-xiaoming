<script setup lang="ts">
import { t } from '@/i18n'
import type { ThreadView } from '@/kernel/types'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { ref, onMounted, onBeforeUnmount, nextTick, watch } from 'vue'
import { AtSign, Bookmark, ChevronDown } from 'lucide-vue-next'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { useScratchStore } from '@/stores/scratchStore'
import AgentIcon from '@/components/AgentIcon.vue'

const props = defineProps<{ thread?: ThreadView | null; drawerOpen?: boolean; hasDraft?: boolean; isShared?: boolean }>()
const emit = defineEmits<{ open: []; draft: []; mention: [id: string]; triggerMention: [] }>()
const studio = useStudioStore()
const scratch = useScratchStore()
const stage = useStageStore()
const membersOpen = ref(false)
const trigger = ref<HTMLButtonElement>()
const box = ref<HTMLElement>()
const position = ref<Record<string, string>>({})

function place() {
  const card = trigger.value?.closest('.composer-card')
  if (!card || !membersOpen.value) return
  const rect = card.getBoundingClientRect()
  position.value = {
    left: rect.left + 'px',
    bottom: innerHeight - rect.top + 10 + 'px',
    width: Math.min(244, rect.width) + 'px',
    maxHeight: Math.max(80, rect.top - 74) + 'px',
  }
}
function close() {
  membersOpen.value = false
}
function toggle(e: MouseEvent) {
  if (membersOpen.value) return close()
  emit('open')
  membersOpen.value = true
  place()
  if (!e.detail) nextTick(() => box.value?.querySelector<HTMLElement>('button')?.focus())
}
function elsewhere(e: Event) {
  if (!trigger.value?.contains(e.target as Node) && !box.value?.contains(e.target as Node)) close()
}
function escape(e: KeyboardEvent) {
  if (e.key === 'Escape' && membersOpen.value) {
    e.stopPropagation()
    close()
    trigger.value?.focus({ preventScroll: true })
  }
}
let unregister: (() => void) | undefined
onMounted(() => {
  unregister = registerNativeOverlayCloser(() => {
    if (!membersOpen.value) return false
    close()
    return true
  })
})
onBeforeUnmount(() => unregister?.())

// Keyboard users can open the menu before the composer has settled.
watch(membersOpen, (open, _, onCleanup) => {
  const card = trigger.value?.closest('.composer-card')
  if (!open || !card) return
  const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(place)
  observer?.observe(card)
  document.addEventListener('pointerdown', elsewhere, true)
  document.addEventListener('keydown', escape, true)
  window.addEventListener('resize', place)
  onCleanup(() => {
    observer?.disconnect()
    document.removeEventListener('pointerdown', elsewhere, true)
    document.removeEventListener('keydown', escape, true)
    window.removeEventListener('resize', place)
  })
})
watch(() => props.thread?.id, close)
</script>
<template>
  <div class="compact-tools" :class="{ empty: thread?.kind !== 'group' && !isShared && (hasDraft || stage.activeSpoke === 'scratch') }">
    <button
      v-if="thread?.kind === 'group'"
      ref="trigger"
      type="button"
      class="pick-members quiet-trigger"
      :title="t('提及群成员')"
      :aria-expanded="membersOpen"
      @click="toggle"
    >
      <AtSign :size="14" /><span>{{ t('成员') }}</span><ChevronDown :size="11" />
    </button>
    <button
      v-else-if="isShared"
      type="button"
      class="pick-members quiet-trigger"
      :title="t('提及代理')"
      @click="close(); emit('triggerMention')"
    >
      <AtSign :size="14" /><span>{{ t('提及代理') }}</span>
    </button>
    <button
      type="button"
      v-if="!hasDraft && stage.activeSpoke !== 'scratch'"
      class="pick-idea quiet-trigger"
      :aria-expanded="drawerOpen"
      :title="t('插入随记')" :aria-label="t('插入随记')"
      @click="close(); emit('draft')"
    >
      <Bookmark :size="14" /><span>{{ t('随记') }}</span>
      <span v-if="scratch.openCount" class="small-count">{{ scratch.openCount }}</span>
    </button>
  </div>
  <Teleport to="body">
    <section v-if="membersOpen" ref="box" class="popover-menu nearby" :style="position">
      <button
        v-for="id in thread?.groupMembers"
        type="button"
        :key="id"
        class="popover-item"
        @click="close(); emit('mention', id)"
      >
        <AgentIcon :backend="studio.agentById.get(id)?.backend || id" :size="16" />{{
          studio.agentById.get(id)?.name || id
        }}
      </button>
    </section>
  </Teleport>
</template>
