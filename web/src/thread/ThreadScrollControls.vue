<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { ArrowDown } from 'lucide-vue-next'
import type { ScrollIntent } from '@/utils/useThreadScroll'

const props = withDefaults(
  defineProps<{
    canScroll: boolean
    atTop: boolean
    atBottom: boolean
    scrollIntent: ScrollIntent
    hasUnreadBelow: boolean
    isStreaming?: boolean
    isMobile?: boolean
    bottomOffset?: string
    mobileBottomOffset?: string
  }>(),
  {
    isStreaming: false,
    isMobile: false,
    bottomOffset: 'calc(134px + var(--safe-bottom))',
    mobileBottomOffset: 'calc(102px + var(--safe-bottom))',
  },
)

const emit = defineEmits<{
  (e: 'top'): void
  (e: 'bottom'): void
  (e: 'hover-change', hovered: boolean): void
}>()

const activeAction = computed<'top' | 'bottom' | null>(() => {
  if (!props.canScroll) return null
  if (props.scrollIntent === 'up' && !props.atTop) return 'top'
  if (props.scrollIntent === 'down' && !props.atBottom) return 'bottom'
  if (props.hasUnreadBelow && !props.atBottom) return 'bottom'
  return null
})

// Preserve direction and launch intent across Vue's leave transition so the orb
// enters with a directional pop and launches playfully toward the clicked edge.
const lastAction = ref<'top' | 'bottom'>('bottom')
const launchMode = ref<'idle' | 'launch-top' | 'launch-bottom'>('idle')

watch(
  activeAction,
  (next) => {
    if (next) {
      lastAction.value = next
      launchMode.value = 'idle'
    }
  },
  { immediate: true },
)

const displayAction = computed<'top' | 'bottom'>(() => activeAction.value ?? lastAction.value)

const dockMotionClass = computed(() => ({
  'is-mobile': props.isMobile,
  'dir-top': displayAction.value === 'top',
  'dir-bottom': displayAction.value === 'bottom',
  'is-launch-top': launchMode.value === 'launch-top',
  'is-launch-bottom': launchMode.value === 'launch-bottom',
}))

const showUnreadDot = computed(
  () => activeAction.value === 'bottom' && props.hasUnreadBelow && !props.atBottom,
)

const buttonTitle = computed(() => {
  if (activeAction.value === 'top') return tr("直达最顶端")
  if (showUnreadDot.value) {
    return props.isStreaming ? tr("回到底部查看最新输出") : tr("直达最底端（下方有新内容）")
  }
  return tr("直达最底端")
})

const dockStyle = computed(() => ({
  '--scroll-dock-bottom': props.bottomOffset,
  '--scroll-dock-bottom-mobile': props.mobileBottomOffset,
}))

function onActionClick() {
  if (activeAction.value === 'top') {
    launchMode.value = 'launch-top'
    emit('top')
  } else if (activeAction.value === 'bottom') {
    launchMode.value = 'launch-bottom'
    emit('bottom')
  }
}

function onBeforeLeave(el: Element) {
  // Vue does not patch `:class` on a VNode being unmounted by `v-if="false"`, so stamp
  // the launch class directly on the leaving node before Transition reads animation timing.
  el.classList.remove('is-launch-top', 'is-launch-bottom')
  if (launchMode.value === 'launch-top') {
    el.classList.add('is-launch-top')
  } else if (launchMode.value === 'launch-bottom') {
    el.classList.add('is-launch-bottom')
  }
}

function onAfterLeave(el: Element) {
  el.classList.remove('is-launch-top', 'is-launch-bottom')
  launchMode.value = 'idle'
}

function onPointerEnter(e: PointerEvent) {
  if (e.pointerType !== 'touch') {
    emit('hover-change', true)
  }
}

function onPointerLeave(e: PointerEvent) {
  if (e.pointerType !== 'touch') {
    emit('hover-change', false)
  }
}
</script>

<template>
  <Transition name="scroll-orb" @before-leave="onBeforeLeave" @after-leave="onAfterLeave">
    <div
      v-if="activeAction"
      class="scroll-dock"
      :class="dockMotionClass"
      :style="dockStyle"
    >
      <button
        type="button"
        class="dock-btn"
        :class="{
          'is-top': displayAction === 'top',
          'is-bottom': displayAction === 'bottom',
          'has-unread': showUnreadDot,
        }"
        :title="buttonTitle"
        :aria-label="buttonTitle"
        @click="onActionClick"
        @pointerenter="onPointerEnter"
        @pointerleave="onPointerLeave"
      >
        <span class="dock-arrow-wrap" aria-hidden="true">
          <ArrowDown
            :size="16"
            :stroke-width="2"
            class="dock-arrow"
            :class="{ 'is-up': displayAction === 'top' }"
          />
        </span>
      </button>
      <span v-if="showUnreadDot" class="unread-pip" aria-hidden="true" />
    </div>
  </Transition>
</template>

<style scoped>
.scroll-dock {
  position: absolute;
  right: 20px;
  bottom: var(--scroll-dock-bottom, calc(134px + var(--safe-bottom)));
  z-index: 15;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  pointer-events: none;
}

.dock-btn {
  pointer-events: auto;
  width: 36px;
  height: 36px;
  border-radius: 50%;
  border: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--glass-seg-track-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  cursor: pointer;
  transition:
    background 180ms var(--ease-out),
    color 160ms var(--ease-out),
    box-shadow 200ms var(--ease-liquid),
    transform 180ms var(--ease-liquid),
    filter 150ms var(--ease-out);
}

.dock-btn:hover {
  background: var(--glass-pill-bg-hover);
  color: var(--accent-color);
  box-shadow: var(--glass-pill-shadow-hover);
  transform: translateY(-1px);
}

.dock-btn:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transform: translateY(0);
  transition-duration: 80ms;
}

.dock-btn.has-unread {
  color: var(--accent-color);
  box-shadow:
    var(--glass-seg-track-shadow),
    0 0 0 1px color-mix(in srgb, var(--accent-color) 30%, transparent);
}

.dock-btn.has-unread:hover {
  box-shadow:
    var(--glass-pill-shadow-hover),
    0 0 0 1px color-mix(in srgb, var(--accent-color) 46%, transparent);
}

.dock-arrow-wrap {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: transform 280ms var(--ease-recoil);
}

.dock-btn.is-top:hover .dock-arrow-wrap {
  transform: translateY(-2.2px);
}

.dock-btn.is-bottom:hover .dock-arrow-wrap {
  transform: translateY(2.2px);
}

.dock-arrow {
  transition: transform 340ms var(--ease-recoil);
}

.dock-arrow.is-up {
  transform: rotate(180deg);
}

.unread-pip {
  position: absolute;
  top: 1px;
  right: 1px;
  width: 6.5px;
  height: 6.5px;
  border-radius: 50%;
  background: var(--accent-color);
  box-shadow:
    0 0 0 1.5px color-mix(in srgb, var(--bg-canvas) 82%, transparent),
    0 0 8px color-mix(in srgb, var(--accent-color) 72%, transparent);
  pointer-events: none;
  animation: pulseDot 1.8s ease-in-out infinite;
}

@keyframes pulseDot {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.45;
    transform: scale(0.82);
  }
}

.scroll-orb-enter-active {
  transition:
    opacity 220ms var(--ease-out),
    transform 340ms var(--ease-recoil);
}

.scroll-orb-leave-active {
  transition:
    opacity 190ms var(--ease-out),
    transform 220ms var(--ease-out);
}

.scroll-orb-enter-from.dir-top {
  opacity: 0;
  transform: translate3d(0, 9px, 0) scale(0.82);
}

.scroll-orb-enter-from.dir-bottom {
  opacity: 0;
  transform: translate3d(0, -9px, 0) scale(0.82);
}

.scroll-orb-leave-to.dir-top {
  opacity: 0;
  transform: translate3d(0, 5px, 0) scale(0.9);
}

.scroll-orb-leave-to.dir-bottom {
  opacity: 0;
  transform: translate3d(0, -5px, 0) scale(0.9);
}

/* Playful squish-and-launch exit when clicked to fly to top or bottom */
.scroll-orb-leave-active.is-launch-top {
  transition: none;
  animation: orbLaunchTop 290ms var(--ease-tactile) forwards;
}

.scroll-orb-leave-active.is-launch-bottom {
  transition: none;
  animation: orbLaunchBottom 290ms var(--ease-tactile) forwards;
}

.scroll-orb-leave-active.is-launch-top .dock-arrow-wrap {
  animation: arrowDartTop 240ms var(--ease-tactile) forwards;
}

.scroll-orb-leave-active.is-launch-bottom .dock-arrow-wrap {
  animation: arrowDartBottom 240ms var(--ease-tactile) forwards;
}

@keyframes orbLaunchTop {
  0% {
    opacity: 1;
    transform: translate3d(0, 0, 0) scale(1, 1);
  }
  26% {
    opacity: 1;
    transform: translate3d(0, 2.5px, 0) scale(1.07, 0.89);
  }
  58% {
    opacity: 0.78;
    transform: translate3d(0, -7px, 0) scale(0.93, 1.06);
  }
  100% {
    opacity: 0;
    transform: translate3d(0, -16px, 0) scale(0.76, 0.84);
  }
}

@keyframes orbLaunchBottom {
  0% {
    opacity: 1;
    transform: translate3d(0, 0, 0) scale(1, 1);
  }
  26% {
    opacity: 1;
    transform: translate3d(0, -2.5px, 0) scale(1.07, 0.89);
  }
  58% {
    opacity: 0.78;
    transform: translate3d(0, 7px, 0) scale(0.93, 1.06);
  }
  100% {
    opacity: 0;
    transform: translate3d(0, 16px, 0) scale(0.76, 0.84);
  }
}

@keyframes arrowDartTop {
  0% {
    transform: translate3d(0, 0, 0);
  }
  28% {
    transform: translate3d(0, 1.5px, 0);
  }
  100% {
    transform: translate3d(0, -6px, 0);
  }
}

@keyframes arrowDartBottom {
  0% {
    transform: translate3d(0, 0, 0);
  }
  28% {
    transform: translate3d(0, -1.5px, 0);
  }
  100% {
    transform: translate3d(0, 6px, 0);
  }
}

.scroll-dock.is-mobile {
  right: max(14px, var(--safe-right));
  bottom: var(--scroll-dock-bottom-mobile, calc(102px + var(--safe-bottom)));
}

.scroll-dock.is-mobile .dock-btn {
  width: 38px;
  height: 38px;
}

@media (max-width: 768px) {
  .scroll-dock {
    right: max(14px, var(--safe-right));
    bottom: var(--scroll-dock-bottom-mobile, calc(102px + var(--safe-bottom)));
  }
  .dock-btn {
    width: 38px;
    height: 38px;
  }
}

@media (hover: none) {
  .dock-btn:hover {
    transform: none;
    background: var(--glass-seg-track-bg);
    box-shadow: var(--glass-seg-track-shadow);
    color: var(--vibrancy-text-secondary, var(--ink-secondary));
  }
  .dock-btn.has-unread:hover {
    color: var(--accent-color);
    box-shadow:
      var(--glass-seg-track-shadow),
      0 0 0 1px color-mix(in srgb, var(--accent-color) 30%, transparent);
  }
  .dock-btn.is-top:hover .dock-arrow-wrap,
  .dock-btn.is-bottom:hover .dock-arrow-wrap {
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .dock-btn,
  .dock-arrow-wrap,
  .dock-arrow,
  .scroll-orb-enter-active,
  .scroll-orb-leave-active {
    transition-duration: 1ms;
    animation: none !important;
  }
  .scroll-orb-leave-active .dock-arrow-wrap,
  .unread-pip {
    animation: none !important;
  }
}
</style>
