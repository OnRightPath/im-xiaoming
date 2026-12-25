<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    name?: string
    username?: string
    userId?: number
    size?: number
    ring?: boolean
    title?: string
  }>(),
  {
    name: '',
    username: '',
    userId: undefined,
    size: 22,
    ring: false,
    title: '',
  },
)

const PALETTE = [
  '#4a90d9', // glacier azure
  '#0d9488', // fjord teal
  '#6366f1', // arctic indigo
  '#a855f7', // aurora violet
  '#d97706', // alpine amber
  '#e11d48', // solstice rose
]

const initial = computed(() => {
  const raw = (props.name || props.username || 'U').trim()
  return raw ? raw.slice(0, 1).toUpperCase() : 'U'
})

const hue = computed(() => {
  let seed = typeof props.userId === 'number' && props.userId > 0 ? props.userId : 0
  if (!seed) {
    const key = props.username || props.name || 'u'
    for (let i = 0; i < key.length; i++) {
      seed = (seed * 31 + key.charCodeAt(i)) >>> 0
    }
  }
  return PALETTE[seed % PALETTE.length]
})

const avatarStyle = computed(() => ({
  '--av-hue': hue.value,
  width: `${props.size}px`,
  height: `${props.size}px`,
  fontSize: `${Math.max(9, Math.round(props.size * 0.46))}px`,
}))
</script>

<template>
  <span
    class="member-avatar"
    :class="{ 'has-ring': ring }"
    :style="avatarStyle"
    :title="title || name || username"
    aria-hidden="true"
  >
    {{ initial }}
  </span>
</template>

<style scoped>
.member-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  flex-shrink: 0;
  font-weight: 650;
  line-height: 1;
  letter-spacing: -0.02em;
  user-select: none;
  color: color-mix(in srgb, var(--av-hue) 88%, var(--ink-primary));
  background: color-mix(in srgb, var(--av-hue) 18%, var(--glass-bg-elevated, rgba(255, 255, 255, 0.72)));
  border: 1px solid color-mix(in srgb, var(--av-hue) 34%, var(--glass-border));
  box-shadow: inset 0 1px 0 color-mix(in srgb, #ffffff 42%, transparent);
}
.member-avatar.has-ring {
  box-shadow:
    0 0 0 1.5px var(--glass-topbar-island-bg, var(--bg-surface)),
    inset 0 1px 0 color-mix(in srgb, #ffffff 42%, transparent);
}
</style>
